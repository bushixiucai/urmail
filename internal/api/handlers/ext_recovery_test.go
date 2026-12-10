package handlers

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

type recoveryProbe struct {
	calls int
	value bool
	err   error
}

func (p *recoveryProbe) query(context.Context) (bool, error) {
	p.calls++
	return p.value, p.err
}

func newRecoveryProviderForTest(p *recoveryProbe, now *time.Time) *pgRecoveryProvider {
	return &pgRecoveryProvider{query: p.query, now: func() time.Time { return *now }}
}

// A failing read is remembered for the backoff window instead of hitting the
// database on every request, and the failure is logged.
func TestPGRecoveryProvider_ErrorBacksOffAndLogs(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(prev)

	probe := &recoveryProbe{err: errors.New("db down")}
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	p := newRecoveryProviderForTest(probe, &now)

	// Never read successfully + DB error => "not active" (documented decision), no panic.
	for i := 0; i < 100; i++ {
		if p.RecoveryActive(context.Background()) {
			t.Fatal("never-read state with a failing database must not report recovery")
		}
	}
	if probe.calls != 1 {
		t.Fatalf("100 requests inside the backoff window must cost one query, got %d", probe.calls)
	}
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "ext recovery state read failed") {
		t.Fatalf("a warning must be logged, got %q", logs.String())
	}

	// Still failing after the backoff: exactly one more attempt.
	now = now.Add(recoveryErrorBackoff)
	p.RecoveryActive(context.Background())
	p.RecoveryActive(context.Background())
	if probe.calls != 2 {
		t.Fatalf("expected one retry after the backoff, got %d calls", probe.calls)
	}

	// The database comes back and reports recovery mode.
	probe.err, probe.value = nil, true
	now = now.Add(recoveryErrorBackoff)
	if !p.RecoveryActive(context.Background()) {
		t.Fatal("recovered database must be honoured")
	}
	calls := probe.calls
	if !p.RecoveryActive(context.Background()) || probe.calls != calls {
		t.Fatal("successful reads are cached for the TTL")
	}
}

// After a successful read, a later failure keeps the last known value (a
// transient outage must neither drop nor invent recovery mode) and backs off.
func TestPGRecoveryProvider_KeepsLastKnownValueOnError(t *testing.T) {
	probe := &recoveryProbe{value: true}
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	p := newRecoveryProviderForTest(probe, &now)
	if !p.RecoveryActive(context.Background()) {
		t.Fatal("initial read must report recovery")
	}

	now = now.Add(recoveryProviderTTL)
	probe.err = errors.New("db down")
	calls := probe.calls
	for i := 0; i < 50; i++ {
		if !p.RecoveryActive(context.Background()) {
			t.Fatal("last known recovery state must be kept while the database is failing")
		}
	}
	if probe.calls != calls+1 {
		t.Fatalf("failing reads must back off (expected 1 attempt, got %d)", probe.calls-calls)
	}

	// Inactive stays inactive too, and recovery flips as soon as the DB says so.
	probe.err, probe.value = nil, false
	now = now.Add(recoveryErrorBackoff)
	if p.RecoveryActive(context.Background()) {
		t.Fatal("database reports recovery off")
	}
}

func TestPGRecoveryProvider_NilPoolIsInactive(t *testing.T) {
	var p *pgRecoveryProvider
	if p.RecoveryActive(context.Background()) {
		t.Fatal("nil provider must be inactive")
	}
	if (&pgRecoveryProvider{}).RecoveryActive(context.Background()) {
		t.Fatal("provider without pool must be inactive")
	}
}
