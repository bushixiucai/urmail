package catalog

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

var freshnessNow = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

// freshnessEnv serves a mutable signed index so sync behaviour can be exercised across
// successive publications (including rollbacks, legacy indexes and expiry).
type freshnessEnv struct {
	t    *testing.T
	priv ed25519.PrivateKey
	svc  *Service
	src  SourceRecord
	st   *memStore
	logs *observer.ObservedLogs

	mu  sync.Mutex
	raw []byte
	sig string
	now time.Time
}

func newFreshnessEnv(t *testing.T) *freshnessEnv {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	env := &freshnessEnv{t: t, priv: priv, st: newMemStore(), now: freshnessNow}
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		env.mu.Lock()
		defer env.mu.Unlock()
		body := env.raw
		if req.URL.Path == "/index.json.sig" {
			body = []byte(env.sig)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
	})}
	core, logs := observer.New(zapcore.DebugLevel)
	env.logs = logs
	env.svc = NewService(env.st, client)
	env.svc.SetLogger(zap.New(core))
	env.svc.clock = func() time.Time {
		env.mu.Lock()
		defer env.mu.Unlock()
		return env.now
	}
	src, err := env.svc.AddSource(context.Background(), SourceRecord{
		Name:         "Official",
		IndexURL:     "https://catalog.example.com/index.json",
		Publisher:    "urmail-official",
		PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("AddSource: %v", err)
	}
	env.src = src
	return env
}

func (e *freshnessEnv) publish(idx Index) {
	e.t.Helper()
	raw, err := json.Marshal(idx)
	if err != nil {
		e.t.Fatalf("marshal: %v", err)
	}
	e.publishRaw(raw)
}

func (e *freshnessEnv) publishRaw(raw []byte) {
	e.t.Helper()
	sig, err := SignIndex(raw, e.priv)
	if err != nil {
		e.t.Fatalf("SignIndex: %v", err)
	}
	e.mu.Lock()
	e.raw, e.sig = raw, sig
	e.mu.Unlock()
}

func (e *freshnessEnv) setNow(t time.Time) {
	e.mu.Lock()
	e.now = t
	e.mu.Unlock()
}

func (e *freshnessEnv) sync() (*Index, error) {
	return e.svc.SyncSource(context.Background(), e.src.ID)
}

func (e *freshnessEnv) cachedSequence() int64 {
	stored, err := e.st.GetSource(context.Background(), e.src.ID)
	if err != nil {
		e.t.Fatalf("GetSource: %v", err)
	}
	seq, err := IndexSequenceOf(stored.CachedIndex)
	if err != nil {
		e.t.Fatalf("IndexSequenceOf(cached): %v", err)
	}
	return seq
}

func baseIndex(seq int64, expires *time.Time) Index {
	return Index{
		SchemaVersion: 1,
		Sequence:      seq,
		GeneratedAt:   freshnessNow.Add(-time.Hour),
		ExpiresAt:     expires,
		Publisher:     "urmail-official",
		Plugins: []CatalogItem{{
			ID: "demo", Name: "Demo", Kind: KindPlugin, Publisher: "urmail-official",
			Releases: []ReleaseEntry{{
				Version: "1.1.0", Digest: "sha256:abcd", DownloadURL: "https://catalog.example.com/demo.urplug",
				Compatibility: &CatalogCompatibility{CoreSDK: "^2.0.0", HostABI: "^2.0.0", HostAPI: "^1.0.0", UrmailVersion: ">=1.0.0"},
			}},
		}},
	}
}

func inDays(d int) *time.Time {
	t := freshnessNow.Add(time.Duration(d) * 24 * time.Hour)
	return &t
}

func (e *freshnessEnv) countLogs(level zapcore.Level, substr string) int {
	n := 0
	for _, l := range e.logs.All() {
		if l.Level == level && bytes.Contains([]byte(l.Message), []byte(substr)) {
			n++
		}
	}
	return n
}

func TestSyncLegacyIndexAcceptedOnceWithWarning(t *testing.T) {
	env := newFreshnessEnv(t)
	// Exactly what the live index.json looks like today: no sequence / expires_at.
	env.publishRaw([]byte(`{"schema_version":1,"generated_at":"2026-12-10T05:28:57Z","publisher":"urmail-official",` +
		`"plugins":[{"id":"demo","name":"Demo","kind":"plugin","publisher":"urmail-official","releases":[{"version":"1.0.0","digest":"sha256:abcd","published_at":"2026-12-10T04:15:57Z"}]}]}`))
	idx, err := env.sync()
	if err != nil {
		t.Fatalf("legacy index must be accepted on first sync: %v", err)
	}
	if idx.Sequence != 0 || idx.ExpiresAt != nil {
		t.Fatalf("unexpected legacy decode: %+v", idx)
	}
	if got := env.cachedSequence(); got != 0 {
		t.Fatalf("legacy index must be recorded as sequence 0, got %d", got)
	}
	if env.countLogs(zapcore.WarnLevel, "legacy compatibility mode") != 1 {
		t.Fatalf("expected one legacy warning, logs=%v", env.logs.All())
	}
	// Re-syncing the same legacy index is still fine until a hardened one has been seen.
	if _, err := env.sync(); err != nil {
		t.Fatalf("legacy re-sync before migration: %v", err)
	}
}

// Deployment order: core first (accepts legacy), catalog later (publishes sequence>=1).
// After the first hardened index the source is in strict mode and legacy replays fail.
func TestSyncMigrationFromLegacyToStrict(t *testing.T) {
	env := newFreshnessEnv(t)
	legacy := baseIndex(0, nil)
	env.publish(legacy)
	if _, err := env.sync(); err != nil {
		t.Fatalf("legacy: %v", err)
	}

	env.publish(baseIndex(1, inDays(180)))
	if _, err := env.sync(); err != nil {
		t.Fatalf("first hardened index: %v", err)
	}
	if got := env.cachedSequence(); got != 1 {
		t.Fatalf("cached sequence = %d, want 1", got)
	}

	// Replaying the legacy (unsequenced) index is now a rollback.
	env.publish(legacy)
	_, err := env.sync()
	if !errors.Is(err, ErrIndexRollback) {
		t.Fatalf("expected ErrIndexRollback for legacy replay, got %v", err)
	}
	if got := env.cachedSequence(); got != 1 {
		t.Fatalf("cache must be untouched after rejection, sequence=%d", got)
	}
}

func TestSyncRejectsSequenceRollbackButAllowsEqualAndNewer(t *testing.T) {
	env := newFreshnessEnv(t)
	env.publish(baseIndex(5, inDays(30)))
	if _, err := env.sync(); err != nil {
		t.Fatalf("seq 5: %v", err)
	}

	env.publish(baseIndex(4, inDays(30)))
	_, err := env.sync()
	if !errors.Is(err, ErrIndexRollback) || !errors.Is(err, ErrFetchFailed) {
		t.Fatalf("expected rollback error wrapping ErrFetchFailed, got %v", err)
	}
	stored, _ := env.st.GetSource(context.Background(), env.src.ID)
	if stored.LastError == "" {
		t.Fatal("rollback must be recorded in LastError")
	}
	if env.countLogs(zapcore.ErrorLevel, "catalog index rejected") == 0 {
		t.Fatal("rollback must be logged")
	}
	if got := env.cachedSequence(); got != 5 {
		t.Fatalf("cached sequence regressed to %d", got)
	}

	env.publish(baseIndex(5, inDays(30)))
	if _, err := env.sync(); err != nil {
		t.Fatalf("equal sequence is idempotent: %v", err)
	}
	env.publish(baseIndex(6, inDays(30)))
	if _, err := env.sync(); err != nil {
		t.Fatalf("newer sequence: %v", err)
	}
	if got := env.cachedSequence(); got != 6 {
		t.Fatalf("cached sequence = %d, want 6", got)
	}
}

func TestSyncRejectsExpiredIndexWithoutBypass(t *testing.T) {
	env := newFreshnessEnv(t)
	env.publish(baseIndex(1, inDays(10)))
	if _, err := env.sync(); err != nil {
		t.Fatalf("fresh: %v", err)
	}

	env.setNow(freshnessNow.Add(11 * 24 * time.Hour))
	_, err := env.sync()
	if !errors.Is(err, ErrIndexExpired) {
		t.Fatalf("expected ErrIndexExpired, got %v", err)
	}
	if env.countLogs(zapcore.ErrorLevel, "catalog index rejected") == 0 {
		t.Fatal("expiry must be logged")
	}
	// Boundary: now == expires_at is expired.
	env.setNow(*inDays(10))
	if _, err := env.sync(); !errors.Is(err, ErrIndexExpired) {
		t.Fatalf("expires_at boundary must be expired, got %v", err)
	}
}

func TestSyncRejectsMalformedFreshnessMetadata(t *testing.T) {
	cases := map[string]Index{
		"sequence without expires_at": baseIndex(3, nil),
		"expires_at without sequence": baseIndex(0, inDays(30)),
		"negative sequence":           baseIndex(-1, inDays(30)),
	}
	for name, idx := range cases {
		t.Run(name, func(t *testing.T) {
			env := newFreshnessEnv(t)
			env.publish(idx)
			if _, err := env.sync(); !errors.Is(err, ErrInvalidIndex) {
				t.Fatalf("expected ErrInvalidIndex, got %v", err)
			}
		})
	}

	t.Run("expires_at not after generated_at", func(t *testing.T) {
		env := newFreshnessEnv(t)
		idx := baseIndex(1, inDays(30))
		exp := idx.GeneratedAt.Add(-time.Minute)
		idx.ExpiresAt = &exp
		env.publish(idx)
		if _, err := env.sync(); !errors.Is(err, ErrInvalidIndex) {
			t.Fatalf("expected ErrInvalidIndex, got %v", err)
		}
	})
}

func TestSyncRejectsReleaseWithoutDigest(t *testing.T) {
	for _, hardened := range []bool{false, true} {
		env := newFreshnessEnv(t)
		var idx Index
		if hardened {
			idx = baseIndex(1, inDays(30))
		} else {
			idx = baseIndex(0, nil)
		}
		idx.Plugins[0].Releases = append(idx.Plugins[0].Releases, ReleaseEntry{Version: "1.2.0", DownloadURL: "https://x/y.urplug"})
		env.publish(idx)
		_, err := env.sync()
		if !errors.Is(err, ErrDigestMissing) {
			t.Fatalf("hardened=%v: expected ErrDigestMissing, got %v", hardened, err)
		}
		if got := env.cachedSequence(); got != 0 {
			t.Fatalf("invalid index must not be cached (sequence=%d)", got)
		}
		stored, _ := env.st.GetSource(context.Background(), env.src.ID)
		if len(stored.CachedIndex) != 0 {
			t.Fatal("invalid index must not be cached")
		}
	}

	// Theme releases are covered too.
	env := newFreshnessEnv(t)
	idx := baseIndex(1, inDays(30))
	idx.Themes = []CatalogItem{{ID: "th", Kind: KindTheme, Releases: []ReleaseEntry{{Version: "1.0.0"}}}}
	env.publish(idx)
	if _, err := env.sync(); !errors.Is(err, ErrDigestMissing) {
		t.Fatalf("theme without digest: expected ErrDigestMissing, got %v", err)
	}
}

func TestSyncSignatureIsCheckedBeforeFreshness(t *testing.T) {
	env := newFreshnessEnv(t)
	env.publish(baseIndex(7, inDays(30)))
	env.mu.Lock()
	env.sig = base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	env.mu.Unlock()
	if _, err := env.sync(); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}
}

func TestAvailableUpdatesIgnoresExpiredCachedIndex(t *testing.T) {
	env := newFreshnessEnv(t)
	env.publish(baseIndex(1, inDays(10)))
	if _, err := env.sync(); err != nil {
		t.Fatalf("sync: %v", err)
	}
	core := contracts.CurrentCoreContracts("1.3.2")
	installed := []InstalledSummary{{ID: "demo", Kind: KindPlugin, Version: "1.0.0"}}

	ups, err := env.svc.AvailableUpdates(context.Background(), installed, core, "")
	if err != nil || len(ups) != 1 {
		t.Fatalf("fresh cache should offer update, got %v err=%v", ups, err)
	}

	env.setNow(freshnessNow.Add(30 * 24 * time.Hour))
	ups, err = env.svc.AvailableUpdates(context.Background(), installed, core, "")
	if err != nil {
		t.Fatalf("AvailableUpdates: %v", err)
	}
	if len(ups) != 0 {
		t.Fatalf("expired cache must not feed updates, got %v", ups)
	}
	if env.countLogs(zapcore.ErrorLevel, "cached catalog index expired") == 0 {
		t.Fatal("expired cache usage must be logged")
	}
}

func TestDownloadReleaseRequiresDigest(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader([]byte("payload"))), Header: make(http.Header)}, nil
	})}
	svc := NewService(newMemStore(), client)
	_, err := svc.DownloadRelease(context.Background(), ReleaseEntry{Version: "1.0.0", DownloadURL: "https://catalog.example.com/p.urplug"})
	if !errors.Is(err, ErrDigestMissing) || !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMissing (wrapping ErrDigestMismatch), got %v", err)
	}
	_, err = svc.DownloadRelease(context.Background(), ReleaseEntry{Version: "1.0.0", DownloadURL: "https://catalog.example.com/p.urplug", Digest: "  "})
	if !errors.Is(err, ErrDigestMissing) {
		t.Fatalf("blank digest must be rejected, got %v", err)
	}
}

func TestCheckIndexFreshnessTable(t *testing.T) {
	now := freshnessNow
	tests := []struct {
		name       string
		idx        Index
		prev       int64
		wantLegacy bool
		wantErr    error
	}{
		{"legacy first", Index{}, 0, true, nil},
		{"legacy after strict", Index{}, 3, false, ErrIndexRollback},
		{"strict first", Index{Sequence: 1, ExpiresAt: inDays(1)}, 0, false, nil},
		{"strict equal", Index{Sequence: 3, ExpiresAt: inDays(1)}, 3, false, nil},
		{"strict older", Index{Sequence: 2, ExpiresAt: inDays(1)}, 3, false, ErrIndexRollback},
		{"expired", Index{Sequence: 4, ExpiresAt: func() *time.Time { x := now.Add(-time.Second); return &x }()}, 3, false, ErrIndexExpired},
		{"partial", Index{Sequence: 4}, 0, false, ErrInvalidIndex},
		{"legacy past grace", Index{}, 0, false, ErrLegacyIndexRejected},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			at := now
			if tc.name == "legacy past grace" {
				at = legacyIndexGraceEnd
			}
			legacy, err := checkIndexFreshness(&tc.idx, tc.prev, at)
			if tc.wantErr == nil && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("want %v, got %v", tc.wantErr, err)
			}
			if legacy != tc.wantLegacy {
				t.Fatalf("legacy=%v want %v", legacy, tc.wantLegacy)
			}
		})
	}
}

func TestIndexSequenceOf(t *testing.T) {
	for raw, want := range map[string]int64{
		``:                            0,
		`   `:                         0,
		`{"schema_version":1}`:        0,
		`{"sequence":42}`:             42,
		`{"sequence":7,"plugins":[]}`: 7,
	} {
		got, err := IndexSequenceOf([]byte(raw))
		if err != nil || got != want {
			t.Errorf("IndexSequenceOf(%q) = %d, %v; want %d, nil", raw, got, err, want)
		}
	}
	// Undecodable / malformed sequences are errors, never a silent 0 that would reset the ratchet.
	for _, raw := range []string{`not json`, `{"sequence":-3}`, `{"sequence":"9"}`, `{"sequence":1.5}`, `{"sequence":`} {
		got, err := IndexSequenceOf([]byte(raw))
		if err == nil || !errors.Is(err, ErrInvalidIndex) {
			t.Errorf("IndexSequenceOf(%q) = %d, %v; want ErrInvalidIndex", raw, got, err)
		}
	}
}

// ratchetStore is a memStore that also implements the persistent RatchetStore
// extension, keyed by URL (independent of source rows, like the PostgreSQL table).
type ratchetStore struct {
	*memStore
	rmu     sync.Mutex
	ratchet map[string]IndexRatchet
	getErr  error
}

func (r *ratchetStore) GetIndexRatchet(_ context.Context, indexURL string) (IndexRatchet, error) {
	r.rmu.Lock()
	defer r.rmu.Unlock()
	if r.getErr != nil {
		return IndexRatchet{}, r.getErr
	}
	return r.ratchet[indexURL], nil
}

func (r *ratchetStore) AdvanceIndexRatchet(_ context.Context, indexURL string, seq int64, digest string) error {
	r.rmu.Lock()
	defer r.rmu.Unlock()
	if r.ratchet == nil {
		r.ratchet = make(map[string]IndexRatchet)
	}
	cur := r.ratchet[indexURL]
	if seq > cur.MaxSequence || (seq == cur.MaxSequence && cur.ContentDigest == "") {
		r.ratchet[indexURL] = IndexRatchet{MaxSequence: seq, ContentDigest: digest}
	}
	return nil
}

// withPersistentRatchet swaps the env store for one that implements RatchetStore.
func (e *freshnessEnv) withPersistentRatchet() *ratchetStore {
	rs := &ratchetStore{memStore: e.st}
	e.svc.store = rs
	return rs
}

// recreateSource deletes the env source and adds the very same URL / key again.
func (e *freshnessEnv) recreateSource() {
	e.t.Helper()
	ctx := context.Background()
	old := e.src
	if err := e.svc.DeleteSource(ctx, old.ID); err != nil {
		e.t.Fatalf("DeleteSource: %v", err)
	}
	src, err := e.svc.AddSource(ctx, SourceRecord{Name: old.Name, IndexURL: old.IndexURL, Publisher: old.Publisher, PublicKeyB64: old.PublicKeyB64, Enabled: true})
	if err != nil {
		e.t.Fatalf("AddSource: %v", err)
	}
	e.src = src
}

// DeleteSource + AddSource of the same URL must not reset the ratchet, with a
// persistent RatchetStore and with the process-local fallback alike.
func TestSyncRatchetSurvivesDeleteAndReAddSource(t *testing.T) {
	for _, persistent := range []bool{true, false} {
		name := map[bool]string{true: "persistent store", false: "fallback store"}[persistent]
		t.Run(name, func(t *testing.T) {
			env := newFreshnessEnv(t)
			if persistent {
				env.withPersistentRatchet()
			}
			env.publish(baseIndex(9, inDays(30)))
			if _, err := env.sync(); err != nil {
				t.Fatalf("seq 9: %v", err)
			}

			env.recreateSource()
			if len(env.src.CachedIndex) != 0 {
				t.Fatal("re-added source must start without a cached index")
			}
			env.publish(baseIndex(3, inDays(30)))
			if _, err := env.sync(); !errors.Is(err, ErrIndexRollback) {
				t.Fatalf("rollback after delete+add must be rejected, got %v", err)
			}
			// An unsequenced legacy replay is rejected too (the source stays strict).
			env.publish(baseIndex(0, nil))
			if _, err := env.sync(); !errors.Is(err, ErrIndexRollback) {
				t.Fatalf("legacy replay after delete+add must be rejected, got %v", err)
			}
			env.publish(baseIndex(10, inDays(30)))
			if _, err := env.sync(); err != nil {
				t.Fatalf("newer sequence after delete+add: %v", err)
			}
		})
	}
}

// The ratchet must not depend on cached_index: wiping or corrupting the cache
// cannot lower it.
func TestSyncRatchetIndependentOfCachedIndex(t *testing.T) {
	for _, persistent := range []bool{true, false} {
		for _, corrupt := range []string{"", "not json at all", `{"sequence":-1}`} {
			env := newFreshnessEnv(t)
			if persistent {
				env.withPersistentRatchet()
			}
			env.publish(baseIndex(5, inDays(30)))
			if _, err := env.sync(); err != nil {
				t.Fatalf("seq 5: %v", err)
			}
			env.st.mu.Lock()
			src := env.st.sources[env.src.ID]
			src.CachedIndex = json.RawMessage(corrupt)
			env.st.sources[env.src.ID] = src
			env.st.mu.Unlock()

			env.publish(baseIndex(2, inDays(30)))
			if _, err := env.sync(); !errors.Is(err, ErrIndexRollback) {
				t.Fatalf("persistent=%v cache=%q: rollback must still be rejected, got %v", persistent, corrupt, err)
			}
		}
	}
}

// Same sequence + same signed content is idempotent; same sequence + different
// content (even validly signed) is rejected and leaves the cache untouched.
func TestSyncRejectsSameSequenceWithDifferentContent(t *testing.T) {
	for _, persistent := range []bool{true, false} {
		env := newFreshnessEnv(t)
		if persistent {
			env.withPersistentRatchet()
		}
		idx := baseIndex(4, inDays(30))
		env.publish(idx)
		if _, err := env.sync(); err != nil {
			t.Fatalf("first: %v", err)
		}
		if _, err := env.sync(); err != nil {
			t.Fatalf("identical re-sync must be idempotent: %v", err)
		}

		evil := baseIndex(4, inDays(30))
		evil.Plugins[0].Releases[0].Digest = "sha256:evil"
		env.publish(evil)
		_, err := env.sync()
		if !errors.Is(err, ErrIndexSequenceReused) || !errors.Is(err, ErrFetchFailed) {
			t.Fatalf("persistent=%v: expected ErrIndexSequenceReused, got %v", persistent, err)
		}
		stored, _ := env.st.GetSource(context.Background(), env.src.ID)
		var cached Index
		if jerr := json.Unmarshal(stored.CachedIndex, &cached); jerr != nil || cached.Plugins[0].Releases[0].Digest != "sha256:abcd" {
			t.Fatalf("cache must keep the first accepted index, got %s", stored.CachedIndex)
		}
		if stored.LastError == "" {
			t.Fatal("rejection must be recorded in LastError")
		}

		// A bumped sequence with the changed content is accepted.
		evil.Sequence = 5
		env.publish(evil)
		if _, err := env.sync(); err != nil {
			t.Fatalf("bumped sequence: %v", err)
		}
	}
}

// A ratchet row without a known digest (backfilled by migration 0212) adopts the
// digest on the first sync at that sequence instead of rejecting it.
func TestSyncAdoptsDigestForBackfilledRatchet(t *testing.T) {
	env := newFreshnessEnv(t)
	rs := env.withPersistentRatchet()
	rs.ratchet = map[string]IndexRatchet{env.src.IndexURL: {MaxSequence: 6}}

	env.publish(baseIndex(6, inDays(30)))
	if _, err := env.sync(); err != nil {
		t.Fatalf("equal sequence with unknown digest must be accepted: %v", err)
	}
	if got := rs.ratchet[env.src.IndexURL].ContentDigest; got == "" {
		t.Fatal("digest must be adopted")
	}
	other := baseIndex(6, inDays(30))
	other.Plugins[0].Releases[0].Digest = "sha256:other"
	env.publish(other)
	if _, err := env.sync(); !errors.Is(err, ErrIndexSequenceReused) {
		t.Fatalf("different content at the adopted sequence must be rejected, got %v", err)
	}
	env.publish(baseIndex(5, inDays(30)))
	if _, err := env.sync(); !errors.Is(err, ErrIndexRollback) {
		t.Fatalf("backfilled ratchet must still block rollbacks, got %v", err)
	}
}

// A ratchet lookup failure fails closed (no index is accepted).
func TestSyncFailsClosedWhenRatchetUnavailable(t *testing.T) {
	env := newFreshnessEnv(t)
	rs := env.withPersistentRatchet()
	rs.getErr = errors.New("db down")
	env.publish(baseIndex(1, inDays(30)))
	if _, err := env.sync(); err == nil || !errors.Is(err, ErrFetchFailed) {
		t.Fatalf("expected fail-closed error, got %v", err)
	}
	stored, _ := env.st.GetSource(context.Background(), env.src.ID)
	if len(stored.CachedIndex) != 0 {
		t.Fatal("index must not be cached when the ratchet cannot be checked")
	}
}

// After legacyIndexGraceEnd unsequenced indexes are always rejected (injectable clock).
func TestSyncLegacyIndexGraceDeadline(t *testing.T) {
	legacy := []byte(`{"schema_version":1,"generated_at":"2026-12-10T05:28:57Z","publisher":"urmail-official",` +
		`"plugins":[{"id":"demo","name":"Demo","kind":"plugin","publisher":"urmail-official","releases":[{"version":"1.0.0","digest":"sha256:abcd"}]}]}`)

	env := newFreshnessEnv(t)
	env.publishRaw(legacy)
	env.setNow(legacyIndexGraceEnd.Add(-time.Second)) // 2027-03-31 23:59:59 UTC
	if _, err := env.sync(); err != nil {
		t.Fatalf("legacy index on the last grace second must be accepted: %v", err)
	}

	env2 := newFreshnessEnv(t)
	env2.publishRaw(legacy)
	env2.setNow(legacyIndexGraceEnd)
	_, err := env2.sync()
	if !errors.Is(err, ErrLegacyIndexRejected) || !errors.Is(err, ErrFetchFailed) {
		t.Fatalf("legacy index after the deadline must be rejected, got %v", err)
	}
	if got := env2.cachedSequence(); got != 0 {
		t.Fatalf("rejected index must not be cached (seq=%d)", got)
	}
	stored, _ := env2.st.GetSource(context.Background(), env2.src.ID)
	if len(stored.CachedIndex) != 0 {
		t.Fatal("rejected legacy index must not be cached")
	}

	// Hardened indexes keep working after the deadline.
	env2.publish(Index{SchemaVersion: 1, Sequence: 1, GeneratedAt: legacyIndexGraceEnd.Add(-time.Hour),
		ExpiresAt: func() *time.Time { x := legacyIndexGraceEnd.Add(24 * time.Hour); return &x }(),
		Plugins:   baseIndex(1, nil).Plugins})
	if _, err := env2.sync(); err != nil {
		t.Fatalf("hardened index after the deadline: %v", err)
	}
}

func TestCachedLegacyIndexIgnoredAfterGraceDeadline(t *testing.T) {
	env := newFreshnessEnv(t)
	env.publish(baseIndex(0, nil))
	if _, err := env.sync(); err != nil {
		t.Fatalf("legacy sync: %v", err)
	}
	core := contracts.CurrentCoreContracts("1.3.2")
	installed := []InstalledSummary{{ID: "demo", Kind: KindPlugin, Version: "1.0.0"}}
	if ups, err := env.svc.AvailableUpdates(context.Background(), installed, core, ""); err != nil || len(ups) != 1 {
		t.Fatalf("legacy cache feeds updates inside the grace window: %v err=%v", ups, err)
	}
	env.setNow(legacyIndexGraceEnd)
	if ups, err := env.svc.AvailableUpdates(context.Background(), installed, core, ""); err != nil || len(ups) != 0 {
		t.Fatalf("legacy cache must be ignored after the grace window: %v err=%v", ups, err)
	}
}
