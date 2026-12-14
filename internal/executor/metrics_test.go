package executor_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/farhan-hilmy/clockwork/internal/executor"
	"github.com/farhan-hilmy/clockwork/internal/metrics"
	"github.com/farhan-hilmy/clockwork/internal/metrics/metricstest"
	"github.com/farhan-hilmy/clockwork/internal/runners"
	"github.com/farhan-hilmy/clockwork/internal/scheduler"
	"github.com/farhan-hilmy/clockwork/internal/tasks"
)

// The scheduler and executor record what they do: queued runs, misfires,
// finished, retried and skipped attempts, and expired leases.
func TestSchedulerAndExecutorRecordMetrics(t *testing.T) {
	e := setup(t, false)
	m := metrics.New(metrics.Options{})
	val := func(name string, labels ...string) float64 { return metricstest.Value(t, m, name, labels...) }
	exec := executor.New(e.pool, executor.Options{
		Runners: map[tasks.RunnerType]runners.Runner{tasks.RunnerHTTP: runners.NewHTTP(runners.HTTPOptions{})},
		Metrics: m, Now: e.clock.now, Logger: quiet(),
	})
	sched := scheduler.New(e.pool, scheduler.Options{Metrics: m, Now: e.clock.now, Logger: quiet()})
	runOnce := func() bool {
		t.Helper()
		ran, err := exec.RunOnce(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return ran
	}

	ok := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer ok.Close()
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	defer down.Close()

	// On time: one run queued, no misfire.
	tk := httpTask(t, e, "every-minute", ok.URL, &tasks.Schedule{Cron: "* * * * *"}, nil)
	e.clock.advance(time.Until(*tk.NextRunAt) + time.Second)
	if _, err := sched.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := val("clockwork_scheduler_runs_enqueued_total", "application", tasks.DefaultApplicationID); got != 1 {
		t.Fatalf("runs enqueued = %v, want 1", got)
	}
	if !runOnce() || val("clockwork_executions_finished_total", "runner", "http", "status", "succeeded") != 1 ||
		val("clockwork_execution_duration_seconds", "runner", "http", "status", "succeeded") != 1 {
		t.Fatal("succeeded run not recorded")
	}
	if got := val("clockwork_executor_busy_workers"); got != 0 {
		t.Fatalf("busy workers = %v after the run", got)
	}

	// Five minutes late: a misfire under the default skip policy. The missed
	// occurrences are dropped; the latest one is on time and still queued.
	e.clock.advance(5 * time.Minute)
	if _, err := sched.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := val("clockwork_scheduler_misfires_total", "policy", "skip"); got != 1 {
		t.Fatalf("misfires = %v, want 1", got)
	}
	for runOnce() {
	}

	// A retryable failure.
	flaky := httpTask(t, e, "flaky", down.URL, nil, &tasks.RetryPolicy{MaxAttempts: 3, BackoffInitialSeconds: 60, BackoffMaxSeconds: 60})
	if _, _, err := e.execs.RunNow(t.Context(), flaky.ID, ""); err != nil {
		t.Fatal(err)
	}
	runOnce()
	if got := val("clockwork_executions_finished_total", "status", "retrying"); got != 1 {
		t.Fatalf("retrying = %v, want 1", got)
	}

	// forbid: a run of a task that is already running is skipped.
	now := e.clock.now()
	if _, err := e.pool.Exec(t.Context(), `INSERT INTO executions (id, task_id, application_id, trigger, status, created_at, run_after, started_at, lease_expires_at)
		VALUES ('exe_active', $1, $2, 'manual', 'running', $3, $3, $3, $4)`, tk.ID, tasks.DefaultApplicationID, now, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.execs.RunNow(t.Context(), tk.ID, ""); err != nil {
		t.Fatal(err)
	}
	if runOnce() {
		t.Fatal("overlapping run was started")
	}
	if got := val("clockwork_executions_skipped_total", "application", tasks.DefaultApplicationID); got != 1 {
		t.Fatalf("skipped = %v, want 1", got)
	}

	// The active run's worker dies: its lease expires and recovery takes it over.
	e.clock.advance(2 * time.Minute)
	if n, err := exec.RecoverExpired(t.Context()); err != nil || n != 1 {
		t.Fatalf("recover: %d %v", n, err)
	}
	if got := val("clockwork_execution_leases_expired_total"); got != 1 {
		t.Fatalf("leases expired = %v, want 1", got)
	}
}
