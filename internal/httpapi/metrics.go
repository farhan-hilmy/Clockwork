package httpapi

import (
	"crypto/subtle"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/farhan-hilmy/clockwork/internal/metrics"
)

// metricsEndpoint serves Prometheus metrics to a scraper holding token. With no
// token configured the endpoint does not exist: metrics reveal application IDs
// and activity, so they are never public by accident.
func metricsEndpoint(m *metrics.Metrics, token string) http.Handler {
	if m == nil || token == "" {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusNotFound, "not_found", "metrics are disabled: set CLOCKWORK_METRICS_TOKEN", nil)
		})
	}
	want := []byte(token)
	h := m.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(got), want) != 1 {
			unauthorized(w)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// requestMetrics records API requests by route pattern, so IDs in paths never
// become label values. Requests outside /api/ (probes, metrics, UI files) are
// not counted.
func requestMetrics(m *metrics.Metrics) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if m == nil {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Path, "/api/") {
				next.ServeHTTP(w, r)
				return
			}
			start := time.Now()
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(ww, r)
			route := "unmatched"
			if rc := chi.RouteContext(r.Context()); rc != nil {
				if p := rc.RoutePattern(); p != "" && !strings.HasSuffix(p, "/*") {
					route = p
				}
			}
			code := ww.Status()
			if code == 0 {
				code = http.StatusOK // nothing written: net/http sends 200
			}
			m.HTTPRequest(r.Method, route, code, time.Since(start))
		})
	}
}
