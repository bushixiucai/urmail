package engine

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func tp(t time.Time) *time.Time { return &t }

func TestClampRemoteTime(t *testing.T) {
	base := t0
	observed := t0.Add(time.Hour)
	cases := []struct {
		name    string
		claimed *time.Time
		base    time.Time
		want    time.Time
		anomaly bool
	}{
		{"nil claimed uses observed", nil, base, observed, false},
		{"zero claimed uses observed", tp(time.Time{}), base, observed, false},
		{"inside window kept", tp(t0.Add(30 * time.Minute)), base, t0.Add(30 * time.Minute), false},
		{"future claim clamped to observed (2099)", tp(time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)), base, observed, true},
		{"before base clamped to base", tp(t0.Add(-30 * time.Minute)), base, base, false},
		{"far past clamped to base and anomalous", tp(t0.Add(-72 * time.Hour)), base, base, true},
		{"zero base = no lower bound", tp(t0.Add(-72 * time.Hour)), time.Time{}, t0.Add(-72 * time.Hour), true},
		{"future within 24h still clamped but not anomalous", tp(observed.Add(time.Hour)), base, observed, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, anomaly := ClampRemoteTime(c.claimed, c.base, observed)
			if !got.Equal(c.want) || anomaly != c.anomaly {
				t.Fatalf("got (%v,%v), want (%v,%v)", got, anomaly, c.want, c.anomaly)
			}
		})
	}
}

func TestResolveConflict(t *testing.T) {
	cases := []struct {
		name         string
		policy       string
		local, rem   time.Time
		winner       Winner
		nearSimulate bool
	}{
		{"remote newer wins", "lww", t0, t0.Add(time.Minute), WinnerRemote, false},
		{"local newer wins", "lww", t0.Add(time.Minute), t0, WinnerLocal, false},
		{"within epsilon tie goes local", "lww", t0, t0.Add(3 * time.Second), WinnerLocal, true},
		{"within epsilon remote newer still local", "lww", t0, t0.Add(ClockEpsilon), WinnerLocal, true},
		{"just outside epsilon remote wins", "lww", t0, t0.Add(ClockEpsilon + time.Second), WinnerRemote, false},
		{"remote_wins ignores times", "remote_wins", t0.Add(time.Hour), t0, WinnerRemote, false},
		{"local_wins ignores times", "local_wins", t0, t0.Add(time.Hour), WinnerLocal, false},
		{"unknown policy behaves as lww", "", t0, t0.Add(time.Hour), WinnerRemote, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ResolveConflict(c.policy, c.local, c.rem)
			if got.Winner != c.winner || got.Near != c.nearSimulate {
				t.Fatalf("got %+v, want winner=%s near=%v", got, c.winner, c.nearSimulate)
			}
		})
	}
}

func TestEditWinsOverDelete(t *testing.T) {
	cases := []struct {
		name         string
		policy       string
		del, edit    time.Time
		editWinsWant bool
	}{
		{"edit after delete wins", "lww", t0, t0.Add(time.Minute), true},
		{"delete clearly after edit loses edit", "lww", t0.Add(time.Minute), t0, false},
		{"uncertain window keeps the edit", "lww", t0, t0.Add(-2 * time.Second), true},
		{"remote_wins keeps edit", "remote_wins", t0.Add(time.Hour), t0, true},
		{"local_wins keeps delete", "local_wins", t0, t0.Add(time.Hour), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := EditWinsOverDelete(c.policy, c.del, c.edit); got != c.editWinsWant {
				t.Fatalf("got %v want %v", got, c.editWinsWant)
			}
		})
	}
}

func TestSanitizeLocalTime(t *testing.T) {
	now := t0.Add(time.Hour)
	if got := SanitizeLocalTime(now.Add(48*time.Hour), now, now); !got.Equal(now) {
		t.Fatalf("future local time must clamp to now, got %v", got)
	}
	if got := SanitizeLocalTime(t0, now, now); !got.Equal(t0) {
		t.Fatalf("sane local time must be kept, got %v", got)
	}
}

// ClassifyPull 的表驱动：覆盖 §7.1 / §7.3 的全部行。
func TestClassifyPullMatrix(t *testing.T) {
	later, earlier := t0.Add(time.Minute), t0.Add(-time.Minute)
	base := PullInput{HasMapping: true, LocalExists: true, Policy: "lww", TLocal: t0, TRemote: t0, SchedClass: "personal"}
	with := func(f func(*PullInput)) PullInput { in := base; f(&in); return in }
	cases := []struct {
		name     string
		in       PullInput
		kind     ActionKind
		reason   string
		loser    string
		rebase   bool
		hasConfl bool
	}{
		{"no mapping, remote new", PullInput{Policy: "lww"}, ActCreateLocal, "", "", false, false},
		{"no mapping, remote deleted", PullInput{RemoteDeleted: true}, ActNone, "", "", false, false},
		{"mapping but local row purged → recreate", with(func(i *PullInput) { i.LocalExists = false; i.RemoteChanged = true }), ActCreateLocal, "", "", false, false},
		{"unchanged both", base, ActNone, "", "", false, false},
		{"remote changed only", with(func(i *PullInput) { i.RemoteChanged = true }), ActApplyRemote, "", "", false, false},
		{"remote changed but equals local → baseline only", with(func(i *PullInput) { i.RemoteChanged = true; i.RemoteEqualsLocal = true; i.LocalChanged = true }), ActBaselineOnly, "", "", false, false},
		{"local changed only", with(func(i *PullInput) { i.LocalChanged = true }), ActKeepLocal, "", "", false, false},
		{"both changed, remote newer", with(func(i *PullInput) { i.LocalChanged, i.RemoteChanged, i.TRemote = true, true, later }), ActApplyRemote, "lww_lost_local", "local", false, true},
		{"both changed, local newer", with(func(i *PullInput) { i.LocalChanged, i.RemoteChanged, i.TLocal, i.TRemote = true, true, later, earlier }), ActKeepLocal, "lww_lost_remote", "remote", false, true},
		{"both changed, near simultaneous tie → local", with(func(i *PullInput) { i.LocalChanged, i.RemoteChanged, i.TRemote = true, true, t0.Add(2*time.Second) }), ActKeepLocal, "lww_lost_remote", "remote", false, true},
		{"both changed, remote_wins", with(func(i *PullInput) {
			i.LocalChanged, i.RemoteChanged, i.Policy, i.TLocal = true, true, "remote_wins", later
		}), ActApplyRemote, "lww_lost_local", "local", false, true},
		{"both changed, local_wins", with(func(i *PullInput) {
			i.LocalChanged, i.RemoteChanged, i.Policy, i.TRemote = true, true, "local_wins", later
		}), ActKeepLocal, "lww_lost_remote", "remote", false, true},
		{"organizer both changed → remote wins + SCHED_REBASE even if local newer", with(func(i *PullInput) {
			i.LocalChanged, i.RemoteChanged, i.SchedClass, i.TLocal, i.TRemote = true, true, "organizer", later, earlier
		}), ActApplyRemote, "lww_lost_local", "local", true, true},
		{"attendee both changed → SCHED_REBASE", with(func(i *PullInput) { i.LocalChanged, i.RemoteChanged, i.SchedClass = true, true, "attendee" }), ActApplyRemote, "lww_lost_local", "local", true, true},
		{"foreign class is not scheduling-managed", with(func(i *PullInput) {
			i.LocalChanged, i.RemoteChanged, i.SchedClass, i.TRemote = true, true, "foreign", later
		}), ActApplyRemote, "lww_lost_local", "local", false, true},
		{"remote deleted, local unchanged", with(func(i *PullInput) { i.RemoteDeleted = true }), ActDeleteLocal, "", "", false, false},
		{"remote deleted beats local edit", with(func(i *PullInput) { i.RemoteDeleted, i.LocalChanged = true, true }), ActDeleteLocal, "remote_deleted_local_edit", "local", false, true},
		{"local deleted, remote unchanged → push delete", with(func(i *PullInput) { i.LocalDeleted, i.LocalChanged = true, true }), ActKeepLocal, "", "", false, false},
		{"both deleted", with(func(i *PullInput) { i.LocalDeleted, i.LocalChanged, i.RemoteDeleted = true, true, true }), ActMarkDeleted, "", "", false, false},
		{"local deleted, remote edited later → edit wins (restore)", with(func(i *PullInput) {
			i.LocalDeleted, i.LocalChanged, i.RemoteChanged, i.TRemote = true, true, true, later
		}), ActRestoreApply, "local_deleted_remote_edit", "local", false, true},
		{"local deleted much later than remote edit → delete wins", with(func(i *PullInput) {
			i.LocalDeleted, i.LocalChanged, i.RemoteChanged, i.TLocal, i.TRemote = true, true, true, later, earlier
		}), ActKeepLocal, "local_deleted_remote_edit", "remote", false, true},
		{"local deleted, remote edit equals local (converged)", with(func(i *PullInput) {
			i.LocalDeleted, i.LocalChanged, i.RemoteChanged, i.RemoteEqualsLocal = true, true, true, true
		}), ActKeepLocal, "", "", false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ClassifyPull(c.in)
			if got.Kind != c.kind {
				t.Fatalf("kind: got %s want %s (%+v)", got.Kind, c.kind, got)
			}
			if (got.Conflict != nil) != c.hasConfl {
				t.Fatalf("conflict presence: got %+v want %v", got.Conflict, c.hasConfl)
			}
			if got.Conflict != nil && (got.Conflict.Reason != c.reason || got.Conflict.Loser != c.loser || got.Conflict.SchedRebase != c.rebase) {
				t.Fatalf("conflict: got %+v want reason=%s loser=%s rebase=%v", got.Conflict, c.reason, c.loser, c.rebase)
			}
		})
	}
}

// 本地删除与远端编辑：不确定窗口内必须保编辑（任一方向的 ε 内）。
func TestClassifyPullDeleteVsEditUncertain(t *testing.T) {
	in := PullInput{HasMapping: true, LocalExists: true, LocalDeleted: true, LocalChanged: true, RemoteChanged: true, Policy: "lww", TLocal: t0, TRemote: t0.Add(-ClockEpsilon + time.Second)}
	if got := ClassifyPull(in); got.Kind != ActRestoreApply {
		t.Fatalf("edit must win inside the uncertainty window, got %s", got.Kind)
	}
}
