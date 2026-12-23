package monitors

import (
	"strings"
	"testing"
	"time"
)

func ptr[T any](v T) *T { return &v }

func TestValidate(t *testing.T) {
	ok := func() Monitor {
		return Monitor{Name: " nightly report ", IntervalSeconds: ptr(3600), GraceSeconds: 600, MaxRuntimeSeconds: 3600}
	}
	m := ok()
	if err := validate(&m); err != nil {
		t.Fatalf("valid monitor rejected: %v", err)
	}
	if m.Name != "nightly report" || m.Timezone != "UTC" {
		t.Errorf("not normalised: %q %q", m.Name, m.Timezone)
	}

	cases := map[string]struct {
		edit  func(*Monitor)
		field string
	}{
		"no name":          {func(m *Monitor) { m.Name = "  " }, "name"},
		"no schedule":      {func(m *Monitor) { m.IntervalSeconds = nil }, "cron"},
		"both schedules":   {func(m *Monitor) { m.Cron = ptr("0 9 * * *") }, "cron"},
		"bad cron":         {func(m *Monitor) { m.IntervalSeconds, m.Cron = nil, ptr("every day") }, "cron"},
		"bad timezone":     {func(m *Monitor) { m.IntervalSeconds, m.Cron, m.Timezone = nil, ptr("0 9 * * *"), "Mars/Base" }, "timezone"},
		"interval too low": {func(m *Monitor) { m.IntervalSeconds = ptr(30) }, "interval_seconds"},
		"interval too big": {func(m *Monitor) { m.IntervalSeconds = ptr(int(MaxInterval.Seconds()) + 1) }, "interval_seconds"},
		"grace too low":    {func(m *Monitor) { m.GraceSeconds = 10 }, "grace_seconds"},
		"runtime too big":  {func(m *Monitor) { m.MaxRuntimeSeconds = int(MaxMaxRuntime.Seconds()) + 1 }, "max_runtime_seconds"},
		"never matches":    {func(m *Monitor) { m.IntervalSeconds, m.Cron = nil, ptr("0 0 30 2 *") }, "cron"},
	}
	for name, c := range cases {
		m := ok()
		c.edit(&m)
		err := validate(&m)
		ve, isVE := err.(*ValidationError)
		if !isVE || ve.Fields[c.field] == "" {
			t.Errorf("%s: got %v, want an error on %s", name, err, c.field)
		}
	}
}

func TestNormaliseCheckIn(t *testing.T) {
	in := CheckInInput{Message: "  ok\x00 "}
	if err := normaliseCheckIn(&in); err != nil || in.Kind != KindSuccess || in.Message != "ok" {
		t.Fatalf("got %+v %v", in, err)
	}
	// A long message is cut on a character boundary, never inside one.
	in = CheckInInput{Kind: "FAIL", Message: strings.Repeat("é", MaxMessageBytes)}
	if err := normaliseCheckIn(&in); err != nil {
		t.Fatal(err)
	}
	if in.Kind != KindFail || len(in.Message) > MaxMessageBytes || !strings.HasSuffix(in.Message, "é") {
		t.Errorf("kind %q, message of %d bytes", in.Kind, len(in.Message))
	}
	for _, bad := range []CheckInInput{{Kind: "done"}, {DurationMS: ptr(int64(-1))}, {DurationMS: ptr(MaxDuration.Milliseconds() + 1)}} {
		if err := normaliseCheckIn(&bad); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}

func TestDeadlines(t *testing.T) {
	at := time.Date(2026, 3, 28, 2, 0, 0, 0, time.UTC) // 03:00 in Berlin
	m := Monitor{IntervalSeconds: ptr(3600), GraceSeconds: 600}
	if got, want := m.deadlineAfter(at), at.Add(70*time.Minute); !got.Equal(want) {
		t.Errorf("interval: %s, want %s", got, want)
	}
	// 02:30 does not exist in Berlin on 29 March 2026 (clocks spring forward),
	// so the next run is on the 30th.
	m = Monitor{Cron: ptr("30 2 * * *"), Timezone: "Europe/Berlin", GraceSeconds: 600}
	want := time.Date(2026, 3, 30, 0, 40, 0, 0, time.UTC) // 02:30 CEST + 10 min
	if got := m.deadlineAfter(at); !got.Equal(want) {
		t.Errorf("cron over DST: %s, want %s", got, want)
	}
}

func TestToken(t *testing.T) {
	tok := newToken()
	if !LooksLikeToken(tok) || len(tok) != len(TokenPrefix)+52 {
		t.Fatalf("token %q", tok)
	}
	if newToken() == tok {
		t.Fatal("tokens repeat")
	}
	for _, bad := range []string{"", "cki_", "cwk_" + tok[4:], tok + strings.Repeat("a", 100)} {
		if LooksLikeToken(bad) {
			t.Errorf("%q looks like a token", bad)
		}
	}
}
