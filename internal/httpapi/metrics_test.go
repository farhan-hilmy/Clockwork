package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/farhan-hilmy/clockwork/internal/apps"
	"github.com/farhan-hilmy/clockwork/internal/executions"
	"github.com/farhan-hilmy/clockwork/internal/metrics"
	"github.com/farhan-hilmy/clockwork/internal/tasks"
)

const metricsToken = "test-metrics-token-654321"

func newMetricsServer(t *testing.T, m *metrics.Metrics, mtoken, webDir string) *httptest.Server {
	t.Helper()
	repo := tasks.NewMemoryRepository()
	h := NewRouter(Deps{
		Tasks:      tasks.NewService(repo, tasks.Options{}),
		Executions: executions.NewService(executions.NewMemoryRepository(repo.Get), nil),
		Apps:       apps.NewService(apps.NewMemoryRepository(), nil),
		DB:         fakePinger{}, AdminToken: token, WebDir: webDir,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		Metrics: m, MetricsToken: mtoken,
	})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func getMetrics(t *testing.T, srv *httptest.Server, bearer string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/metrics", nil)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func TestMetricsEndpointRequiresItsToken(t *testing.T) {
	srv := newMetricsServer(t, metrics.New(metrics.Options{Version: "test"}), metricsToken, "")
	for _, bearer := range []string{"", "wrong-token-wrong-token", token} {
		if code, _ := getMetrics(t, srv, bearer); code != http.StatusUnauthorized {
			t.Errorf("bearer %q: status %d, want 401", bearer, code)
		}
	}
	code, body := getMetrics(t, srv, metricsToken)
	if code != http.StatusOK || !strings.Contains(body, "clockwork_build_info") {
		t.Fatalf("with the metrics token: %d\n%s", code, body)
	}
	// The metrics token is not an API credential.
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/tasks", nil)
	req.Header.Set("Authorization", "Bearer "+metricsToken)
	res, _ := http.DefaultClient.Do(req)
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("metrics token accepted by the API: %d", res.StatusCode)
	}
}

func TestMetricsEndpointDisabledWithoutToken(t *testing.T) {
	// With the UI served, /metrics must not fall through to index.html either.
	srv := newMetricsServer(t, metrics.New(metrics.Options{}), "", t.TempDir())
	for _, bearer := range []string{"", token} {
		if code, _ := getMetrics(t, srv, bearer); code != http.StatusNotFound {
			t.Errorf("bearer %q: status %d, want 404", bearer, code)
		}
	}
}

func TestRequestMetricsUseRoutePatterns(t *testing.T) {
	srv := newMetricsServer(t, metrics.New(metrics.Options{}), metricsToken, "")
	call(t, srv, "GET", "/api/v1/tasks/tsk_does_not_exist", "", true)
	call(t, srv, "GET", "/api/v1/tasks/tsk_other", "", true)
	call(t, srv, "GET", "/api/v1/tasks", "", false)
	call(t, srv, "GET", "/api/v1/no-such-endpoint/tsk_secret", "", true)
	call(t, srv, "GET", "/healthz", "", false)

	_, body := getMetrics(t, srv, metricsToken)
	for _, want := range []string{
		`clockwork_http_requests_total{code="404",method="GET",route="/api/v1/tasks/{id}"} 2`,
		`clockwork_http_requests_total{code="401",method="GET",route="/api/v1/tasks"} 1`,
		`clockwork_http_requests_total{code="404",method="GET",route="unmatched"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s", want)
		}
	}
	for _, leak := range []string{"tsk_does_not_exist", "tsk_secret", "/healthz"} {
		if strings.Contains(body, leak) {
			t.Errorf("raw path %q became a label value", leak)
		}
	}
}
