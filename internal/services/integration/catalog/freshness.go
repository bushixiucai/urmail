package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
)

// Index freshness / integrity sentinel errors. Each is additionally wrapped with
// ErrFetchFailed (or ErrDigestMismatch) so existing HTTP error mapping keeps returning
// the descriptive message instead of an opaque 500.
var (
	// ErrInvalidIndex reports a signed index whose structure violates the catalog contract.
	ErrInvalidIndex = errors.New("catalog: invalid index")
	// ErrIndexExpired reports a signed index whose expires_at is in the past.
	ErrIndexExpired = errors.New("catalog: index expired")
	// ErrIndexRollback reports a signed index older than one already accepted.
	ErrIndexRollback = errors.New("catalog: index rollback detected")
	// ErrDigestMissing reports a release entry without a digest.
	ErrDigestMissing = errors.New("catalog: release digest missing")
	// ErrIndexSequenceReused reports a signed index that carries an already accepted
	// sequence but different content (a different signed digest). A publisher must
	// bump the sequence whenever the index changes.
	ErrIndexSequenceReused = errors.New("catalog: index sequence reused with different content")
	// ErrLegacyIndexRejected reports an index without sequence/expires_at offered
	// after the legacy compatibility grace period ended.
	ErrLegacyIndexRejected = errors.New("catalog: unsequenced legacy index no longer accepted")
)

// legacyIndexGraceEnd is the first instant at which indexes without sequence /
// expires_at are no longer accepted. The compatibility window covers the whole of
// 2027-03-31 (UTC); from 2027-04-01 00:00:00 UTC on every index must be hardened.
var legacyIndexGraceEnd = time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC)

// IndexRatchet is the persisted anti-rollback state of one catalog index URL.
type IndexRatchet struct {
	// MaxSequence is the highest sequence ever accepted for the URL.
	MaxSequence int64
	// ContentDigest is the canonical digest of the signed raw index accepted at
	// MaxSequence ("" when unknown, e.g. rows backfilled from cached_index).
	ContentDigest string
}

// RatchetStore is the optional persistence extension of Store holding the
// ratchet independently of catalog_sources rows, so deleting a source and adding
// the same URL again cannot lower it. Stores that do not implement it fall back
// to a process-local ratchet (plus the cached index sequence).
type RatchetStore interface {
	// GetIndexRatchet returns the zero IndexRatchet when nothing was recorded.
	GetIndexRatchet(ctx context.Context, indexURL string) (IndexRatchet, error)
	// AdvanceIndexRatchet atomically raises the ratchet. It never lowers the
	// sequence, never replaces a known digest at the same sequence, and adopts the
	// digest when the stored one is unknown.
	AdvanceIndexRatchet(ctx context.Context, indexURL string, sequence int64, contentDigest string) error
}

// ratchetKey normalizes an index URL for ratchet lookup (case-insensitive scheme
// and host, no fragment).
func ratchetKey(indexURL string) string {
	trimmed := strings.TrimSpace(indexURL)
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return trimmed
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Fragment = ""
	return u.String()
}

// memRatchets is the process-local fallback ratchet.
type memRatchets struct {
	mu sync.Mutex
	m  map[string]IndexRatchet
}

func (r *memRatchets) get(key string) IndexRatchet {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.m[key]
}

func (r *memRatchets) advance(key string, seq int64, digest string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m == nil {
		r.m = make(map[string]IndexRatchet)
	}
	cur := r.m[key]
	if seq > cur.MaxSequence || (seq == cur.MaxSequence && cur.ContentDigest == "") {
		r.m[key] = IndexRatchet{MaxSequence: seq, ContentDigest: digest}
	}
}

// IndexSequenceOf returns the sequence recorded in a raw index. Empty input and
// indexes without a sequence field are legitimate "no sequence" (0, nil). Input that
// cannot be decoded, or that carries a negative / non-integer sequence, is an error:
// callers must keep their existing ratchet instead of treating it as 0.
func IndexSequenceOf(rawIndex []byte) (int64, error) {
	if len(bytes.TrimSpace(rawIndex)) == 0 {
		return 0, nil
	}
	var probe struct {
		Sequence int64 `json:"sequence"`
	}
	if err := json.Unmarshal(rawIndex, &probe); err != nil {
		return 0, fmt.Errorf("%w: decode sequence: %w", ErrInvalidIndex, err)
	}
	if probe.Sequence < 0 {
		return 0, fmt.Errorf("%w: negative sequence %d", ErrInvalidIndex, probe.Sequence)
	}
	return probe.Sequence, nil
}

// checkIndexFreshness validates the rollback / expiry metadata of a signature-verified index.
//
// prevSequence is the highest sequence previously accepted for the same index URL (from the
// persisted ratchet; 0 when none or legacy). The rules are:
//
//   - Hardened index: sequence >= 1 AND expires_at present (both are required together).
//     sequence must be >= prevSequence (equal is an idempotent re-sync) and expires_at must
//     be in the future. There is no bypass for expiry.
//   - Legacy index (neither field present): accepted ONLY while prevSequence == 0, i.e. before
//     any hardened index has been seen for this source, AND only before legacyIndexGraceEnd
//     (2027-04-01 00:00 UTC; the clock is injectable via now). It is recorded implicitly as
//     sequence=0 (the raw index is cached) and a warning is logged. Once a hardened index has
//     been accepted, legacy indexes are rejected as rollbacks, so the source "ratchets" into
//     strict mode automatically; after the grace deadline they are rejected unconditionally.
//   - Partial metadata (only one of sequence / expires_at) is invalid.
//
// legacy reports whether the compatibility branch was used.
func checkIndexFreshness(idx *Index, prevSequence int64, now time.Time) (legacy bool, err error) {
	if idx == nil {
		return false, fmt.Errorf("%w: %w: nil index", ErrInvalidIndex, ErrFetchFailed)
	}
	hasSeq := idx.Sequence != 0
	hasExp := idx.ExpiresAt != nil

	if idx.Sequence < 0 {
		return false, fmt.Errorf("%w: %w: negative sequence %d", ErrInvalidIndex, ErrFetchFailed, idx.Sequence)
	}

	if !hasSeq && !hasExp {
		if prevSequence > 0 {
			return false, fmt.Errorf("%w: %w: unsequenced index offered after sequence %d was accepted",
				ErrIndexRollback, ErrFetchFailed, prevSequence)
		}
		if !now.Before(legacyIndexGraceEnd) {
			return false, fmt.Errorf("%w: %w: unsequenced indexes are only accepted before %s",
				ErrLegacyIndexRejected, ErrFetchFailed, legacyIndexGraceEnd.Format(time.RFC3339))
		}
		return true, nil
	}
	if hasSeq != hasExp {
		return false, fmt.Errorf("%w: %w: sequence and expires_at must be present together", ErrInvalidIndex, ErrFetchFailed)
	}

	if idx.Sequence < prevSequence {
		return false, fmt.Errorf("%w: %w: index sequence %d is older than accepted sequence %d",
			ErrIndexRollback, ErrFetchFailed, idx.Sequence, prevSequence)
	}
	if !idx.GeneratedAt.IsZero() && !idx.ExpiresAt.After(idx.GeneratedAt) {
		return false, fmt.Errorf("%w: %w: expires_at is not after generated_at", ErrInvalidIndex, ErrFetchFailed)
	}
	if !now.Before(*idx.ExpiresAt) {
		return false, fmt.Errorf("%w: %w: expired at %s", ErrIndexExpired, ErrFetchFailed, idx.ExpiresAt.UTC().Format(time.RFC3339))
	}
	return false, nil
}

// validateIndexDigests rejects an index containing any release without a digest.
func validateIndexDigests(idx *Index) error {
	for _, section := range [][]CatalogItem{idx.Plugins, idx.Themes} {
		for _, item := range section {
			for _, rel := range item.Releases {
				if strings.TrimSpace(rel.Digest) == "" {
					return fmt.Errorf("%w: %w: %s@%s", ErrDigestMissing, ErrFetchFailed, item.ID, rel.Version)
				}
			}
		}
	}
	return nil
}

// loadRatchet returns the effective anti-rollback state for src: the persisted
// ratchet (or the process-local fallback) raised to the cached index sequence when
// that is higher. A ratchet lookup failure is returned (fail closed); an undecodable
// cached index is ignored and can never lower the ratchet.
func (s *Service) loadRatchet(ctx context.Context, src SourceRecord) (IndexRatchet, error) {
	key := ratchetKey(src.IndexURL)
	var rat IndexRatchet
	if rs, ok := s.store.(RatchetStore); ok {
		got, err := rs.GetIndexRatchet(ctx, key)
		if err != nil {
			return IndexRatchet{}, fmt.Errorf("%w: load index ratchet: %w", ErrFetchFailed, err)
		}
		rat = got
	} else {
		rat = s.mem.get(key)
	}
	cachedSeq, err := IndexSequenceOf(src.CachedIndex)
	if err != nil {
		s.log().Warn("cached catalog index sequence is unreadable; keeping the persisted ratchet",
			zap.Int64("source_id", src.ID), zap.Error(err))
	} else if cachedSeq > rat.MaxSequence {
		rat = IndexRatchet{MaxSequence: cachedSeq}
	}
	return rat, nil
}

// validateSyncedIndex applies all post-signature checks to a freshly fetched index.
// rawIndex is the exact signature-verified payload; its canonical digest identifies
// the content accepted at a sequence.
func (s *Service) validateSyncedIndex(ctx context.Context, src SourceRecord, idx *Index, rawIndex []byte) error {
	rat, err := s.loadRatchet(ctx, src)
	if err != nil {
		s.log().Error("catalog index rejected: ratchet unavailable",
			zap.Int64("source_id", src.ID), zap.String("source_name", src.Name), zap.Error(err))
		return err
	}
	prev := rat.MaxSequence
	legacy, err := checkIndexFreshness(idx, prev, s.now())
	if err == nil && idx.Sequence > 0 && idx.Sequence == prev && rat.ContentDigest != "" &&
		rat.ContentDigest != canonicalIndexDigest(rawIndex) {
		err = fmt.Errorf("%w: %w: sequence %d was already accepted with different content",
			ErrIndexSequenceReused, ErrFetchFailed, idx.Sequence)
	}
	if err != nil {
		s.log().Error("catalog index rejected",
			zap.Int64("source_id", src.ID),
			zap.String("source_name", src.Name),
			zap.Int64("sequence", idx.Sequence),
			zap.Int64("accepted_sequence", prev),
			zap.Error(err),
		)
		return err
	}
	if legacy {
		s.log().Warn("catalog index has no sequence/expires_at; accepted once in legacy compatibility mode (recorded as sequence=0). "+
			"Publish a hardened index to enable rollback and expiry protection",
			zap.Int64("source_id", src.ID),
			zap.String("source_name", src.Name),
			zap.Time("legacy_accepted_until", legacyIndexGraceEnd),
		)
	}
	if err := validateIndexDigests(idx); err != nil {
		s.log().Error("catalog index rejected: release without digest",
			zap.Int64("source_id", src.ID),
			zap.String("source_name", src.Name),
			zap.Error(err),
		)
		return err
	}
	return nil
}

// recordAcceptedIndex raises the persisted ratchet after an index was accepted.
// Legacy (sequence 0) indexes leave the ratchet untouched.
func (s *Service) recordAcceptedIndex(ctx context.Context, src SourceRecord, idx *Index, rawIndex []byte) error {
	if idx.Sequence <= 0 {
		return nil
	}
	key := ratchetKey(src.IndexURL)
	digest := canonicalIndexDigest(rawIndex)
	if rs, ok := s.store.(RatchetStore); ok {
		if err := rs.AdvanceIndexRatchet(ctx, key, idx.Sequence, digest); err != nil {
			return fmt.Errorf("catalog: advance index ratchet: %w", err)
		}
		return nil
	}
	s.mem.advance(key, idx.Sequence, digest)
	return nil
}

// cachedIndexUsable reports whether a cached index may still feed update discovery.
// An expired hardened index is ignored (and logged); legacy indexes never expire but are
// ignored once the legacy grace period has ended.
func (s *Service) cachedIndexUsable(src SourceRecord, idx *Index) bool {
	if idx.ExpiresAt == nil {
		if idx.Sequence == 0 && !s.now().Before(legacyIndexGraceEnd) {
			s.log().Error("cached catalog index is an unsequenced legacy index past the grace deadline; ignoring it for update discovery",
				zap.Int64("source_id", src.ID),
				zap.String("source_name", src.Name),
				zap.Time("grace_ended", legacyIndexGraceEnd),
			)
			return false
		}
		return true
	}
	if s.now().Before(*idx.ExpiresAt) {
		return true
	}
	s.log().Error("cached catalog index expired; ignoring it for update discovery",
		zap.Int64("source_id", src.ID),
		zap.String("source_name", src.Name),
		zap.Time("expires_at", *idx.ExpiresAt),
	)
	return false
}

func (s *Service) now() time.Time {
	if s != nil && s.clock != nil {
		return s.clock().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) log() *zap.Logger {
	if s != nil && s.logger != nil {
		return s.logger
	}
	return zap.L()
}

// SetLogger overrides the logger used for index rejection / compatibility warnings
// (defaults to the global zap logger).
func (s *Service) SetLogger(l *zap.Logger) {
	if s != nil {
		s.logger = l
	}
}
