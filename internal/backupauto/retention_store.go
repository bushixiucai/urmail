package backupauto

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"regexp"
	"sort"
	"strings"
	"time"
)

const retentionMaxObjects = 4096
const retentionMaxGenerations = 256
const retentionManifestBytes = 64 << 10
const retentionReadBytes int64 = 1 << 40
const retentionTimeout = time.Hour
const defaultRetentionSamplePercent = 5
const maxRetentionSampledPacks = 5

var retentionManifestName = regexp.MustCompile(`^urmail-(\d{8}T\d{6}Z)\.manifest\.json$`)
var retentionHash = regexp.MustCompile(`^[a-f0-9]{64}$`)
var errLegacyManifestSkipped = errors.New("legacy v1 manifest skipped")

type retentionGeneration struct {
	candidate    RetentionCandidate
	manifestName string
	rawHash      string
	objects      []string
	packs        []PackRef
}
type retentionBudget struct{ remaining int64 }
type retentionWriter struct {
	target    io.Writer
	remaining int64
	budget    *retentionBudget
	count     int64
	prefix    []byte
}

func (w *retentionWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.remaining || int64(len(p)) > w.budget.remaining {
		return 0, fmt.Errorf("retention download exceeds declared size or verification budget")
	}
	n, e := w.target.Write(p)
	w.remaining -= int64(n)
	w.budget.remaining -= int64(n)
	w.count += int64(n)
	if len(w.prefix) < len("age-encryption.org/v1\n") {
		need := len("age-encryption.org/v1\n") - len(w.prefix)
		if need > n {
			need = n
		}
		w.prefix = append(w.prefix, p[:need]...)
	}
	return n, e
}
func retentionRead(ctx context.Context, store OffsiteStore, object RemoteObject, budget *retentionBudget) ([]byte, error) {
	if object.Size <= 0 || object.Size > retentionManifestBytes || object.Size > budget.remaining {
		return nil, fmt.Errorf("retention manifest size/budget invalid")
	}
	var buf bytes.Buffer
	writer := &retentionWriter{target: &buf, remaining: object.Size, budget: budget}
	if e := store.Download(ctx, object.Name, writer); e != nil {
		return nil, e
	}
	if writer.count != object.Size {
		return nil, fmt.Errorf("retention manifest listing size changed")
	}
	return buf.Bytes(), nil
}

func retentionManifestWithMode(raw []byte, stamp string, now time.Time, allowOnlineSnapshot bool) (*Manifest, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var m Manifest
	if e := decoder.Decode(&m); e != nil {
		return nil, e
	}
	if decoder.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("retention manifest trailing data")
	}
	if m.Version == ManifestVersion1 {
		return nil, errLegacyManifestSkipped
	}
	if (m.Version != ManifestVersion2 && m.Version != ManifestVersion3 && m.Version != ManifestVersion4) || m.Scope != ScopeComplete || (!m.Consistent && !allowOnlineSnapshot) || m.CreatedAt.IsZero() || m.CreatedAt.After(now) || StampFor(m.CreatedAt) != stamp || m.Encryption == nil || m.Encryption.Algorithm != EncryptionAlgorithmAge || (len(m.Artifacts) != 3 && len(m.Artifacts) != 4) {
		return nil, fmt.Errorf("retention requires a complete nonfuture stamp-bound encrypted manifest")
	}
	if m.Version == ManifestVersion3 || m.Version == ManifestVersion4 {
		if m.LayoutVersion != LayoutVersion1 || len(m.Slots) == 0 {
			return nil, fmt.Errorf("retention requires valid v%d layout and slots", m.Version)
		}
	}
	if _, e := ParseRecipient(m.Encryption.Recipient); e != nil {
		return nil, e
	}
	seen := map[string]bool{}
	dbArtifacts := 0
	for _, a := range m.Artifacts {
		kind, ok := expectedArtifactKind(stamp, a.Name)
		if !ok || a.Kind != kind || a.Size <= 0 || a.Mode != 0o600 || !retentionHash.MatchString(a.SHA256) || a.EncryptedName != EncryptedName(a.Name) || a.Algorithm != EncryptionAlgorithmAge || a.EncryptedSize <= 0 || !retentionHash.MatchString(a.EncryptedSHA256) {
			return nil, fmt.Errorf("retention artifact identity, kind or integrity metadata invalid")
		}
		if seen[a.Name] {
			return nil, fmt.Errorf("retention manifest contains duplicate artifacts")
		}
		seen[a.Name] = true
		if a.Kind == KindPgDump || a.Kind == KindSqliteSnapshot {
			dbArtifacts++
		}
	}
	queuePresent := seen["urmail-postfix-queue-"+stamp+".tar.gz"]
	mailPresent := seen["urmail-mail-"+stamp+".tar.gz"]
	mailIndexPresent := seen[MailIndexName(stamp)]
	if m.Version == ManifestVersion4 {
		if dbArtifacts != 1 || !seen["urmail-config-"+stamp+".tar.gz"] || !mailIndexPresent || mailPresent || (queuePresent && len(m.Artifacts) != 4) || (!queuePresent && len(m.Artifacts) != 3) {
			return nil, fmt.Errorf("retention required v4 artifacts missing")
		}
		seenPacks := map[string]bool{}
		for _, p := range m.Packs {
			if p.ID == "" || p.Name != CASPackName(p.ID) || p.PlainSHA256 != p.ID || p.PlainSize <= 0 || p.EncryptedSize <= 0 || !retentionHash.MatchString(p.ID) || !retentionHash.MatchString(p.EncryptedSHA256) || p.EntryCount <= 0 {
				return nil, fmt.Errorf("retention v4 pack metadata invalid")
			}
			if seenPacks[p.Name] {
				return nil, fmt.Errorf("retention v4 manifest contains duplicate pack %s", p.Name)
			}
			seenPacks[p.Name] = true
		}
	} else if dbArtifacts != 1 || !seen["urmail-config-"+stamp+".tar.gz"] || !mailPresent || mailIndexPresent || (queuePresent && len(m.Artifacts) != 4) || (!queuePresent && len(m.Artifacts) != 3) {
		return nil, fmt.Errorf("retention required artifacts missing")
	}
	if m.Version == ManifestVersion3 || m.Version == ManifestVersion4 {
		_, queueSlot := m.Slots[SlotMailPostfixQueue]
		if queueSlot != queuePresent {
			return nil, fmt.Errorf("retention queue slot does not match generation artifacts")
		}
	}
	return &m, nil
}

func (w *Worker) inspectRetentionGeneration(ctx context.Context, object RemoteObject, stamp string, inventory map[string]RemoteObject, budget *retentionBudget) (retentionGeneration, error) {
	out := retentionGeneration{manifestName: object.Name}
	raw, e := retentionRead(ctx, w.Store, object, budget)
	if e != nil {
		return out, e
	}
	m, e := retentionManifestWithMode(raw, stamp, w.now(), w.AllowOnlineSnapshot)
	if e != nil {
		return out, e
	}
	out.candidate = RetentionCandidate{ID: strings.TrimSuffix(object.Name, ".manifest.json"), CreatedAt: m.CreatedAt, Verified: true}
	out.rawHash = sha256Hex(raw)
	for _, a := range m.Artifacts {
		remote, ok := inventory[a.EncryptedName]
		if !ok || remote.Size != a.EncryptedSize {
			return out, fmt.Errorf("retention ciphertext missing or size mismatch for %s", a.EncryptedName)
		}
		out.objects = append(out.objects, a.EncryptedName)
	}
	for _, p := range m.Packs {
		remote, ok := inventory[p.Name]
		if !ok || remote.Size != p.EncryptedSize {
			return out, fmt.Errorf("retention pack missing or size mismatch for %s", p.Name)
		}
	}
	out.packs = append(out.packs, m.Packs...)
	sort.Strings(out.objects)
	// Remove the manifest last so a partial delete remains visibly incomplete.
	out.objects = append(out.objects, object.Name)
	return out, nil
}

func verifyRemoteCiphertext(ctx context.Context, store OffsiteStore, name string, expectedSize int64, expectedSHA256 string, budget *retentionBudget) error {
	if expectedSize <= 0 || expectedSize > budget.remaining {
		return fmt.Errorf("retention verification size/budget invalid for %s", name)
	}
	h := sha256.New()
	writer := &retentionWriter{target: h, remaining: expectedSize, budget: budget}
	if err := store.Download(ctx, name, writer); err != nil {
		return err
	}
	if writer.count != expectedSize || hex.EncodeToString(h.Sum(nil)) != expectedSHA256 || string(writer.prefix) != "age-encryption.org/v1\n" {
		return fmt.Errorf("retention ciphertext integrity/age envelope mismatch for %s", name)
	}
	return nil
}

func sampleHistoricalPacks(packs []PackRef, percent int) []PackRef {
	if len(packs) == 0 || percent <= 0 {
		return nil
	}
	sampleCount := (len(packs)*percent + 99) / 100
	if sampleCount < 1 {
		sampleCount = 1
	}
	if sampleCount > maxRetentionSampledPacks {
		sampleCount = maxRetentionSampledPacks
	}
	if sampleCount >= len(packs) {
		return packs
	}
	pool := append([]PackRef(nil), packs...)
	selected := make([]PackRef, 0, sampleCount)
	for i := 0; i < sampleCount; i++ {
		nBig, err := rand.Int(rand.Reader, big.NewInt(int64(len(pool))))
		idx := 0
		if err == nil {
			idx = int(nBig.Int64())
		}
		selected = append(selected, pool[idx])
		pool[idx] = pool[len(pool)-1]
		pool = pool[:len(pool)-1]
	}
	return selected
}

// applyRetention verifies metadata of historical generations, randomly samples
// historical CAS packs for full ciphertext integrity checks, applies the pure
// retention planner, and runs Mark-and-Sweep GC for unreferenced v4 packs.
// Unknown objects and invalid/skipped historical generations are never deleted.
func (w *Worker) applyRetention(ctx context.Context) (int, RetentionPlan, error) {
	timeout := w.RetentionVerifyTimeout
	if timeout <= 0 {
		timeout = retentionTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if w.manifestName == "" || w.manifestRaw == "" {
		return 0, RetentionPlan{}, fmt.Errorf("retention lacks a freshly verified current-run anchor")
	}
	objects, e := w.Store.List(ctx)
	if e != nil {
		return 0, RetentionPlan{}, fmt.Errorf("list offsite: %w", e)
	}
	if len(objects) > retentionMaxObjects {
		return 0, RetentionPlan{}, fmt.Errorf("retention object count exceeds verification budget")
	}
	inventory := map[string]RemoteObject{}
	manifests := []RemoteObject{}
	for _, object := range objects {
		if _, exists := inventory[object.Name]; exists {
			return 0, RetentionPlan{}, fmt.Errorf("retention inventory has duplicate identities")
		}
		inventory[object.Name] = object
		if retentionManifestName.MatchString(object.Name) {
			manifests = append(manifests, object)
		}
	}
	if len(manifests) > retentionMaxGenerations {
		return 0, RetentionPlan{}, fmt.Errorf("retention generation count exceeds verification budget")
	}
	sort.Slice(manifests, func(i, j int) bool { return manifests[i].Name < manifests[j].Name })
	limit := w.RetentionMaxVerifyBytes
	if limit <= 0 {
		limit = retentionReadBytes
	}
	budget := &retentionBudget{remaining: limit}
	generations := map[string]retentionGeneration{}
	candidates := []RetentionCandidate{}
	anchored := false
	skippedInvalid := 0
	for _, object := range manifests {
		match := retentionManifestName.FindStringSubmatch(object.Name)
		stamp := match[1]
		if _, err := time.Parse("20060102T150405Z", stamp); err != nil {
			if object.Name != w.manifestName {
				skippedInvalid++
				slog.Warn("retention skipped historical manifest with invalid timestamp", "manifest", object.Name, "skipped_count", skippedInvalid)
				continue
			}
			return 0, RetentionPlan{}, fmt.Errorf("retention generation timestamp invalid")
		}
		generation, err := w.inspectRetentionGeneration(ctx, object, stamp, inventory, budget)
		if err != nil {
			if object.Name != w.manifestName {
				skippedInvalid++
				slog.Warn("retention skipped invalid historical manifest", "manifest", object.Name, "skipped_count", skippedInvalid, "error", err)
				continue
			}
			return 0, RetentionPlan{}, fmt.Errorf("retention refused %s: %w", object.Name, err)
		}
		if object.Name == w.manifestName {
			if generation.rawHash != sha256Hex([]byte(w.manifestRaw)) {
				return 0, RetentionPlan{}, fmt.Errorf("current-run manifest changed offsite")
			}
			anchored = true
		}
		candidates = append(candidates, generation.candidate)
		generations[generation.candidate.ID] = generation
	}
	if !anchored {
		return 0, RetentionPlan{}, fmt.Errorf("fresh current-run complete generation not found")
	}

	// Random sampling (2%~5%, default 5%, at least 1, max 5) of historical CAS
	// packs to detect offsite bit-rot without downloading every generation.
	historicalPacksMap := map[string]PackRef{}
	for _, gen := range generations {
		for _, p := range gen.packs {
			if !w.newlyVerifiedPacks[p.Name] {
				historicalPacksMap[p.Name] = p
			}
		}
	}
	if len(historicalPacksMap) > 0 {
		historicalPacks := make([]PackRef, 0, len(historicalPacksMap))
		for _, p := range historicalPacksMap {
			historicalPacks = append(historicalPacks, p)
		}
		sort.Slice(historicalPacks, func(i, j int) bool { return historicalPacks[i].Name < historicalPacks[j].Name })
		samplePct := w.RetentionSamplePercent
		if samplePct <= 0 {
			samplePct = defaultRetentionSamplePercent
		}
		for _, pack := range sampleHistoricalPacks(historicalPacks, samplePct) {
			if err := verifyRemoteCiphertext(ctx, w.Store, pack.Name, pack.EncryptedSize, pack.EncryptedSHA256, budget); err != nil {
				return 0, RetentionPlan{}, fmt.Errorf("sampled pack verification failed: %w", err)
			}
		}
	}

	plan := PlanRetention(candidates, w.Retention, w.now())
	if len(plan.Refusals) > 0 || len(plan.Delete) == 0 {
		return 0, plan, nil
	}
	// Re-read each deletion manifest to fence changes observed after the inventory snapshot.
	for _, id := range plan.Delete {
		generation := generations[id]
		raw, err := retentionRead(ctx, w.Store, inventory[generation.manifestName], budget)
		if err != nil || sha256Hex(raw) != generation.rawHash {
			return 0, plan, fmt.Errorf("retention deletion manifest changed or unavailable")
		}
	}
	anchor := generations[strings.TrimSuffix(w.manifestName, ".manifest.json")]
	fresh, err := w.inspectRetentionGeneration(ctx, inventory[anchor.manifestName], retentionManifestName.FindStringSubmatch(anchor.manifestName)[1], inventory, budget)
	if err != nil || fresh.rawHash != anchor.rawHash {
		return 0, plan, fmt.Errorf("fresh recovery anchor changed before retention deletion")
	}
	// A newly verified local run is never deleted by its own retention pass.
	filtered := plan.Delete[:0]
	for _, id := range plan.Delete {
		if id == anchor.candidate.ID {
			plan.Keep = append(plan.Keep, id)
		} else {
			filtered = append(filtered, id)
		}
	}
	plan.Delete = filtered

	// Mark phase: collect all CAS packs referenced by any kept generation.
	keptPacks := map[string]bool{}
	for _, id := range plan.Keep {
		for _, p := range generations[id].packs {
			keptPacks[p.Name] = true
		}
	}

	deleted := 0
	candidateDeadPacks := map[string]bool{}
	for _, id := range plan.Delete {
		gen := generations[id]
		for _, name := range gen.objects {
			if e = ctx.Err(); e != nil {
				return deleted, plan, e
			}
			if e = w.Store.Delete(ctx, name); e != nil {
				return deleted, plan, fmt.Errorf("delete %s: %w", name, e)
			}
			deleted++
		}
		for _, p := range gen.packs {
			if !keptPacks[p.Name] {
				candidateDeadPacks[p.Name] = true
			}
		}
	}

	// Sweep phase: delete CAS packs referenced exclusively by deleted generations.
	deadPackNames := make([]string, 0, len(candidateDeadPacks))
	for name := range candidateDeadPacks {
		deadPackNames = append(deadPackNames, name)
	}
	sort.Strings(deadPackNames)
	for _, name := range deadPackNames {
		if e = ctx.Err(); e != nil {
			return deleted, plan, e
		}
		if e = w.Store.Delete(ctx, name); e != nil {
			return deleted, plan, fmt.Errorf("delete unreferenced pack %s: %w", name, e)
		}
		deleted++
	}
	return deleted, plan, nil
}

func completeLocalArtifacts(stamp string, artifacts []LocalArtifact) error {
	return VerifyCompleteArtifactSet(stamp, artifacts)
}

func completeCASLocalArtifacts(stamp string, artifacts []LocalArtifact) error {
	if len(artifacts) != 3 {
		return fmt.Errorf("complete CAS backup generation %s must carry 3 local artifacts (db, config, queue), got %d", stamp, len(artifacts))
	}
	seen := map[string]bool{}
	dbArtifacts := 0
	for _, artifact := range artifacts {
		kind, ok := expectedArtifactKind(stamp, artifact.Name)
		if !ok || kind == KindMailTar || kind == KindMailIndex {
			return fmt.Errorf("complete CAS backup artifact %q is not expected before CAS phase", artifact.Name)
		}
		if seen[artifact.Name] {
			return fmt.Errorf("complete CAS backup artifact %q is duplicated", artifact.Name)
		}
		if artifact.Kind != kind || artifact.Size <= 0 || !retentionHash.MatchString(artifact.SHA256) {
			return fmt.Errorf("complete CAS backup artifact %q failed integrity check", artifact.Name)
		}
		seen[artifact.Name] = true
		if artifact.Kind == KindPgDump || artifact.Kind == KindSqliteSnapshot {
			dbArtifacts++
		}
	}
	if dbArtifacts != 1 || !seen["urmail-config-"+stamp+".tar.gz"] || !seen["urmail-postfix-queue-"+stamp+".tar.gz"] {
		return fmt.Errorf("complete CAS backup generation %s is missing db, config, or queue artifact", stamp)
	}
	return nil
}

// VerifyCompleteArtifactSet is the single completeness predicate for a
// generation: exactly one database artifact (pg_dump or sqlite-snapshot), the
// configuration, mail (or mail_index for v4 CAS) and Postfix queue archives,
// each with its expected kind, a positive size and a well-formed sha256.
func VerifyCompleteArtifactSet(stamp string, artifacts []LocalArtifact) error {
	if len(artifacts) != 4 {
		return fmt.Errorf("complete backup generation %s must carry exactly four artifacts, got %d", stamp, len(artifacts))
	}
	seen := map[string]bool{}
	dbArtifacts := 0
	for _, artifact := range artifacts {
		kind, ok := expectedArtifactKind(stamp, artifact.Name)
		if !ok {
			return fmt.Errorf("complete backup artifact %q is not part of generation %s", artifact.Name, stamp)
		}
		if seen[artifact.Name] {
			return fmt.Errorf("complete backup artifact %q is duplicated", artifact.Name)
		}
		if artifact.Kind != kind {
			return fmt.Errorf("complete backup artifact %q has kind %q, want %q", artifact.Name, artifact.Kind, kind)
		}
		if artifact.Size <= 0 {
			return fmt.Errorf("complete backup artifact %q has non-positive size %d", artifact.Name, artifact.Size)
		}
		if !retentionHash.MatchString(artifact.SHA256) {
			return fmt.Errorf("complete backup artifact %q has an invalid sha256", artifact.Name)
		}
		seen[artifact.Name] = true
		if artifact.Kind == KindPgDump || artifact.Kind == KindSqliteSnapshot {
			dbArtifacts++
		}
	}
	if dbArtifacts != 1 {
		return fmt.Errorf("complete backup generation %s must carry exactly one database artifact (pg_dump or sqlite-snapshot), got %d", stamp, dbArtifacts)
	}
	if !seen["urmail-config-"+stamp+".tar.gz"] {
		return fmt.Errorf("complete backup generation %s is missing its config_tar artifact", stamp)
	}
	if !seen["urmail-mail-"+stamp+".tar.gz"] && !seen[MailIndexName(stamp)] {
		return fmt.Errorf("complete backup generation %s is missing its mail_tar artifact", stamp)
	}
	if !seen["urmail-postfix-queue-"+stamp+".tar.gz"] {
		return fmt.Errorf("complete backup generation %s is missing its Postfix queue artifact", stamp)
	}
	return nil
}

// expectedArtifactKind maps the one database slot (either engine), the config
// tar, the mail tar or mail index, and the postfix queue tar to their kinds.
func expectedArtifactKind(stamp, name string) (string, bool) {
	switch name {
	case "urmail-" + stamp + ".dump":
		return KindPgDump, true
	case "urmail-" + stamp + ".sqlite":
		return KindSqliteSnapshot, true
	case "urmail-config-" + stamp + ".tar.gz":
		return KindConfigTar, true
	case "urmail-mail-" + stamp + ".tar.gz":
		return KindMailTar, true
	case MailIndexName(stamp):
		return KindMailIndex, true
	case "urmail-postfix-queue-" + stamp + ".tar.gz":
		return KindPostfixQueueTar, true
	}
	return "", false
}
