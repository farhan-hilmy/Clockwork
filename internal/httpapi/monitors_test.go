package httpapi

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func TestLogPathHidesCheckInTokens(t *testing.T) {
	tok := "cki_abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrst"
	for in, want := range map[string]string{
		"/api/v1/check-ins/" + tok:           "/api/v1/check-ins/cki_abcdef…",
		"/api/v1/check-ins/" + tok + "/fail": "/api/v1/check-ins/cki_abcdef…/fail",
		"/api/v1/check-ins/short":            "/api/v1/check-ins/short",
		"/api/v1/monitors/mon_1":             "/api/v1/monitors/mon_1",
	} {
		if got := logPath(in); got != want {
			t.Errorf("logPath(%q) = %q, want %q", in, got, want)
		}
	}
}

// syncBuffer is a log destination the server goroutines may write to.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// plain sends a request with a raw body and content type, without a bearer token.
func plain(t *testing.T, method, url, contentType, body string) (int, string, http.Header) {
	t.Helper()
	r, _ := http.NewRequest(method, url, strings.NewReader(body))
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b), res.Header
}

func TestMonitorsOverHTTP(t *testing.T) {
	logs := &syncBuffer{}
	srv := newPostgresServerWithLog(t, slog.New(slog.NewTextHandler(logs, nil)))
	appA, keyA := newPgApp(t, srv, "app-a")
	_, keyB := newPgApp(t, srv, "app-b")

	// Create: the token and URL are returned once, the monitor belongs to the caller.
	code, m, hdr := req(t, srv, "POST", "/api/v1/monitors", `{"name":"daily digest","cron":"0 7 * * *","timezone":"Asia/Jakarta"}`, keyA, nil)
	if code != 201 || m["application_id"] != appA || m["state"] != "new" || hdr.Get("Cache-Control") != "no-store" {
		t.Fatalf("create: %d %v", code, m)
	}
	id, tok, url := m["id"].(string), m["token"].(string), m["check_in_url"].(string)
	if url != "https://clockwork.example.com/api/v1/check-ins/"+tok {
		t.Fatalf("check_in_url %q", url)
	}
	if code, g, _ := req(t, srv, "GET", "/api/v1/monitors/"+id, "", keyA, nil); code != 200 || g["token"] != nil || g["check_in_url"] != nil {
		t.Fatalf("get shows the token: %d %v", code, g)
	}

	// Applications cannot see each other's monitors.
	for _, path := range []string{"/api/v1/monitors/" + id, "/api/v1/monitors/" + id + "/check-ins"} {
		if code, _, _ := req(t, srv, "GET", path, "", keyB, nil); code != 404 {
			t.Errorf("app B GET %s = %d, want 404", path, code)
		}
	}
	if _, l, _ := req(t, srv, "GET", "/api/v1/monitors", "", keyB, nil); len(l["monitors"].([]any)) != 0 {
		t.Errorf("app B lists %v", l)
	}
	if code, _, _ := req(t, srv, "POST", "/api/v1/monitors", `{"name":"x","interval_seconds":3600,"application_id":"`+appA+`"}`, keyB, nil); code != 422 {
		t.Errorf("app B creating for app A = %d", code)
	}

	// The secret URL needs no bearer token, works with GET, POST text and POST JSON.
	base := srv.URL + "/api/v1/check-ins/" + tok
	if code, body, h := plain(t, "GET", base+"/start", "", ""); code != 200 || !strings.Contains(body, `"ok":true`) || h.Get("Cache-Control") != "no-store" {
		t.Fatalf("GET start: %d %s", code, body)
	}
	if code, body, _ := plain(t, "POST", base+"/fail?msg=disk%20full", "", ""); code != 200 {
		t.Fatalf("POST fail: %d %s", code, body)
	}
	if code, body, _ := plain(t, "POST", base, "text/plain", "digest sent to 42 people"); code != 200 {
		t.Fatalf("POST text: %d %s", code, body)
	}
	if code, body, _ := plain(t, "POST", base, "application/json", `{"message":"from json","duration_ms":1500}`); code != 200 {
		t.Fatalf("POST json: %d %s", code, body)
	}
	_, page, _ := req(t, srv, "GET", "/api/v1/monitors/"+id+"/check-ins", "", keyA, nil)
	list := page["check_ins"].([]any)
	if len(list) != 4 {
		t.Fatalf("history: %v", page)
	}
	latest, fail := list[0].(map[string]any), list[2].(map[string]any)
	if latest["message"] != "from json" || latest["duration_ms"] != 1500.0 || fail["kind"] != "fail" || fail["message"] != "disk full" {
		t.Errorf("history entries: %v / %v", latest, fail)
	}

	// Refusals: unknown token, bad input, oversized body, paused monitor.
	for _, c := range []struct {
		method, url, ctype, body string
		want                     int
	}{
		{"GET", srv.URL + "/api/v1/check-ins/cki_doesnotexistdoesnotexistdoesnotexist", "", "", 404},
		{"GET", base + "?duration_ms=soon", "", "", 400},
		{"GET", base + "?duration_ms=-5", "", "", 422},
		{"POST", base, "application/json", `{"message":`, 400},
		{"POST", base, "text/plain", strings.Repeat("x", 5000), 413},
	} {
		if code, body, _ := plain(t, c.method, c.url, c.ctype, c.body); code != c.want {
			t.Errorf("%s %s: %d %s, want %d", c.method, logPath(strings.TrimPrefix(c.url, srv.URL)), code, body, c.want)
		}
	}
	if code, _, _ := req(t, srv, "PATCH", "/api/v1/monitors/"+id, `{"enabled":false}`, keyA, nil); code != 200 {
		t.Fatalf("pause: %d", code)
	}
	if code, body, _ := plain(t, "GET", base, "", ""); code != 409 || !strings.Contains(body, "monitor_paused") {
		t.Errorf("paused: %d %s", code, body)
	}
	_, _, _ = req(t, srv, "PATCH", "/api/v1/monitors/"+id, `{"enabled":true}`, keyA, nil)

	// Rotating the token retires the old URL.
	code, rot, _ := req(t, srv, "POST", "/api/v1/monitors/"+id+"/rotate-token", "", keyA, nil)
	if code != 200 || rot["token"] == tok {
		t.Fatalf("rotate: %d %v", code, rot)
	}
	if code, _, _ := plain(t, "GET", base, "", ""); code != 404 {
		t.Errorf("old URL after rotation = %d", code)
	}

	// Checking in with an API key; another application's key cannot.
	if code, ci, _ := req(t, srv, "POST", "/api/v1/monitors/"+id+"/check-ins", `{"kind":"success","message":"via api"}`, keyA, nil); code != 201 || ci["source"] != "api" {
		t.Errorf("API check-in: %d %v", code, ci)
	}
	if code, _, _ := req(t, srv, "POST", "/api/v1/monitors/"+id+"/check-ins", `{}`, keyB, nil); code != 404 {
		t.Errorf("app B check-in = %d", code)
	}

	// Limits: the test server allows 3 monitors per application.
	for i := range 3 {
		code, _, _ := req(t, srv, "POST", "/api/v1/monitors", `{"name":"m","interval_seconds":3600}`, keyA, nil)
		if want := map[bool]int{true: 201, false: 409}[i < 2]; code != want {
			t.Errorf("monitor %d: %d, want %d", i+2, code, want)
		}
	}
	if code, e, _ := req(t, srv, "POST", "/api/v1/monitors", `{"name":"m"}`, keyB, nil); code != 422 || e["error"].(map[string]any)["details"].(map[string]any)["cron"] == nil {
		t.Errorf("no schedule: %d %v", code, e)
	}

	if code, _, _ := req(t, srv, "DELETE", "/api/v1/monitors/"+id, "", keyB, nil); code != 404 {
		t.Errorf("app B delete = %d", code)
	}
	if code, _, _ := req(t, srv, "DELETE", "/api/v1/monitors/"+id, "", keyA, nil); code != 204 {
		t.Errorf("delete = %d", code)
	}

	// The request log never holds a whole token.
	out := logs.String()
	if !strings.Contains(out, "/api/v1/check-ins/cki_") {
		t.Fatal("check-in requests were not logged")
	}
	if strings.Contains(out, tok) || strings.Contains(out, rot["token"].(string)) {
		t.Error("a check-in token appears in the request log")
	}
}
