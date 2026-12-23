package monitors_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/farhan-hilmy/clockwork/internal/monitors"
	"github.com/farhan-hilmy/clockwork/internal/store"
	"github.com/farhan-hilmy/clockwork/internal/webhooks"
)

func openTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("CLOCKWORK_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("CLOCKWORK_TEST_DATABASE_URL not set; skipping Postgres integration test")
	}
	pool, err := store.Open(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := store.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `TRUNCATE monitors, executions, tasks, webhook_endpoints CASCADE;
		DELETE FROM applications WHERE id <> 'app_clockwork';
		INSERT INTO applications (id, name) VALUES ('app_ext', 'ext')`); err != nil {
		t.Fatal(err)
	}
	// Every event of app_ext lands in the outbox, so tests can count them.
	if _, err := webhooks.NewService(pool, nil).Create(t.Context(), webhooks.EndpointInput{
		ApplicationID: "app_ext", URL: "https://receiver.example/hook"}); err != nil {
		t.Fatal(err)
	}
	return pool
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type env struct {
	pool  *pgxpool.Pool
	clock *clock
	svc   *monitors.Service
}

func setup(t *testing.T, o monitors.Options) env {
	pool := openTestDB(t)
	c := &clock{t: time.Now().UTC().Truncate(time.Second)}
	o.Now = c.now
	o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	return env{pool: pool, clock: c, svc: monitors.NewService(pool, o)}
}

func ptr[T any](v T) *T { return &v }

func (e env) create(t *testing.T, in monitors.CreateInput) monitors.Monitor {
	t.Helper()
	if in.ApplicationID == "" {
		in.ApplicationID = "app_ext"
	}
	if in.Name == "" {
		in.Name = "job"
	}
	m, err := e.svc.Create(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (e env) get(t *testing.T, id string) monitors.Monitor {
	t.Helper()
	m, err := e.svc.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (e env) sweep(t *testing.T) int {
	t.Helper()
	n, err := e.svc.Sweep(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

type event struct {
	Type string `json:"type"`
	Data struct {
		Monitor       monitors.Monitor  `json:"monitor"`
		PreviousState string            `json:"previous_state"`
		Reason        string            `json:"reason"`
		CheckIn       *monitors.CheckIn `json:"check_in"`
	} `json:"data"`
}

// events returns the monitor events in the outbox, oldest first.
func (e env) events(t *testing.T) []event {
	t.Helper()
	rows, err := e.pool.Query(t.Context(), `SELECT payload FROM webhook_deliveries WHERE event_type LIKE 'monitor.%' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []event
	for rows.Next() {
		var raw []byte
		var ev event
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Fatal(err)
		}
		out = append(out, ev)
	}
	return out
}

func TestLifecycle(t *testing.T) {
	e := setup(t, monitors.Options{PublicURL: "https://clockwork.example.com/"})
	m := e.create(t, monitors.CreateInput{IntervalSeconds: ptr(3600)})
	if m.State != monitors.StateNew || m.Token == "" || m.CheckInURL != "https://clockwork.example.com/api/v1/check-ins/"+m.Token {
		t.Fatalf("created: %+v", m)
	}
	if want := e.clock.now().Add(70 * time.Minute); !m.DeadlineAt.Equal(want) {
		t.Fatalf("deadline %s, want created + interval + grace = %s", m.DeadlineAt, want)
	}
	if got := e.get(t, m.ID); got.Token != "" || got.CheckInURL != "" {
		t.Fatal("token shown after creation")
	}

	// A monitor that never checks in goes late once its first deadline passes.
	e.clock.advance(69 * time.Minute)
	if n := e.sweep(t); n != 0 {
		t.Fatalf("swept %d before the deadline", n)
	}
	e.clock.advance(2 * time.Minute)
	if n := e.sweep(t); n != 1 || e.get(t, m.ID).State != monitors.StateLate {
		t.Fatalf("swept %d, state %s", n, e.get(t, m.ID).State)
	}
	if n := e.sweep(t); n != 0 {
		t.Fatal("a late monitor was swept again")
	}

	// Success recovers it and moves the deadline on.
	if _, err := e.svc.CheckInByToken(t.Context(), m.Token, monitors.CheckInInput{Message: "report sent"}); err != nil {
		t.Fatal(err)
	}
	got := e.get(t, m.ID)
	if got.State != monitors.StateUp || *got.LastMessage != "report sent" || !got.DeadlineAt.Equal(e.clock.now().Add(70*time.Minute)) {
		t.Fatalf("after success: %+v", got)
	}

	// A failure alerts at once; the next success recovers.
	e.clock.advance(time.Hour)
	if _, err := e.svc.CheckIn(t.Context(), m.ID, monitors.CheckInInput{Kind: monitors.KindFail, Message: "quota exceeded"}); err != nil {
		t.Fatal(err)
	}
	e.clock.advance(time.Minute)
	if _, err := e.svc.CheckInByToken(t.Context(), m.Token, monitors.CheckInInput{}); err != nil {
		t.Fatal(err)
	}
	// A plain success after success is quiet.
	if _, err := e.svc.CheckInByToken(t.Context(), m.Token, monitors.CheckInInput{}); err != nil {
		t.Fatal(err)
	}

	evs := e.events(t)
	want := []struct{ typ, prev string }{
		{webhooks.EventMonitorLate, monitors.StateNew},
		{webhooks.EventMonitorRecovered, monitors.StateLate},
		{webhooks.EventMonitorFailed, monitors.StateUp},
		{webhooks.EventMonitorRecovered, monitors.StateFailed},
	}
	if len(evs) != len(want) {
		t.Fatalf("got %d events, want %d: %+v", len(evs), len(want), evs)
	}
	for i, w := range want {
		if evs[i].Type != w.typ || evs[i].Data.PreviousState != w.prev || evs[i].Data.Monitor.ID != m.ID {
			t.Errorf("event %d: %s from %s, want %s from %s", i, evs[i].Type, evs[i].Data.PreviousState, w.typ, w.prev)
		}
	}
	if evs[0].Data.Reason != monitors.ReasonMissed || evs[2].Data.CheckIn == nil || evs[2].Data.CheckIn.Message != "quota exceeded" {
		t.Errorf("event details: %+v / %+v", evs[0].Data, evs[2].Data)
	}

	page, err := e.svc.CheckIns(t.Context(), monitors.CheckInParams{MonitorID: m.ID, Limit: 2})
	if err != nil || len(page.CheckIns) != 2 || page.NextCursor == "" {
		t.Fatalf("history: %+v %v", page, err)
	}
	if page.CheckIns[0].Source != monitors.SourceURL {
		t.Errorf("source %s", page.CheckIns[0].Source)
	}
}

func TestStartWithoutEndGoesLate(t *testing.T) {
	e := setup(t, monitors.Options{})
	m := e.create(t, monitors.CreateInput{IntervalSeconds: ptr(86400), MaxRuntimeSeconds: ptr(600)})
	if _, err := e.svc.CheckInByToken(t.Context(), m.Token, monitors.CheckInInput{Kind: monitors.KindStart}); err != nil {
		t.Fatal(err)
	}
	if s := e.get(t, m.ID).State; s != monitors.StateRunning {
		t.Fatalf("state %s", s)
	}
	// Finishing in time records the duration.
	e.clock.advance(5 * time.Minute)
	ci, err := e.svc.CheckInByToken(t.Context(), m.Token, monitors.CheckInInput{})
	if err != nil || ci.DurationMS == nil || *ci.DurationMS != (5*time.Minute).Milliseconds() {
		t.Fatalf("check-in %+v %v", ci, err)
	}

	// A run that starts and never ends goes late after max_runtime_seconds.
	if _, err := e.svc.CheckInByToken(t.Context(), m.Token, monitors.CheckInInput{Kind: monitors.KindStart}); err != nil {
		t.Fatal(err)
	}
	e.clock.advance(11 * time.Minute)
	if n := e.sweep(t); n != 1 {
		t.Fatalf("swept %d", n)
	}
	evs := e.events(t)
	if len(evs) != 1 || evs[0].Data.Reason != monitors.ReasonUnfinished || evs[0].Data.PreviousState != monitors.StateRunning {
		t.Fatalf("events: %+v", evs)
	}
}

func TestCheckInRefusals(t *testing.T) {
	e := setup(t, monitors.Options{})
	m := e.create(t, monitors.CreateInput{IntervalSeconds: ptr(3600)})
	ctx := t.Context()

	for _, bad := range []string{"", "nonsense", monitors.TokenPrefix + "aaaaaaaaaaaaaaaaaaaa"} {
		if _, err := e.svc.CheckInByToken(ctx, bad, monitors.CheckInInput{}); !errors.Is(err, monitors.ErrNotFound) {
			t.Errorf("token %q: %v", bad, err)
		}
	}

	rotated, err := e.svc.RotateToken(ctx, m.ID)
	if err != nil || rotated.Token == m.Token || rotated.TokenPrefix == m.TokenPrefix {
		t.Fatalf("rotate: %+v %v", rotated, err)
	}
	if _, err := e.svc.CheckInByToken(ctx, m.Token, monitors.CheckInInput{}); !errors.Is(err, monitors.ErrNotFound) {
		t.Errorf("old token after rotation: %v", err)
	}
	if _, err := e.svc.CheckInByToken(ctx, rotated.Token, monitors.CheckInInput{}); err != nil {
		t.Errorf("new token: %v", err)
	}

	if _, err := e.svc.Update(ctx, m.ID, monitors.UpdateInput{Enabled: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CheckInByToken(ctx, rotated.Token, monitors.CheckInInput{}); !errors.Is(err, monitors.ErrPaused) {
		t.Errorf("paused: %v", err)
	}
	if got := e.get(t, m.ID); got.DeadlineAt != nil {
		t.Error("a paused monitor shows a deadline")
	}
	if _, err := e.svc.Update(ctx, m.ID, monitors.UpdateInput{Enabled: ptr(true)}); err != nil {
		t.Fatal(err)
	}

	// A disabled application's monitors refuse check-ins and are not swept.
	if _, err := e.pool.Exec(ctx, `UPDATE applications SET enabled = false WHERE id = 'app_ext'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CheckInByToken(ctx, rotated.Token, monitors.CheckInInput{}); !errors.Is(err, monitors.ErrAppDisabled) {
		t.Errorf("disabled application: %v", err)
	}
	e.clock.advance(3 * time.Hour)
	if n := e.sweep(t); n != 0 {
		t.Errorf("swept %d monitors of a disabled application", n)
	}
}

func TestRateLimit(t *testing.T) {
	e := setup(t, monitors.Options{})
	m := e.create(t, monitors.CreateInput{IntervalSeconds: ptr(3600)})
	for i := range monitors.RateLimit {
		if _, err := e.svc.CheckInByToken(t.Context(), m.Token, monitors.CheckInInput{}); err != nil {
			t.Fatalf("check-in %d: %v", i, err)
		}
	}
	if _, err := e.svc.CheckInByToken(t.Context(), m.Token, monitors.CheckInInput{}); !errors.Is(err, monitors.ErrRateLimited) {
		t.Fatalf("over the limit: %v", err)
	}
	e.clock.advance(monitors.RateWindow + time.Second)
	if _, err := e.svc.CheckInByToken(t.Context(), m.Token, monitors.CheckInInput{}); err != nil {
		t.Fatalf("after the window: %v", err)
	}
}

func TestApplicationLimit(t *testing.T) {
	e := setup(t, monitors.Options{MaxPerApplication: 2})
	e.create(t, monitors.CreateInput{IntervalSeconds: ptr(3600)})
	e.create(t, monitors.CreateInput{IntervalSeconds: ptr(3600)})
	if _, err := e.svc.Create(t.Context(), monitors.CreateInput{ApplicationID: "app_ext", Name: "x", IntervalSeconds: ptr(3600)}); !errors.Is(err, monitors.ErrLimit) {
		t.Fatalf("third monitor: %v", err)
	}
	for range 3 { // the operator's default application is exempt
		e.create(t, monitors.CreateInput{ApplicationID: "app_clockwork", IntervalSeconds: ptr(3600)})
	}
	if _, err := e.svc.Create(t.Context(), monitors.CreateInput{ApplicationID: "app_nope", Name: "x", IntervalSeconds: ptr(3600)}); err == nil {
		t.Fatal("monitor for an unknown application accepted")
	}
}

func TestUpdate(t *testing.T) {
	e := setup(t, monitors.Options{})
	m := e.create(t, monitors.CreateInput{IntervalSeconds: ptr(3600)})
	e.clock.advance(2 * time.Hour)
	e.sweep(t)

	// Switching to cron and resuming from late restarts the deadline from now.
	if _, err := e.svc.Update(t.Context(), m.ID, monitors.UpdateInput{Enabled: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.Update(t.Context(), m.ID, monitors.UpdateInput{Cron: ptr("0 9 * * *"), Timezone: ptr("Asia/Jakarta"), Enabled: ptr(true)})
	if err != nil {
		t.Fatal(err)
	}
	if got.State != monitors.StateNew || got.IntervalSeconds != nil || *got.Cron != "0 9 * * *" || !got.DeadlineAt.After(e.clock.now()) {
		t.Fatalf("after update: %+v", got)
	}
	if _, err := e.svc.Update(t.Context(), m.ID, monitors.UpdateInput{Cron: ptr("0 9 * * *"), IntervalSeconds: ptr(60)}); err == nil {
		t.Fatal("both schedules accepted")
	}
	if _, err := e.svc.Update(t.Context(), "mon_missing", monitors.UpdateInput{}); !errors.Is(err, monitors.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if err := e.svc.Delete(t.Context(), m.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Delete(t.Context(), m.ID); !errors.Is(err, monitors.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

// With several instances sweeping one database, each late monitor produces
// exactly one monitor.late event.
func TestConcurrentSweepsEmitOnce(t *testing.T) {
	e := setup(t, monitors.Options{})
	const n = 250 // more than one sweep batch
	for range n {
		e.create(t, monitors.CreateInput{IntervalSeconds: ptr(60), GraceSeconds: ptr(60)})
	}
	e.clock.advance(5 * time.Minute)

	others := make([]*monitors.Service, 4)
	for i := range others {
		others[i] = monitors.NewService(e.pool, monitors.Options{Now: e.clock.now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	total := 0
	for _, s := range others {
		wg.Go(func() {
			got, err := s.Sweep(context.Background())
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			total += got
			mu.Unlock()
		})
	}
	wg.Wait()
	if total != n {
		t.Errorf("sweepers marked %d monitors late, want %d", total, n)
	}
	var events int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM webhook_deliveries WHERE event_type = 'monitor.late'`).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if events != n {
		t.Errorf("%d monitor.late events, want %d", events, n)
	}
}
