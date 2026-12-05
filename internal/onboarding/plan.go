// Package onboarding coordinates verified domain DNS and durable provisioning.
package onboarding

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/bushixiucai/urmail/internal/dnsprovider"
	"github.com/bushixiucai/urmail/internal/maildnsreport"
)

// Action is an immutable, explicit change. No plan deletes tenant records.
type Action struct {
	Kind   string                    `json:"kind"`
	Before *dnsprovider.RemoteRecord `json:"before,omitempty"`
	After  dnsprovider.Record        `json:"after"`
}

// Changes keeps conflicts reviewable; a conflicted plan cannot be confirmed.
type Changes struct {
	Actions   []Action `json:"actions"`
	Conflicts []string `json:"conflicts"`
}

// PlanOptions customizes optional record inclusion and conflict resolution.
type PlanOptions struct {
	IncludeOptional     map[string]bool   `json:"include_optional,omitempty"`
	ConflictResolutions map[string]string `json:"conflict_resolutions,omitempty"`
}

func shouldIncludeDesired(wanted dnsprovider.Record, opts PlanOptions) bool {
	if len(opts.IncludeOptional) == 0 {
		return true
	}
	var key string
	switch wanted.Type {
	case dnsprovider.RecordTypeTXT:
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(wanted.Value)), "v=dmarc1") {
			key = "dmarc"
		}
	case dnsprovider.RecordTypeCNAME:
		lowerName := strings.ToLower(strings.TrimSpace(wanted.Name))
		switch {
		case strings.HasPrefix(lowerName, "autoconfig."):
			key = "autoconfig"
		case strings.HasPrefix(lowerName, "autodiscover."):
			key = "autodiscover"
		}
	}
	if key != "" {
		if inc, ok := opts.IncludeOptional[key]; ok && !inc {
			return false
		}
	}
	return true
}

// Digest hashes canonical input; it never includes a credential or private key.
func Digest(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func unquoteTXT(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) < 2 || !strings.HasPrefix(s, `"`) || !strings.HasSuffix(s, `"`) {
		return s
	}
	var out strings.Builder
	inQuotes := false
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			out.WriteByte(ch)
			escaped = false
			continue
		}
		if ch == '\\' && inQuotes {
			escaped = true
			continue
		}
		if ch == '"' {
			inQuotes = !inQuotes
			continue
		}
		if inQuotes {
			out.WriteByte(ch)
		}
	}
	return out.String()
}

func canonical(record dnsprovider.Record) dnsprovider.Record {
	record.Name = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(record.Name), "."))
	record.Type = dnsprovider.RecordType(strings.ToUpper(string(record.Type)))
	if record.Type == dnsprovider.RecordTypeMX || record.Type == dnsprovider.RecordTypeCNAME || record.Type == "NS" {
		record.Value = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(record.Value), "."))
	} else if record.Type == dnsprovider.RecordTypeTXT {
		record.Value = unquoteTXT(record.Value)
	}
	return record
}

// SnapshotDigest is insensitive to provider pagination order while retaining
// upstream IDs, TTLs and every pre-existing website and third-party record.
func SnapshotDigest(records []dnsprovider.RemoteRecord) string {
	copyRecords := append([]dnsprovider.RemoteRecord(nil), records...)
	for i := range copyRecords {
		copyRecords[i].Record = canonical(copyRecords[i].Record)
	}
	sort.Slice(copyRecords, func(i, j int) bool { return Digest(copyRecords[i]) < Digest(copyRecords[j]) })
	return Digest(copyRecords)
}

// EqualValue compares record identity/data without forcing an existing TTL to
// change merely because the generated suggestion has a different TTL.
func EqualValue(a, b dnsprovider.Record) bool {
	a, b = canonical(a), canonical(b)
	a.TTL, b.TTL = 0, 0
	return a == b
}

func resolveConflictAction(conflictKey string, resolutions map[string]string) string {
	if len(resolutions) == 0 {
		return ""
	}
	candidates := []string{
		conflictKey,
		conflictKey + " requires manual resolution",
		conflictKey + " has duplicate incompatible records",
	}
	for _, key := range candidates {
		if v, ok := resolutions[key]; ok {
			return strings.ToLower(strings.TrimSpace(v))
		}
	}
	lowerKey := strings.ToLower(conflictKey)
	for k, v := range resolutions {
		kl := strings.ToLower(strings.TrimSpace(k))
		if kl == lowerKey || strings.HasPrefix(kl, lowerKey+" ") {
			return strings.ToLower(strings.TrimSpace(v))
		}
	}
	return ""
}

// BuildChanges preserves unrelated records and existing SPF qualifiers. A
// different MX/DKIM/DMARC/CNAME requires manual resolution, never replacement.
func BuildChanges(domain string, existing []dnsprovider.RemoteRecord, desired []dnsprovider.Record) (Changes, error) {
	return BuildChangesWithOptions(domain, existing, desired, PlanOptions{})
}

// BuildChangesWithOptions builds a DNS change plan while respecting optional
// record exclusions and explicit conflict resolutions ("overwrite", "merge", "skip").
func BuildChangesWithOptions(domain string, existing []dnsprovider.RemoteRecord, desired []dnsprovider.Record, opts PlanOptions) (Changes, error) {
	domain = strings.ToLower(strings.TrimSuffix(domain, "."))
	out := Changes{Actions: []Action{}, Conflicts: []string{}}
	if domain == "" || len(existing) > 5000 || len(desired) > 1000 {
		return out, errors.New("DNS_PLAN_INVALID")
	}
	for _, wanted := range desired {
		if wanted.Name == "@" {
			wanted.Name = domain
		}
		wanted = canonical(wanted)
		if wanted.Name != domain && !strings.HasSuffix(wanted.Name, "."+domain) {
			return out, errors.New("DNS_RECORD_OUTSIDE_OWNED_DOMAIN")
		}
		if strings.TrimSpace(wanted.Value) == "" {
			return out, errors.New("DNS_RECORD_VALUE_REQUIRED")
		}
		if strings.HasPrefix(wanted.Name, "_urmail-verify.") || strings.ContainsAny(wanted.Name+wanted.Value, "\r\n") {
			return out, errors.New("DNS_OWNERSHIP_CHALLENGE_NOT_MANAGED")
		}
		if !shouldIncludeDesired(wanted, opts) {
			continue
		}
		var candidates []dnsprovider.RemoteRecord
		var matchedRemotes []dnsprovider.RemoteRecord
		for _, raw := range existing {
			r := raw
			r.Record = canonical(r.Record)
			if r.Name != wanted.Name {
				continue
			}
			if (r.Proxied || r.Disabled) && (r.Type == wanted.Type || wanted.Type == "CNAME") {
				candidates = append(candidates, r)
				continue
			}
			if EqualValue(r.Record, wanted) ||
				(wanted.Type == "TXT" && strings.HasPrefix(strings.ToLower(wanted.Value), "v=dmarc1") && validDMARC(r.Value)) ||
				(wanted.Type == "TXT" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(wanted.Value)), "v=dkim1") && dkimEquivalent(r.Value, wanted.Value)) {
				matchedRemotes = append(matchedRemotes, r)
				continue
			}
			if r.Type == dnsprovider.RecordTypeCNAME || wanted.Type == dnsprovider.RecordTypeCNAME {
				candidates = append(candidates, r)
				continue
			}
			if r.Type != wanted.Type {
				continue
			}
			if wanted.Type == dnsprovider.RecordTypeTXT {
				prefix := strings.ToLower(strings.Fields(wanted.Value)[0])
				value := strings.ToLower(strings.TrimSpace(r.Value))
				if prefix == "v=spf1" && !strings.HasPrefix(value, "v=spf1") {
					continue
				}
				if strings.HasPrefix(prefix, "v=dmarc1") && !strings.HasPrefix(value, "v=dmarc1") {
					continue
				}
			}
			candidates = append(candidates, r)
		}
		conflictKey := string(wanted.Type) + " " + wanted.Name
		resolution := resolveConflictAction(conflictKey, opts.ConflictResolutions)
		if len(matchedRemotes) == 1 && len(candidates) == 0 {
			continue
		}
		if len(matchedRemotes) >= 1 {
			switch resolution {
			case "skip":
				continue
			case "overwrite", "delete", "clean":
				for _, extra := range matchedRemotes[1:] {
					dup := extra
					out.Actions = append(out.Actions, Action{Kind: "delete", Before: &dup})
				}
				for _, extra := range candidates {
					dup := extra
					out.Actions = append(out.Actions, Action{Kind: "delete", Before: &dup})
				}
				continue
			default:
				out.Conflicts = append(out.Conflicts, conflictKey+" has duplicate incompatible records")
				continue
			}
		}
		if len(candidates) == 0 {
			out.Actions = append(out.Actions, Action{Kind: "create", After: wanted})
			continue
		}
		relative := strings.TrimSuffix(wanted.Name, "."+domain)
		if len(candidates) == 1 && !candidates[0].Proxied && !candidates[0].Disabled &&
			maildnsreport.ManagedTransportRecord(relative, string(wanted.Type), wanted.Value) &&
			maildnsreport.ManagedTransportRecord(relative, string(candidates[0].Type), candidates[0].Value) {
			old := candidates[0]
			out.Actions = append(out.Actions, Action{Kind: "update", Before: &old, After: wanted})
			continue
		}
		if wanted.Type == dnsprovider.RecordTypeTXT && strings.HasPrefix(strings.ToLower(wanted.Value), "v=spf1") && len(candidates) == 1 && candidates[0].Type == dnsprovider.RecordTypeTXT {
			merged, conflict, _ := dnsprovider.MergeSPF(candidates[0].Value, "mx")
			if !conflict {
				wanted.Value = merged
				if !EqualValue(candidates[0].Record, wanted) {
					old := candidates[0]
					out.Actions = append(out.Actions, Action{Kind: "update", Before: &old, After: wanted})
				}
				continue
			}
		}
		switch resolution {
		case "skip":
			continue
		case "overwrite", "delete", "clean":
			old := candidates[0]
			out.Actions = append(out.Actions, Action{Kind: "update", Before: &old, After: wanted})
			for _, extra := range candidates[1:] {
				dup := extra
				out.Actions = append(out.Actions, Action{Kind: "delete", Before: &dup})
			}
		default:
			out.Conflicts = append(out.Conflicts, conflictKey+" requires manual resolution")
		}
	}
	return out, nil
}

func dkimEquivalent(observed, expected string) bool {
	parse := func(raw string) (map[string]string, bool) {
		s := strings.TrimSpace(raw)
		s = strings.Trim(s, `"`)
		tags := map[string]string{}
		for _, part := range strings.Split(s, ";") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			k, v, ok := strings.Cut(part, "=")
			if !ok {
				return nil, false
			}
			k = strings.ToLower(strings.TrimSpace(k))
			v = strings.TrimSpace(v)
			if _, exists := tags[k]; exists {
				return nil, false
			}
			tags[k] = v
		}
		if !strings.EqualFold(tags["v"], "dkim1") {
			return nil, false
		}
		return tags, true
	}
	obsTags, ok1 := parse(observed)
	expTags, ok2 := parse(expected)
	if !ok1 || !ok2 {
		return false
	}
	obsK := strings.ToLower(obsTags["k"])
	if obsK == "" {
		obsK = "rsa"
	}
	expK := strings.ToLower(expTags["k"])
	if expK == "" {
		expK = "rsa"
	}
	if obsK != expK {
		return false
	}
	obsP := strings.Join(strings.Fields(obsTags["p"]), "")
	expP := strings.Join(strings.Fields(expTags["p"]), "")
	if expP == "" || obsP != expP {
		return false
	}
	if h := strings.ToLower(obsTags["h"]); h != "" {
		hasSHA256 := false
		for _, alg := range strings.Split(h, ":") {
			if strings.TrimSpace(alg) == "sha256" {
				hasSHA256 = true
				break
			}
		}
		if !hasSHA256 {
			return false
		}
	}
	if s := strings.ToLower(obsTags["s"]); s != "" && s != "*" && s != "email" {
		return false
	}
	return true
}

func validDMARC(value string) bool {
	first, _, _ := strings.Cut(strings.TrimSpace(value), ";")
	if !strings.EqualFold(strings.TrimSpace(first), "v=DMARC1") {
		return false
	}
	tags := map[string]string{}
	for _, part := range strings.Split(value, ";") {
		key, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		if _, exists := tags[key]; exists {
			return false
		}
		tags[key] = strings.ToLower(strings.TrimSpace(v))
	}
	return tags["v"] == "dmarc1" && (tags["p"] == "quarantine" || tags["p"] == "reject")
}
