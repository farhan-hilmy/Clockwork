package executor_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/farhan-hilmy/clockwork/internal/executions"
	"github.com/farhan-hilmy/clockwork/internal/executor"
	"github.com/farhan-hilmy/clockwork/internal/tasks"
)

// M12: CLOCKWORK_APP_MAX_RUNNING holds when several instances claim for the
// same application at the same moment, not only within one instance.
func TestApplicationRunningCapHoldsAcrossInstances(t *testing.T) {
	e := setup(t, false)
	addApp(t, e, "app_ext")
	srv := newSlowServer(t)
	const capacity, queued = 2, 12
	// Several tasks, so the per-task forbid lock plays no part.
	for i := range queued {
		tk := appTask(t, e, "t"+string(rune('a'+i)), srv.URL+"/slow", 60)
		if _, _, err := e.execs.RunNow(t.Context(), tk.ID, ""); err != nil {
			t.Fatal(err)
		}
	}

	// Four instances with free workers race for the application's queued runs.
	for range 4 {
		stop := start(t, realPool(e, executor.Options{Workers: 4, AppMaxRunning: capacity, AppsMayReachPrivate: true}))
		defer stop()
	}
	for range capacity {
		select {
		case <-srv.started:
		case <-time.After(10 * time.Second):
			t.Fatal("runs did not start")
		}
	}
	select {
	case id := <-srv.started:
		t.Fatalf("a run started beyond the cap of %d: %s", capacity, id)
	case <-time.After(time.Second):
	}
	var running int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM executions WHERE application_id = 'app_ext' AND status = 'running'`).Scan(&running); err != nil {
		t.Fatal(err)
	}
	if running != capacity {
		t.Fatalf("%d runs of the application running, want %d", running, capacity)
	}

	close(srv.release) // the rest then run, never more than two at a time
	waitFor(t, "all runs to finish", func() bool {
		var left int
		_ = e.pool.QueryRow(t.Context(), `SELECT count(*) FROM executions WHERE application_id = 'app_ext' AND status <> 'succeeded'`).Scan(&left)
		return left == 0
	})
}

// M12: an instance that can no longer renew its leases (it lost the database)
// stops its runs before the leases expire. Another instance then recovers the
// execution and runs the retry, and the two attempts never overlap.
func TestWorkerThatCannotRenewStopsBeforeLeaseExpires(t *testing.T) {
	e := setup(t, false)
	srv := newSlowServer(t)
	tk := httpTask(t, e, "fenced", srv.URL+"/slow", nil, &tasks.RetryPolicy{MaxAttempts: 2, BackoffInitialSeconds: 1, BackoffMaxSeconds: 1})
	if _, _, err := e.execs.RunNow(t.Context(), tk.ID, ""); err != nil {
		t.Fatal(err)
	}

	const lease = 900 * time.Millisecond
	cut := realPool(e, executor.Options{Lease: lease, RecoveryInterval: time.Hour})
	executor.SetRenew(cut, func(context.Context, string, time.Time) (bool, error) {
		return false, errors.New("connection refused")
	})
	stopCut := start(t, cut)
	defer stopCut()

	id := <-srv.started
	var canceledAt time.Time
	select {
	case got := <-srv.canceled:
		canceledAt = time.Now()
		if got != id {
			t.Fatalf("canceled %s, want %s", got, id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the run kept going although its lease could not be renewed")
	}

	// The run stopped while its lease was still valid, so no other instance
	// could have started the retry yet.
	var leaseUntil time.Time
	var status string
	if err := e.pool.QueryRow(t.Context(), `SELECT status, lease_expires_at FROM executions WHERE id = $1`, id).Scan(&status, &leaseUntil); err != nil {
		t.Fatal(err)
	}
	if !canceledAt.Before(leaseUntil) {
		t.Fatalf("run stopped at %s, after its lease expired at %s", canceledAt.Format(time.StampMilli), leaseUntil.Format(time.StampMilli))
	}
	// Nothing was recorded: the fenced worker leaves the attempt to recovery.
	if status != executions.StatusRunning {
		t.Fatalf("status %s after fencing, want running until recovered", status)
	}

	// A healthy instance recovers the expired lease and runs the retry.
	close(srv.release)
	healthy := realPool(e, executor.Options{Lease: lease, RecoveryInterval: 50 * time.Millisecond})
	stopHealthy := start(t, healthy)
	defer stopHealthy()
	waitFor(t, "the retry to succeed", func() bool {
		h := history(t, e, tk.ID)
		return len(h) == 2 && h[1].Status == executions.StatusSucceeded
	})
	if h := history(t, e, tk.ID); h[0].Status != executions.StatusInterrupted {
		t.Fatalf("first attempt %v, want interrupted by recovery", statuses(h))
	}
}
