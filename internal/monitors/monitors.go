// Package monitors watches jobs that run outside Clockwork: AI scheduled tasks
// (ChatGPT, Claude), cron on other machines, CI jobs. The job checks in when it
// starts, succeeds or fails; Clockwork marks the monitor late when a check-in
// does not arrive by its deadline, and emits webhook events for late, failed
// and recovered jobs.
//
// A missing check-in is what raises the alert, so Clockwork never has to trust
// that a job reports its own failures: a job that never runs sends nothing.
package monitors

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/farhan-hilmy/clockwork/internal/schedule"
)

// States.
const (
	StateNew     = "new"     // created, no check-in yet
	StateUp      = "up"      // last check-in was success, next one not overdue
	StateRunning = "running" // a start arrived; waiting for success or fail
	StateLate    = "late"    // the deadline passed without a check-in
	StateFailed  = "failed"  // last check-in was fail
)

// Check-in kinds.
const (
	KindStart   = "start"
	KindSuccess = "success"
	KindFail    = "fail"
)

// Check-in sources.
const (
	SourceURL = "url" // the secret check-in URL
	SourceAPI = "api" // an authenticated API call (application key or admin token)
)

// Limits and defaults.
const (
	DefaultGrace      = 10 * time.Minute
	DefaultMaxRuntime = time.Hour
	MinInterval       = time.Minute
	MaxInterval       = 35 * 24 * time.Hour
	MinGrace          = time.Minute
	MaxGrace          = 7 * 24 * time.Hour
	MinMaxRuntime     = time.Minute
	MaxMaxRuntime     = 7 * 24 * time.Hour
	MaxMessageBytes   = 1024
	MaxDuration       = 30 * 24 * time.Hour
	// RateLimit is how many check-ins one monitor accepts per RateWindow.
	RateLimit  = 30
	RateWindow = time.Minute
)

// TokenPrefix starts every check-in token, so tokens are recognisable in logs and secret scanners.
const TokenPrefix = "cki_"

// CheckInPath is where check-ins are sent; the token follows it.
const CheckInPath = "/api/v1/check-ins/"

// Monitor is a job Clockwork expects to hear from.
type Monitor struct {
	ID                string     `json:"id"`
	ApplicationID     string     `json:"application_id"`
	Name              string     `json:"name"`
	Description       string     `json:"description"`
	Cron              *string    `json:"cron"`             // set, or IntervalSeconds
	Timezone          string     `json:"timezone"`         // for Cron
	IntervalSeconds   *int       `json:"interval_seconds"` // set, or Cron
	GraceSeconds      int        `json:"grace_seconds"`
	MaxRuntimeSeconds int        `json:"max_runtime_seconds"`
	Enabled           bool       `json:"enabled"`
	State             string     `json:"state"`
	TokenPrefix       string     `json:"token_prefix"`
	LastCheckInAt     *time.Time `json:"last_check_in_at"`
	LastKind          *string    `json:"last_kind"`
	LastMessage       *string    `json:"last_message"`
	DeadlineAt        *time.Time `json:"deadline_at"` // nil while paused
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`

	// Token and CheckInURL are only returned when a monitor is created or its token rotated.
	Token      string `json:"token,omitempty"`
	CheckInURL string `json:"check_in_url,omitempty"`

	lastStartedAt *time.Time
}

// CheckIn is one report from a monitored job.
type CheckIn struct {
	ID         string    `json:"id"`
	MonitorID  string    `json:"monitor_id"`
	Kind       string    `json:"kind"`
	Message    string    `json:"message"`
	DurationMS *int64    `json:"duration_ms"`
	Source     string    `json:"source"`
	CreatedAt  time.Time `json:"created_at"`
}

// CreateInput creates a monitor. Exactly one of Cron and IntervalSeconds is required.
type CreateInput struct {
	ApplicationID     string  `json:"application_id"` // set by the caller's principal for applications
	Name              string  `json:"name"`
	Description       string  `json:"description"`
	Cron              *string `json:"cron"`
	Timezone          string  `json:"timezone"`
	IntervalSeconds   *int    `json:"interval_seconds"`
	GraceSeconds      *int    `json:"grace_seconds"`
	MaxRuntimeSeconds *int    `json:"max_runtime_seconds"`
}

// UpdateInput changes a monitor. Nil fields are left alone. Setting Cron
// switches the monitor to a cron schedule; setting IntervalSeconds switches it
// to an interval.
type UpdateInput struct {
	Name              *string `json:"name"`
	Description       *string `json:"description"`
	Cron              *string `json:"cron"`
	Timezone          *string `json:"timezone"`
	IntervalSeconds   *int    `json:"interval_seconds"`
	GraceSeconds      *int    `json:"grace_seconds"`
	MaxRuntimeSeconds *int    `json:"max_runtime_seconds"`
	Enabled           *bool   `json:"enabled"`
}

// CheckInInput is what a job reports.
type CheckInInput struct {
	Kind       string `json:"kind"`
	Message    string `json:"message"`
	DurationMS *int64 `json:"duration_ms"`
}

// Errors returned by the service.
var (
	ErrNotFound = errors.New("monitor not found")
	// ErrPaused means the monitor is disabled; check-ins are refused.
	ErrPaused = errors.New("monitor is paused")
	// ErrAppDisabled means the monitor's application is disabled.
	ErrAppDisabled = errors.New("the monitor's application is disabled")
	// ErrRateLimited means the monitor received more than RateLimit check-ins in RateWindow.
	ErrRateLimited = errors.New("too many check-ins for this monitor; try again in a minute")
	// ErrLimit means the application already has the most monitors allowed.
	ErrLimit = errors.New("limit reached")
)

// ValidationError reports invalid fields.
type ValidationError struct{ Fields map[string]string }

func (e *ValidationError) Error() string { return fmt.Sprintf("validation failed: %v", e.Fields) }

// validate normalises m and checks its fields.
func validate(m *Monitor) error {
	fe := map[string]string{}
	m.Name = strings.TrimSpace(m.Name)
	switch n := utf8.RuneCountInString(m.Name); {
	case n == 0:
		fe["name"] = "is required"
	case n > 200:
		fe["name"] = "must be at most 200 characters"
	}
	m.Description = strings.TrimSpace(m.Description)
	if utf8.RuneCountInString(m.Description) > 2000 {
		fe["description"] = "must be at most 2000 characters"
	}
	if m.Cron != nil && strings.TrimSpace(*m.Cron) == "" {
		m.Cron = nil
	}
	if m.Timezone == "" {
		m.Timezone = "UTC"
	}
	switch {
	case m.Cron == nil && m.IntervalSeconds == nil:
		fe["cron"] = "set cron or interval_seconds: when the job is expected to run"
	case m.Cron != nil && m.IntervalSeconds != nil:
		fe["cron"] = "set either cron or interval_seconds, not both"
	case m.Cron != nil:
		c := strings.TrimSpace(*m.Cron)
		m.Cron = &c
		if _, err := schedule.LoadLocation(m.Timezone); err != nil {
			fe["timezone"] = err.Error()
			break
		}
		spec, err := schedule.Parse(c, m.Timezone)
		switch {
		case err != nil:
			fe["cron"] = err.Error()
		case spec.Next(time.Now()).IsZero():
			fe["cron"] = "never matches a date"
		}
	default:
		if d := secs(*m.IntervalSeconds); d < MinInterval || d > MaxInterval {
			fe["interval_seconds"] = fmt.Sprintf("must be between %d and %d", int(MinInterval.Seconds()), int(MaxInterval.Seconds()))
		}
	}
	if d := secs(m.GraceSeconds); d < MinGrace || d > MaxGrace {
		fe["grace_seconds"] = fmt.Sprintf("must be between %d and %d", int(MinGrace.Seconds()), int(MaxGrace.Seconds()))
	}
	if d := secs(m.MaxRuntimeSeconds); d < MinMaxRuntime || d > MaxMaxRuntime {
		fe["max_runtime_seconds"] = fmt.Sprintf("must be between %d and %d", int(MinMaxRuntime.Seconds()), int(MaxMaxRuntime.Seconds()))
	}
	if len(fe) > 0 {
		return &ValidationError{Fields: fe}
	}
	return nil
}

func secs(n int) time.Duration { return time.Duration(n) * time.Second }

// far is used as a deadline when a cron expression has no next occurrence.
var far = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

// expected returns when the job should next run after t.
func (m *Monitor) expected(t time.Time) time.Time {
	if m.IntervalSeconds != nil {
		return t.Add(secs(*m.IntervalSeconds))
	}
	spec, err := schedule.Parse(*m.Cron, m.Timezone)
	if err != nil {
		return far // validated on save; only an edited timezone database could get here
	}
	if n := spec.Next(t); !n.IsZero() {
		return n
	}
	return far
}

// deadlineAfter is the deadline for the next check-in when the job finished
// (or the monitor was created or changed) at t.
func (m *Monitor) deadlineAfter(t time.Time) time.Time {
	e := m.expected(t)
	if e.Equal(far) {
		return far
	}
	return e.Add(secs(m.GraceSeconds))
}

// normaliseCheckIn validates a check-in and cleans its message: valid UTF-8,
// no NUL bytes, at most MaxMessageBytes (cut on a character boundary).
func normaliseCheckIn(in *CheckInInput) error {
	in.Kind = strings.ToLower(strings.TrimSpace(in.Kind))
	if in.Kind == "" {
		in.Kind = KindSuccess
	}
	fe := map[string]string{}
	switch in.Kind {
	case KindStart, KindSuccess, KindFail:
	default:
		fe["kind"] = "must be start, success or fail"
	}
	if in.DurationMS != nil && (*in.DurationMS < 0 || *in.DurationMS > MaxDuration.Milliseconds()) {
		fe["duration_ms"] = fmt.Sprintf("must be between 0 and %d", MaxDuration.Milliseconds())
	}
	if len(fe) > 0 {
		return &ValidationError{Fields: fe}
	}
	msg := strings.ReplaceAll(strings.ToValidUTF8(in.Message, "\uFFFD"), "\x00", "")
	msg = strings.TrimSpace(msg)
	if len(msg) > MaxMessageBytes {
		cut := MaxMessageBytes
		for cut > 0 && !utf8.RuneStart(msg[cut]) {
			cut--
		}
		msg = msg[:cut]
	}
	in.Message = msg
	return nil
}

var tokenEncoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// newToken returns "cki_" plus 256 random bits.
func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand.Read never fails on supported platforms
	return TokenPrefix + tokenEncoding.EncodeToString(b)
}

// hashToken is how tokens are stored and looked up.
func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func tokenPrefix(token string) string { return token[:len(TokenPrefix)+6] }

// LooksLikeToken reports whether s has the shape of a check-in token, so
// obviously wrong values are refused without a database lookup.
func LooksLikeToken(s string) bool {
	return strings.HasPrefix(s, TokenPrefix) && len(s) > len(TokenPrefix)+10 && len(s) <= 100
}
