package collab

import (
	"fmt"
	"sort"
	"strings"
)

// DuplicateReason identifies why a cluster of contacts matched.
type DuplicateReason string

const (
	// DuplicateByEmail clusters contacts sharing a normalized email address.
	DuplicateByEmail DuplicateReason = "email"
	// DuplicateByPhone clusters contacts sharing normalized phone digits.
	DuplicateByPhone DuplicateReason = "phone"
	// DuplicateByName clusters contacts sharing a normalized display name.
	DuplicateByName DuplicateReason = "name"
)

// DuplicateCandidate pairs a persisted contact ID with its normalized contact data.
type DuplicateCandidate struct {
	ID      int64
	Contact Contact
}

// DuplicateCluster groups two or more candidate IDs sharing a normalized key.
type DuplicateCluster struct {
	Reason DuplicateReason
	Key    string
	IDs    []int64
}

// DetectDuplicates clusters active contacts by normalized lowercase email,
// normalized phone digits (>= 5 digits), or normalized lowercase trimmed display_name.
// Output is deterministically ordered by reason priority (email > phone > name), key, and IDs.
func DetectDuplicates(candidates []DuplicateCandidate) []DuplicateCluster {
	sorted := make([]DuplicateCandidate, len(candidates))
	copy(sorted, candidates)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })

	byEmail := map[string][]int64{}
	byPhone := map[string][]int64{}
	byName := map[string][]int64{}

	for _, item := range sorted {
		if item.ID <= 0 {
			continue
		}
		seenEmail := map[string]struct{}{}
		for _, e := range item.Contact.Emails {
			addr := strings.ToLower(strings.TrimSpace(e.Address))
			if addr == "" {
				continue
			}
			if _, ok := seenEmail[addr]; ok {
				continue
			}
			seenEmail[addr] = struct{}{}
			byEmail[addr] = append(byEmail[addr], item.ID)
		}

		seenPhone := map[string]struct{}{}
		for _, p := range item.Contact.Phones {
			digits := PhoneDigits(p.Number)
			if len(digits) < 5 {
				continue
			}
			if _, ok := seenPhone[digits]; ok {
				continue
			}
			seenPhone[digits] = struct{}{}
			byPhone[digits] = append(byPhone[digits], item.ID)
		}

		name := strings.ToLower(strings.TrimSpace(item.Contact.DisplayName))
		if name != "" {
			byName[name] = append(byName[name], item.ID)
		}
	}

	var clusters []DuplicateCluster
	seenSets := map[string]struct{}{}
	appendBucket := func(reason DuplicateReason, bucket map[string][]int64) {
		keys := make([]string, 0, len(bucket))
		for k, ids := range bucket {
			if len(ids) >= 2 {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			ids := bucket[k]
			sig := idSetSignature(ids)
			if _, dup := seenSets[sig]; dup {
				continue
			}
			seenSets[sig] = struct{}{}
			outIDs := make([]int64, len(ids))
			copy(outIDs, ids)
			clusters = append(clusters, DuplicateCluster{Reason: reason, Key: k, IDs: outIDs})
		}
	}

	appendBucket(DuplicateByEmail, byEmail)
	appendBucket(DuplicateByPhone, byPhone)
	appendBucket(DuplicateByName, byName)
	return clusters
}

// PhoneDigits extracts ASCII digits from a phone string.
func PhoneDigits(number string) string {
	var b strings.Builder
	for i := 0; i < len(number); i++ {
		c := number[i]
		if c >= '0' && c <= '9' {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func idSetSignature(ids []int64) string {
	var b strings.Builder
	for i, id := range ids {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%d", id)
	}
	return b.String()
}

// ContactOverrides carries optional field overrides applied after merging.
type ContactOverrides struct {
	DisplayName  *string
	GivenName    *string
	FamilyName   *string
	Emails       *[]Email
	Phones       *[]Phone
	Note         *string
	Organization *string
	Department   *string
	JobTitle     *string
	Addresses    *[]Address
	Birthday     *string
	Photo        *string
	VcardExtra   *map[string]any
}

// MergeContacts combines primary and secondaries, unions unique emails/phones/addresses,
// fills blank scalar fields from secondaries in order, applies overrides, and normalizes.
func MergeContacts(primary Contact, secondaries []Contact, overrides *ContactOverrides) (Contact, error) {
	merged := primary
	merged.Emails = append([]Email(nil), primary.Emails...)
	merged.Phones = append([]Phone(nil), primary.Phones...)
	merged.Addresses = append([]Address(nil), primary.Addresses...)
	if len(primary.VcardExtra) > 0 {
		merged.VcardExtra = make(map[string]any, len(primary.VcardExtra))
		for k, v := range primary.VcardExtra {
			merged.VcardExtra[k] = v
		}
	}

	seenEmails := map[string]struct{}{}
	for _, e := range merged.Emails {
		if addr := strings.ToLower(strings.TrimSpace(e.Address)); addr != "" {
			seenEmails[addr] = struct{}{}
		}
	}
	seenPhones := map[string]struct{}{}
	for _, p := range merged.Phones {
		if key := phoneDedupeKey(p.Number); key != "" {
			seenPhones[key] = struct{}{}
		}
	}
	seenAddrs := map[string]struct{}{}
	for _, a := range merged.Addresses {
		seenAddrs[addressDedupeKey(a)] = struct{}{}
	}

	for _, sec := range secondaries {
		if merged.DisplayName == "" {
			merged.DisplayName = sec.DisplayName
		}
		if merged.GivenName == "" {
			merged.GivenName = sec.GivenName
		}
		if merged.FamilyName == "" {
			merged.FamilyName = sec.FamilyName
		}
		if merged.Organization == "" {
			merged.Organization = sec.Organization
		}
		if merged.Department == "" {
			merged.Department = sec.Department
		}
		if merged.JobTitle == "" {
			merged.JobTitle = sec.JobTitle
		}
		if merged.Birthday == "" {
			merged.Birthday = sec.Birthday
		}
		if merged.Photo == "" {
			merged.Photo = sec.Photo
		}
		if merged.Note == "" {
			merged.Note = sec.Note
		}
		for _, e := range sec.Emails {
			addr := strings.ToLower(strings.TrimSpace(e.Address))
			if addr == "" {
				continue
			}
			if _, ok := seenEmails[addr]; ok {
				continue
			}
			seenEmails[addr] = struct{}{}
			merged.Emails = append(merged.Emails, e)
		}
		for _, p := range sec.Phones {
			key := phoneDedupeKey(p.Number)
			if key == "" {
				continue
			}
			if _, ok := seenPhones[key]; ok {
				continue
			}
			seenPhones[key] = struct{}{}
			merged.Phones = append(merged.Phones, p)
		}
		for _, a := range sec.Addresses {
			key := addressDedupeKey(a)
			if _, ok := seenAddrs[key]; ok {
				continue
			}
			seenAddrs[key] = struct{}{}
			merged.Addresses = append(merged.Addresses, a)
		}
		for k, v := range sec.VcardExtra {
			if merged.VcardExtra == nil {
				merged.VcardExtra = map[string]any{}
			}
			if _, exists := merged.VcardExtra[k]; !exists {
				merged.VcardExtra[k] = v
			}
		}
	}

	if overrides != nil {
		if overrides.DisplayName != nil {
			merged.DisplayName = *overrides.DisplayName
		}
		if overrides.GivenName != nil {
			merged.GivenName = *overrides.GivenName
		}
		if overrides.FamilyName != nil {
			merged.FamilyName = *overrides.FamilyName
		}
		if overrides.Emails != nil {
			merged.Emails = *overrides.Emails
		}
		if overrides.Phones != nil {
			merged.Phones = *overrides.Phones
		}
		if overrides.Note != nil {
			merged.Note = *overrides.Note
		}
		if overrides.Organization != nil {
			merged.Organization = *overrides.Organization
		}
		if overrides.Department != nil {
			merged.Department = *overrides.Department
		}
		if overrides.JobTitle != nil {
			merged.JobTitle = *overrides.JobTitle
		}
		if overrides.Addresses != nil {
			merged.Addresses = *overrides.Addresses
		}
		if overrides.Birthday != nil {
			merged.Birthday = *overrides.Birthday
		}
		if overrides.Photo != nil {
			merged.Photo = *overrides.Photo
		}
		if overrides.VcardExtra != nil {
			merged.VcardExtra = *overrides.VcardExtra
		}
	}

	return NormalizeContact(merged)
}

func phoneDedupeKey(number string) string {
	digits := PhoneDigits(number)
	if len(digits) >= 5 {
		return "d:" + digits
	}
	trimmed := strings.ToLower(strings.TrimSpace(number))
	if trimmed == "" {
		return ""
	}
	return "s:" + trimmed
}

func addressDedupeKey(a Address) string {
	return strings.Join([]string{
		strings.ToLower(strings.TrimSpace(a.Street)),
		strings.ToLower(strings.TrimSpace(a.City)),
		strings.ToLower(strings.TrimSpace(a.Region)),
		strings.ToLower(strings.TrimSpace(a.PostalCode)),
		strings.ToLower(strings.TrimSpace(a.Country)),
	}, "|")
}
