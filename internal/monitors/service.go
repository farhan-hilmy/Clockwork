package monitors

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/farhan-hilmy/clockwork/internal/ids"
	"github.com/farhan-hilmy/clockwork/internal/metrics"
	"github.com/farhan-hilmy/clockwork/internal/webhooks"
)

// defaultApplicationID is exempt from per-application limits (operator-owned).
const defaultApplicationID = "app_clockwork"

// Options configures a Service.
type Options struct {
	// MaxPerApplication caps monitors per application (not the default one); zero means no limit.
	MaxPerApplication int
	// PublicURL is the address jobs reach Clockwork at, such as
	// https://clockwork.example.com. When set, check_in_url is a full URL;
	// otherwise it is a path.
	PublicURL string
	// SweepInterval is how often Run looks for late monitors. Defaults to 15s.
	SweepInterval time.Duration
	// Metrics records check-ins and failed sweeps. Nil records nothing.
	Metrics *metrics.Metrics
	// Now is an injectable clock for tests. Defaults to time.Now.
	Now    func() time.Time
	Logger *slog.Logger
}

// Service manages monitors, accepts check-ins and finds late monitors.
type Service struct {
	db *pgxpool.Pool
	o  Options
}

// NewService builds a Service.
func NewService(db *pgxpool.Pool, o Options) *Service {
	if o.SweepInterval <= 0 {
		o.SweepInterval = 15 * time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	o.PublicURL = strings.TrimRight(o.PublicURL, "/")
	return &Service{db: db, o: o}
}

func (s *Service) now() time.Time { return s.o.Now().UTC().Truncate(time.Microsecond) }

func (s *Service) checkInURL(token string) string { return s.o.PublicURL + CheckInPath + token }

const monitorCols = `m.id, m.application_id, m.name, m.description, m.cron, m.timezone, m.interval_seconds,
	m.grace_seconds, m.max_runtime_seconds, m.enabled, m.state, m.token_prefix, m.last_check_in_at,
	m.last_kind, m.last_message, m.last_started_at, m.deadline_at, m.created_at, m.updated_at`

func scanMonitor(row pgx.Row, extra ...any) (Monitor, error) {
	var m Monitor
	var deadline time.Time
	err := row.Scan(append([]any{&m.ID, &m.ApplicationID, &m.Name, &m.Description, &m.Cron, &m.Timezone, &m.IntervalSeconds,
		&m.GraceSeconds, &m.MaxRuntimeSeconds, &m.Enabled, &m.State, &m.TokenPrefix, &m.LastCheckInAt,
		&m.LastKind, &m.LastMessage, &m.lastStartedAt, &deadline, &m.CreatedAt, &m.UpdatedAt}, extra...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Monitor{}, ErrNotFound
	}
	if err != nil {
		return Monitor{}, err
	}
	m.CreatedAt, m.UpdatedAt = m.CreatedAt.UTC(), m.UpdatedAt.UTC()
	for _, p := range []**time.Time{&m.LastCheckInAt, &m.lastStartedAt} {
		if *p != nil {
			u := (*p).UTC()
			*p = &u
		}
	}
	if m.Enabled {
		d := deadline.UTC()
		m.DeadlineAt = &d
	}
	return m, nil
}

// Create registers a monitor. The returned Token and CheckInURL are shown only now.
func (s *Service) Create(ctx context.Context, in CreateInput) (Monitor, error) {
	now := s.now()
	m := Monitor{ID: ids.New("mon"), ApplicationID: in.ApplicationID, Name: in.Name, Description: in.Description,
		Cron: in.Cron, Timezone: in.Timezone, IntervalSeconds: in.IntervalSeconds,
		GraceSeconds: int(DefaultGrace.Seconds()), MaxRuntimeSeconds: int(DefaultMaxRuntime.Seconds()),
		Enabled: true, State: StateNew, CreatedAt: now, UpdatedAt: now}
	if in.GraceSeconds != nil {
		m.GraceSeconds = *in.GraceSeconds
	}
	if in.MaxRuntimeSeconds != nil {
		m.MaxRuntimeSeconds = *in.MaxRuntimeSeconds
	}
	if err := validate(&m); err != nil {
		return Monitor{}, err
	}
	if m.ApplicationID != defaultApplicationID && s.o.MaxPerApplication > 0 {
		var n int
		if err := s.db.QueryRow(ctx, `SELECT count(*) FROM monitors WHERE application_id = $1`, m.ApplicationID).Scan(&n); err != nil {
			return Monitor{}, err
		}
		if n >= s.o.MaxPerApplication {
			return Monitor{}, fmt.Errorf("%w: this application already has %d monitors (CLOCKWORK_APP_MAX_MONITORS)", ErrLimit, n)
		}
	}
	// A new monitor is due as if it had checked in when it was created, so a
	// job that is never wired up still raises an alert.
	deadline := m.deadlineAfter(now)
	m.DeadlineAt = &deadline
	m.Token = newToken()
	m.TokenPrefix = tokenPrefix(m.Token)
	m.CheckInURL = s.checkInURL(m.Token)
	_, err := s.db.Exec(ctx, `INSERT INTO monitors (id, application_id, name, description, cron, timezone, interval_seconds,
			grace_seconds, max_runtime_seconds, enabled, state, token_hash, token_prefix, deadline_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$15)`,
		m.ID, m.ApplicationID, m.Name, m.Description, m.Cron, m.Timezone, m.IntervalSeconds,
		m.GraceSeconds, m.MaxRuntimeSeconds, m.Enabled, m.State, hashToken(m.Token), m.TokenPrefix, deadline, now)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23503" {
		return Monitor{}, &ValidationError{Fields: map[string]string{"application_id": "unknown application"}}
	}
	return m, err
}

// List returns monitors, newest first. appID "" lists every application's.
func (s *Service) List(ctx context.Context, appID string) ([]Monitor, error) {
	rows, err := s.db.Query(ctx, `SELECT `+monitorCols+` FROM monitors m
		WHERE $1 = '' OR m.application_id = $1 ORDER BY m.id DESC`, appID)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Monitor, error) { return scanMonitor(r) })
	if out == nil {
		out = []Monitor{}
	}
	return out, err
}

// Get returns one monitor, without its token.
func (s *Service) Get(ctx context.Context, id string) (Monitor, error) {
	return scanMonitor(s.db.QueryRow(ctx, `SELECT `+monitorCols+` FROM monitors m WHERE m.id = $1`, id))
}

// Update changes a monitor. A change to its schedule, grace or enabled state
// restarts its deadline from now, so an edit never raises an alert at once;
// resuming a late monitor clears the late state.
func (s *Service) Update(ctx context.Context, id string, in UpdateInput) (Monitor, error) {
	var out Monitor
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		m, err := scanMonitor(tx.QueryRow(ctx, `SELECT `+monitorCols+` FROM monitors m WHERE m.id = $1 FOR UPDATE`, id))
		if err != nil {
			return err
		}
		if in.Name != nil {
			m.Name = *in.Name
		}
		if in.Description != nil {
			m.Description = *in.Description
		}
		if in.Cron != nil && in.IntervalSeconds != nil {
			return &ValidationError{Fields: map[string]string{"cron": "set either cron or interval_seconds, not both"}}
		}
		if in.Cron != nil {
			m.Cron, m.IntervalSeconds = in.Cron, nil
		}
		if in.IntervalSeconds != nil {
			m.IntervalSeconds, m.Cron = in.IntervalSeconds, nil
		}
		if in.Timezone != nil {
			m.Timezone = *in.Timezone
		}
		if in.GraceSeconds != nil {
			m.GraceSeconds = *in.GraceSeconds
		}
		if in.MaxRuntimeSeconds != nil {
			m.MaxRuntimeSeconds = *in.MaxRuntimeSeconds
		}
		resumed := in.Enabled != nil && *in.Enabled && !m.Enabled
		if in.Enabled != nil {
			m.Enabled = *in.Enabled
		}
		if err := validate(&m); err != nil {
			return err
		}
		now := s.now()
		deadline := m.deadlineAfter(now)
		if m.State == StateRunning && m.lastStartedAt != nil {
			deadline = m.lastStartedAt.Add(secs(m.MaxRuntimeSeconds))
		}
		if resumed && m.State == StateLate {
			m.State = StateUp
			if m.LastCheckInAt == nil {
				m.State = StateNew
			}
		}
		m.UpdatedAt = now
		if _, err := tx.Exec(ctx, `UPDATE monitors SET name = $2, description = $3, cron = $4, timezone = $5, interval_seconds = $6,
				grace_seconds = $7, max_runtime_seconds = $8, enabled = $9, state = $10, deadline_at = $11, updated_at = $12
			WHERE id = $1`, m.ID, m.Name, m.Description, m.Cron, m.Timezone, m.IntervalSeconds,
			m.GraceSeconds, m.MaxRuntimeSeconds, m.Enabled, m.State, deadline, now); err != nil {
			return err
		}
		m.DeadlineAt = nil
		if m.Enabled {
			m.DeadlineAt = &deadline
		}
		out = m
		return nil
	})
	return out, err
}

// Delete removes a monitor and its check-ins.
func (s *Service) Delete(ctx context.Context, id string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM monitors WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// RotateToken replaces the check-in token at once; the old URL stops working.
func (s *Service) RotateToken(ctx context.Context, id string) (Monitor, error) {
	token := newToken()
	tag, err := s.db.Exec(ctx, `UPDATE monitors SET token_hash = $2, token_prefix = $3, updated_at = $4 WHERE id = $1`,
		id, hashToken(token), tokenPrefix(token), s.now())
	if err != nil {
		return Monitor{}, err
	}
	if tag.RowsAffected() == 0 {
		return Monitor{}, ErrNotFound
	}
	m, err := s.Get(ctx, id)
	m.Token, m.CheckInURL = token, s.checkInURL(token)
	return m, err
}

// CheckInByToken records a check-in sent to the secret check-in URL.
func (s *Service) CheckInByToken(ctx context.Context, token string, in CheckInInput) (CheckIn, error) {
	if !LooksLikeToken(token) {
		return CheckIn{}, ErrNotFound
	}
	return s.checkIn(ctx, `m.token_hash = $1`, hashToken(token), in, SourceURL)
}

// CheckIn records a check-in sent through the authenticated API.
func (s *Service) CheckIn(ctx context.Context, monitorID string, in CheckInInput) (CheckIn, error) {
	return s.checkIn(ctx, `m.id = $1`, monitorID, in, SourceAPI)
}

func (s *Service) checkIn(ctx context.Context, where string, key any, in CheckInInput, source string) (CheckIn, error) {
	if err := normaliseCheckIn(&in); err != nil {
		return CheckIn{}, err
	}
	var ci CheckIn
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var appEnabled bool
		m, err := scanMonitor(tx.QueryRow(ctx, `SELECT `+monitorCols+`, a.enabled FROM monitors m
			JOIN applications a ON a.id = m.application_id WHERE `+where+` FOR UPDATE OF m`, key), &appEnabled)
		switch {
		case err != nil:
			return err
		case !m.Enabled:
			return ErrPaused
		case !appEnabled:
			return ErrAppDisabled
		}
		now := s.now()
		var recent int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM check_ins WHERE monitor_id = $1 AND created_at > $2`,
			m.ID, now.Add(-RateWindow)).Scan(&recent); err != nil {
			return err
		}
		if recent >= RateLimit {
			return ErrRateLimited
		}

		ci = CheckIn{ID: ids.New("chk"), MonitorID: m.ID, Kind: in.Kind, Message: in.Message,
			DurationMS: in.DurationMS, Source: source, CreatedAt: now}
		if ci.DurationMS == nil && in.Kind != KindStart && m.lastStartedAt != nil && !now.Before(*m.lastStartedAt) {
			d := now.Sub(*m.lastStartedAt).Milliseconds()
			ci.DurationMS = &d
		}

		prev := m.State
		var deadline time.Time
		var started *time.Time
		switch in.Kind {
		case KindStart:
			m.State, deadline, started = StateRunning, now.Add(secs(m.MaxRuntimeSeconds)), &now
		case KindSuccess:
			m.State, deadline = StateUp, m.deadlineAfter(now)
		case KindFail:
			m.State, deadline = StateFailed, m.deadlineAfter(now)
		}
		m.LastCheckInAt, m.LastKind, m.LastMessage, m.lastStartedAt, m.DeadlineAt = &now, &in.Kind, &in.Message, started, &deadline

		if _, err := tx.Exec(ctx, `INSERT INTO check_ins (id, monitor_id, kind, message, duration_ms, source, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, ci.ID, ci.MonitorID, ci.Kind, ci.Message, ci.DurationMS, ci.Source, ci.CreatedAt); err != nil {
			return fmt.Errorf("record check-in: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE monitors SET state = $2, last_check_in_at = $3, last_kind = $4, last_message = $5,
				last_started_at = $6, deadline_at = $7 WHERE id = $1`,
			m.ID, m.State, now, in.Kind, in.Message, started, deadline); err != nil {
			return err
		}

		var event string
		switch {
		case in.Kind == KindFail:
			event = webhooks.EventMonitorFailed
		case in.Kind == KindSuccess && (prev == StateLate || prev == StateFailed):
			event = webhooks.EventMonitorRecovered
		}
		if event != "" {
			data := func() (any, error) {
				return map[string]any{"monitor": m, "check_in": ci, "previous_state": prev}, nil
			}
			if err := webhooks.Emit(ctx, tx, m.ApplicationID, event, data, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.o.Metrics.CheckIn(ci.Kind)
	}
	return ci, err
}

// CheckInParams filters a monitor's check-in history. Results are newest first.
type CheckInParams struct {
	MonitorID string
	Limit     int
	Cursor    string
}

// CheckInPage is one page of check-in history.
type CheckInPage struct {
	CheckIns   []CheckIn `json:"check_ins"`
	NextCursor string    `json:"next_cursor,omitempty"`
}

// CheckIns lists a monitor's check-ins.
func (s *Service) CheckIns(ctx context.Context, p CheckInParams) (CheckInPage, error) {
	switch {
	case p.Limit <= 0:
		p.Limit = 50
	case p.Limit > 200:
		p.Limit = 200
	}
	rows, err := s.db.Query(ctx, `SELECT id, monitor_id, kind, message, duration_ms, source, created_at FROM check_ins
		WHERE monitor_id = $1 AND ($2 = '' OR id < $2) ORDER BY id DESC LIMIT $3`, p.MonitorID, p.Cursor, p.Limit+1)
	if err != nil {
		return CheckInPage{}, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (CheckIn, error) {
		var c CheckIn
		err := r.Scan(&c.ID, &c.MonitorID, &c.Kind, &c.Message, &c.DurationMS, &c.Source, &c.CreatedAt)
		c.CreatedAt = c.CreatedAt.UTC()
		return c, err
	})
	if err != nil {
		return CheckInPage{}, err
	}
	page := CheckInPage{CheckIns: list}
	if len(list) > p.Limit {
		page.CheckIns = list[:p.Limit]
		page.NextCursor = list[p.Limit-1].ID
	}
	if page.CheckIns == nil {
		page.CheckIns = []CheckIn{}
	}
	return page, nil
}

// Reasons a monitor went late, in monitor.late events.
const (
	ReasonMissed     = "missed"     // no check-in arrived by the deadline
	ReasonUnfinished = "unfinished" // a start arrived, but no success or fail within max_runtime_seconds
)

const sweepBatch = 100

// Sweep marks every overdue monitor late and emits monitor.late for each, in
// batches. Several instances may sweep at once: SKIP LOCKED hands each overdue
// monitor to one of them, and the state change makes the others' passes no-ops.
// Monitors of disabled applications are left alone, like their tasks.
func (s *Service) Sweep(ctx context.Context) (int, error) {
	total := 0
	for {
		n, err := s.sweepBatch(ctx)
		total += n
		if err != nil || n < sweepBatch {
			return total, err
		}
	}
}

func (s *Service) sweepBatch(ctx context.Context) (int, error) {
	n := 0
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		n = 0
		now := s.now()
		rows, err := tx.Query(ctx, `SELECT `+monitorCols+` FROM monitors m JOIN applications a ON a.id = m.application_id
			WHERE m.enabled AND a.enabled AND m.state IN ('new', 'up', 'running', 'failed') AND m.deadline_at < $1
			ORDER BY m.deadline_at LIMIT $2 FOR UPDATE OF m SKIP LOCKED`, now, sweepBatch)
		if err != nil {
			return err
		}
		due, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Monitor, error) { return scanMonitor(r) })
		if err != nil {
			return err
		}
		for _, m := range due {
			prev, lateSince := m.State, *m.DeadlineAt
			reason := ReasonMissed
			if prev == StateRunning {
				reason = ReasonUnfinished
			}
			if _, err := tx.Exec(ctx, `UPDATE monitors SET state = 'late' WHERE id = $1`, m.ID); err != nil {
				return err
			}
			m.State = StateLate
			data := func() (any, error) {
				return map[string]any{"monitor": m, "previous_state": prev, "reason": reason, "deadline": lateSince}, nil
			}
			if err := webhooks.Emit(ctx, tx, m.ApplicationID, webhooks.EventMonitorLate, data, now); err != nil {
				return err
			}
			s.o.Logger.Info("monitor is late", "monitor_id", m.ID, "application_id", m.ApplicationID,
				"reason", reason, "deadline", lateSince)
		}
		n = len(due)
		return nil
	})
	return n, err
}

// Run sweeps every SweepInterval until ctx is canceled.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(s.o.SweepInterval)
	defer t.Stop()
	for {
		if _, err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
			s.o.Logger.Error("monitor sweep failed", "err", err)
			s.o.Metrics.BackgroundError("monitors")
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
