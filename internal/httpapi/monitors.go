package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/farhan-hilmy/clockwork/internal/monitors"
	"github.com/farhan-hilmy/clockwork/internal/tasks"
)

// monitorHandlers manage monitors of jobs that run elsewhere, and accept their
// check-ins. An application manages its own monitors; the admin manages anyone's.
type monitorHandlers struct {
	svc   *monitors.Service
	tasks *taskHandlers // shared internal-error logging
}

func (h *monitorHandlers) list(w http.ResponseWriter, r *http.Request) {
	appID := r.URL.Query().Get("application_id")
	if p := principal(r); !p.Admin {
		appID = p.App.ID
	}
	list, err := h.svc.List(r.Context(), appID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"monitors": list})
}

// create returns the check-in token and URL exactly once.
func (h *monitorHandlers) create(w http.ResponseWriter, r *http.Request) {
	var in monitors.CreateInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if p := principal(r); !p.Admin {
		if in.ApplicationID != "" && in.ApplicationID != p.App.ID {
			h.fail(w, r, &monitors.ValidationError{Fields: map[string]string{"application_id": "an application can only create monitors for itself; omit this field"}})
			return
		}
		in.ApplicationID = p.App.ID
	} else if in.ApplicationID == "" {
		in.ApplicationID = tasks.DefaultApplicationID
	}
	m, err := h.svc.Create(r.Context(), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Location", "/api/v1/monitors/"+m.ID)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, m)
}

// owned loads a monitor the caller may see; others answer 404.
func (h *monitorHandlers) owned(w http.ResponseWriter, r *http.Request) (monitors.Monitor, bool) {
	m, err := h.svc.Get(r.Context(), chi.URLParam(r, "id"))
	if err == nil && !principal(r).owns(m.ApplicationID) {
		err = monitors.ErrNotFound
	}
	if err != nil {
		h.fail(w, r, err)
		return monitors.Monitor{}, false
	}
	return m, true
}

func (h *monitorHandlers) get(w http.ResponseWriter, r *http.Request) {
	if m, ok := h.owned(w, r); ok {
		writeJSON(w, http.StatusOK, m)
	}
}

func (h *monitorHandlers) update(w http.ResponseWriter, r *http.Request) {
	var in monitors.UpdateInput
	if !decodeJSON(w, r, &in) {
		return
	}
	m, ok := h.owned(w, r)
	if !ok {
		return
	}
	m, err := h.svc.Update(r.Context(), m.ID, in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (h *monitorHandlers) delete(w http.ResponseWriter, r *http.Request) {
	m, ok := h.owned(w, r)
	if !ok {
		return
	}
	if err := h.svc.Delete(r.Context(), m.ID); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *monitorHandlers) rotateToken(w http.ResponseWriter, r *http.Request) {
	m, ok := h.owned(w, r)
	if !ok {
		return
	}
	m, err := h.svc.RotateToken(r.Context(), m.ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, m)
}

// checkIn records a check-in sent with an API key or the admin token.
func (h *monitorHandlers) checkIn(w http.ResponseWriter, r *http.Request) {
	var in monitors.CheckInInput
	if !decodeJSON(w, r, &in) {
		return
	}
	m, ok := h.owned(w, r)
	if !ok {
		return
	}
	ci, err := h.svc.CheckIn(r.Context(), m.ID, in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, ci)
}

func (h *monitorHandlers) checkIns(w http.ResponseWriter, r *http.Request) {
	m, ok := h.owned(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	p := monitors.CheckInParams{MonitorID: m.ID, Cursor: q.Get("cursor")}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 200 {
			writeError(w, http.StatusBadRequest, "invalid_parameter", "limit must be an integer between 1 and 200", nil)
			return
		}
		p.Limit = n
	}
	page, err := h.svc.CheckIns(r.Context(), p)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// maxCheckInBody bounds what a job may send with a check-in.
const maxCheckInBody = 4 << 10

// publicCheckIn serves the secret check-in URL. The token in the path is the
// only credential, so the route sits outside bearer authentication. GET works
// too, for tools that can only open a URL. The answer never describes the
// monitor: a leaked URL can add check-ins to one monitor and reveals nothing.
func (h *monitorHandlers) publicCheckIn(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Robots-Tag", "noindex")
		in := monitors.CheckInInput{Kind: kind}
		q := r.URL.Query()
		in.Message = q.Get("msg")
		if in.Message == "" {
			in.Message = q.Get("message")
		}
		if v := q.Get("duration_ms"); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid_parameter", "duration_ms must be a whole number of milliseconds", nil)
				return
			}
			in.DurationMS = &n
		}
		if r.Method == http.MethodPost && !readCheckInBody(w, r, &in) {
			return
		}
		if _, err := h.svc.CheckInByToken(r.Context(), chi.URLParam(r, "token"), in); err != nil {
			h.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

// readCheckInBody reads an optional POST body: JSON {"message", "duration_ms"},
// or any other body as the message text, so `curl -d "backup done"` works.
func readCheckInBody(w http.ResponseWriter, r *http.Request, in *monitors.CheckInInput) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxCheckInBody))
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "a check-in body must be at most 4096 bytes", nil)
		return false
	case err != nil:
		writeError(w, http.StatusBadRequest, "invalid_body", "could not read the request body", nil)
		return false
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return true
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		in.Message = string(body)
		return true
	}
	var b struct {
		Message    *string `json:"message"`
		DurationMS *int64  `json:"duration_ms"`
	}
	if err := json.Unmarshal(body, &b); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON: "+err.Error(), nil)
		return false
	}
	if b.Message != nil {
		in.Message = *b.Message
	}
	if b.DurationMS != nil {
		in.DurationMS = b.DurationMS
	}
	return true
}

func (h *monitorHandlers) fail(w http.ResponseWriter, r *http.Request, err error) {
	var ve *monitors.ValidationError
	switch {
	case errors.As(err, &ve):
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "one or more fields are invalid", ve.Fields)
	case errors.Is(err, monitors.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error(), nil)
	case errors.Is(err, monitors.ErrPaused):
		writeError(w, http.StatusConflict, "monitor_paused", err.Error(), nil)
	case errors.Is(err, monitors.ErrAppDisabled):
		writeError(w, http.StatusForbidden, "application_disabled", err.Error(), nil)
	case errors.Is(err, monitors.ErrRateLimited):
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "rate_limited", err.Error(), nil)
	case errors.Is(err, monitors.ErrLimit):
		writeError(w, http.StatusConflict, "limit_reached", err.Error(), nil)
	default:
		h.tasks.internal(w, r, err)
	}
}

// logPath is a request path safe to log: a check-in token in it is replaced
// by its prefix, since the token is the credential.
func logPath(p string) string {
	rest, ok := strings.CutPrefix(p, monitors.CheckInPath)
	if !ok {
		return p
	}
	token, tail, _ := strings.Cut(rest, "/")
	if len(token) > len(monitors.TokenPrefix)+6 {
		token = token[:len(monitors.TokenPrefix)+6] + "…"
	}
	if tail != "" {
		tail = "/" + tail
	}
	return monitors.CheckInPath + token + tail
}
