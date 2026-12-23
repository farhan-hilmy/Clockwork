package metrics_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"

	"github.com/farhan-hilmy/clockwork/internal/metrics"
	"github.com/farhan-hilmy/clockwork/internal/store"
)

// scrape serves m like Prometheus would and parses the text exposition format,
// so a test fails if the output is not valid Prometheus text.
func scrape(t *testing.T, m *metrics.Metrics) map[string]*dto.MetricFamily {
	t.Helper()
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("scrape: status %d: %s", rec.Code, rec.Body)
	}
	p := expfmt.NewTextParser(model.UTF8Validation)
	fams, err := p.TextToMetricFamilies(rec.Body)
	if err != nil {
		t.Fatalf("scrape output is not valid Prometheus text: %v", err)
	}
	return fams
}

// value returns the sample of family name whose labels include want. For a
// histogram it returns the sample count. ok is false when there is none.
func value(fams map[string]*dto.MetricFamily, name string, want map[string]string) (v float64, ok bool) {
	f := fams[name]
	if f == nil {
		return 0, false
	}
next:
	for _, m := range f.GetMetric() {
		got := map[string]string{}
		for _, l := range m.GetLabel() {
			got[l.GetName()] = l.GetValue()
		}
		for k, v := range want {
			if got[k] != v {
				continue next
			}
		}
		switch {
		case m.Counter != nil:
			return m.Counter.GetValue(), true
		case m.Gauge != nil:
			return m.Gauge.GetValue(), true
		case m.Histogram != nil:
			return float64(m.Histogram.GetSampleCount()), true
		case m.Untyped != nil:
			return m.Untyped.GetValue(), true
		}
	}
	return 0, false
}

func expect(t *testing.T, fams map[string]*dto.MetricFamily, name string, labels map[string]string, want float64) {
	t.Helper()
	got, ok := value(fams, name, labels)
	if !ok {
		t.Errorf("%s%v: missing", name, labels)
		return
	}
	if got != want {
		t.Errorf("%s%v = %v, want %v", name, labels, got, want)
	}
}

func TestNilMetricsRecordNothing(t *testing.T) {
	var m *metrics.Metrics
	m.ExecutionFinished("app", "http", "succeeded", time.Second)
	m.ExecutionSkipped("app")
	m.WorkerBusy()()
	m.LeasesExpired(1)
	m.RunsEnqueued("app", 1)
	m.Misfire("skip")
	m.Delivery("delivered", time.Second)
	m.RetentionDeleted("executions", 1)
	m.BackgroundError("scheduler")
	m.HTTPRequest("GET", "/api/v1/tasks", 200, time.Second)
	m.CheckIn("success")
}

func TestEventMetricsMove(t *testing.T) {
	m := metrics.New(metrics.Options{Version: "v9.9.9", Workers: 6})

	m.ExecutionFinished("app_a", "http", "succeeded", 2*time.Second)
	m.ExecutionFinished("app_a", "http", "succeeded", time.Second)
	m.ExecutionFinished("app_b", "shell", "failed", time.Second)
	m.ExecutionSkipped("app_a")
	m.LeasesExpired(3)
	m.LeasesExpired(0) // ignored
	m.RunsEnqueued("app_a", 4)
	m.RunsEnqueued("app_b", 0) // ignored: no series for app_b
	m.Misfire("run_once")
	m.Delivery("delivered", 100*time.Millisecond)
	m.Delivery("retrying", time.Second)
	m.RetentionDeleted("executions", 1500)
	m.RetentionDeleted("webhook_deliveries", 7)
	m.BackgroundError("dispatcher")
	m.BackgroundError("dispatcher")
	m.CheckIn("success")
	m.CheckIn("success")
	m.CheckIn("fail")
	m.HTTPRequest("GET", "/api/v1/tasks/{id}", 404, 5*time.Millisecond)
	done := m.WorkerBusy()
	m.WorkerBusy()

	f := scrape(t, m)
	expect(t, f, "clockwork_executions_finished_total", map[string]string{"application": "app_a", "runner": "http", "status": "succeeded"}, 2)
	expect(t, f, "clockwork_executions_finished_total", map[string]string{"application": "app_b", "runner": "shell", "status": "failed"}, 1)
	expect(t, f, "clockwork_execution_duration_seconds", map[string]string{"runner": "http", "status": "succeeded"}, 2)
	expect(t, f, "clockwork_executions_skipped_total", map[string]string{"application": "app_a"}, 1)
	expect(t, f, "clockwork_execution_leases_expired_total", nil, 3)
	expect(t, f, "clockwork_scheduler_runs_enqueued_total", map[string]string{"application": "app_a"}, 4)
	if _, ok := value(f, "clockwork_scheduler_runs_enqueued_total", map[string]string{"application": "app_b"}); ok {
		t.Error("RunsEnqueued(app_b, 0) created a series")
	}
	expect(t, f, "clockwork_scheduler_misfires_total", map[string]string{"policy": "run_once"}, 1)
	expect(t, f, "clockwork_webhook_deliveries_total", map[string]string{"outcome": "delivered"}, 1)
	expect(t, f, "clockwork_webhook_deliveries_total", map[string]string{"outcome": "retrying"}, 1)
	expect(t, f, "clockwork_webhook_delivery_duration_seconds", nil, 2)
	expect(t, f, "clockwork_retention_deleted_rows_total", map[string]string{"table": "executions"}, 1500)
	expect(t, f, "clockwork_retention_deleted_rows_total", map[string]string{"table": "webhook_deliveries"}, 7)
	expect(t, f, "clockwork_background_errors_total", map[string]string{"loop": "dispatcher"}, 2)
	expect(t, f, "clockwork_check_ins_total", map[string]string{"kind": "success"}, 2)
	expect(t, f, "clockwork_check_ins_total", map[string]string{"kind": "fail"}, 1)
	expect(t, f, "clockwork_http_requests_total", map[string]string{"method": "GET", "route": "/api/v1/tasks/{id}", "code": "404"}, 1)
	expect(t, f, "clockwork_http_request_duration_seconds", map[string]string{"method": "GET", "route": "/api/v1/tasks/{id}"}, 1)
	expect(t, f, "clockwork_executor_busy_workers", nil, 2)
	expect(t, f, "clockwork_executor_workers", nil, 6)
	expect(t, f, "clockwork_build_info", map[string]string{"version": "v9.9.9"}, 1)
	if f["go_goroutines"] == nil {
		t.Error("Go runtime metrics missing")
	}
	if f["clockwork_database_up"] != nil {
		t.Error("database metrics served without a database")
	}

	done()
	expect(t, scrape(t, m), "clockwork_executor_busy_workers", nil, 1)
}

// TestDatabaseGauges reads the backlog gauges from a seeded database.
func TestDatabaseGauges(t *testing.T) {
	url := os.Getenv("CLOCKWORK_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("CLOCKWORK_TEST_DATABASE_URL not set; skipping Postgres integration test")
	}
	ctx := context.Background()
	pool, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := store.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(`TRUNCATE executions, tasks, webhook_endpoints, monitors CASCADE; DELETE FROM applications WHERE id <> 'app_clockwork'`)
	exec(`INSERT INTO applications (id, name) VALUES ('app_x', 'x')`)
	task := `INSERT INTO tasks (id, application_id, name, runner_type, runner_config, timeout_seconds, max_attempts,
		backoff_initial_seconds, backoff_max_seconds, enabled, next_run_at)
		VALUES ($1, $2, $1, 'http', '{"url":"https://example.com"}', 30, 1, 10, 300, $3, $4)`
	exec(task, "tsk_overdue", "app_clockwork", true, ago(45*time.Second)) // 45s behind schedule
	exec(task, "tsk_later", "app_clockwork", true, now.Add(time.Hour))
	exec(task, "tsk_disabled", "app_clockwork", false, ago(time.Hour)) // disabled: not lag
	exec(task, "tsk_x", "app_x", true, nil)

	exe := `INSERT INTO executions (id, task_id, application_id, trigger, status, created_at, run_after)
		VALUES ($1, $2, $3, 'manual', $4, $5, $5)`
	exec(exe, "exe_due_old", "tsk_overdue", "app_clockwork", "queued", ago(90*time.Second))
	exec(exe, "exe_due_new", "tsk_overdue", "app_clockwork", "queued", ago(30*time.Second))
	exec(exe, "exe_backoff", "tsk_overdue", "app_clockwork", "queued", now.Add(time.Hour)) // waiting for a retry
	exec(exe, "exe_running", "tsk_overdue", "app_clockwork", "running", ago(time.Minute))
	exec(exe, "exe_done", "tsk_overdue", "app_clockwork", "succeeded", ago(time.Hour)) // finished: not counted
	exec(exe, "exe_x", "tsk_x", "app_x", "running", ago(time.Minute))

	exec(`INSERT INTO webhook_endpoints (id, application_id, url, secret, enabled) VALUES
		('whk_on', 'app_clockwork', 'https://hooks.example.com', 's', true),
		('whk_paused', 'app_clockwork', 'https://hooks.example.com', 's', false)`)
	dlv := `INSERT INTO webhook_deliveries (id, endpoint_id, application_id, event_id, event_type, payload, status, next_attempt_at)
		VALUES ($1, $2, 'app_clockwork', $1, $3, '{}', $4, $5)`
	exec(dlv, "dlv_due", "whk_on", "execution.failed", "pending", ago(20*time.Second))
	exec(dlv, "dlv_later", "whk_on", "execution.failed", "pending", now.Add(time.Minute))
	exec(dlv, "dlv_done", "whk_on", "execution.failed", "delivered", ago(time.Hour))
	exec(dlv, "dlv_held", "whk_paused", "execution.failed", "pending", ago(time.Hour))  // paused endpoint: held on purpose
	exec(dlv, "dlv_test", "whk_paused", "webhook.test", "pending", ago(10*time.Second)) // tests go out even when paused

	mon := `INSERT INTO monitors (id, application_id, name, interval_seconds, grace_seconds, max_runtime_seconds, enabled, state,
		token_hash, token_prefix, deadline_at) VALUES ($1, $2, $1, 3600, 600, 3600, $3, $4, decode(md5($1), 'hex'), 'cki_x', now())`
	exec(mon, "mon_up1", "app_clockwork", true, "up")
	exec(mon, "mon_up2", "app_clockwork", true, "up")
	exec(mon, "mon_late", "app_clockwork", true, "late")
	exec(mon, "mon_paused", "app_clockwork", false, "late") // paused: reported as paused, not late
	exec(mon, "mon_x", "app_x", true, "failed")

	m := metrics.New(metrics.Options{DB: pool, Now: func() time.Time { return now }})
	f := scrape(t, m)
	expect(t, f, "clockwork_monitors", map[string]string{"application": "app_clockwork", "state": "up"}, 2)
	expect(t, f, "clockwork_monitors", map[string]string{"application": "app_clockwork", "state": "late"}, 1)
	expect(t, f, "clockwork_monitors", map[string]string{"application": "app_clockwork", "state": "paused"}, 1)
	expect(t, f, "clockwork_monitors", map[string]string{"application": "app_x", "state": "failed"}, 1)
	expect(t, f, "clockwork_database_up", nil, 1)
	expect(t, f, "clockwork_executions", map[string]string{"application": "app_clockwork", "status": "queued"}, 3)
	expect(t, f, "clockwork_executions", map[string]string{"application": "app_clockwork", "status": "running"}, 1)
	expect(t, f, "clockwork_executions", map[string]string{"application": "app_x", "status": "running"}, 1)
	expect(t, f, "clockwork_executions_due", map[string]string{"application": "app_clockwork"}, 2)
	expect(t, f, "clockwork_executions_due", map[string]string{"application": "app_x"}, 0)
	expect(t, f, "clockwork_oldest_due_execution_age_seconds", map[string]string{"application": "app_clockwork"}, 90)
	expect(t, f, "clockwork_oldest_due_execution_age_seconds", map[string]string{"application": "app_x"}, 0)
	expect(t, f, "clockwork_scheduler_lag_seconds", nil, 45)
	expect(t, f, "clockwork_tasks", map[string]string{"application": "app_clockwork", "enabled": "true"}, 2)
	expect(t, f, "clockwork_tasks", map[string]string{"application": "app_clockwork", "enabled": "false"}, 1)
	expect(t, f, "clockwork_tasks", map[string]string{"application": "app_x", "enabled": "true"}, 1)
	expect(t, f, "clockwork_webhook_deliveries_pending", nil, 3)
	expect(t, f, "clockwork_webhook_deliveries_due", nil, 2)
	expect(t, f, "clockwork_oldest_due_webhook_delivery_age_seconds", nil, 20)
	if _, ok := value(f, "clockwork_db_pool_max_connections", nil); !ok {
		t.Error("pool metrics missing")
	}
	// The test's process and database share a host, or nearly: no real skew.
	if skew, ok := value(f, "clockwork_clock_skew_seconds", nil); !ok || skew > 1 || skew < -1 {
		t.Errorf("clockwork_clock_skew_seconds = %v (present %v), want within 1 s", skew, ok)
	}

	// Nothing waiting: the age gauges read 0, not a stale value.
	exec(`DELETE FROM executions WHERE status = 'queued'; DELETE FROM webhook_deliveries; UPDATE tasks SET next_run_at = NULL`)
	f = scrape(t, m)
	expect(t, f, "clockwork_oldest_due_execution_age_seconds", map[string]string{"application": "app_clockwork"}, 0)
	expect(t, f, "clockwork_scheduler_lag_seconds", nil, 0)
	expect(t, f, "clockwork_oldest_due_webhook_delivery_age_seconds", nil, 0)

	// Database unreachable: the scrape still succeeds, says so, and leaves the backlog out.
	pool.Close()
	f = scrape(t, m)
	expect(t, f, "clockwork_database_up", nil, 0)
	if f["clockwork_executions"] != nil || f["clockwork_scheduler_lag_seconds"] != nil || f["clockwork_clock_skew_seconds"] != nil {
		t.Error("backlog gauges served while the database is down")
	}
	if f["clockwork_build_info"] == nil {
		t.Error("process metrics missing while the database is down")
	}
}
