package collab

import (
	"errors"
	"strings"
	"testing"
)

func TestNormalizeContactDedupesAndRejectsInjection(t *testing.T) {
	got, err := NormalizeContact(Contact{
		DisplayName: "  Ada Lovelace ",
		Emails: []Email{
			{Address: " Ada@Example.Test "},
			{Address: "ada@example.test"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.DisplayName != "Ada Lovelace" || len(got.Emails) != 1 || got.Emails[0].Address != "ada@example.test" {
		t.Fatalf("%+v", got)
	}
	if _, err := NormalizeContact(Contact{Emails: []Email{{Address: "not-an-email"}}}); !errors.Is(err, ErrInvalidContact) {
		t.Fatalf("err=%v", err)
	}
	if _, err := NormalizeContact(Contact{}); !errors.Is(err, ErrInvalidContact) {
		t.Fatalf("empty err=%v", err)
	}
}

func TestNormalizeContactEnhancedFieldsAndPhotoSafety(t *testing.T) {
	validPNG := "data:image/png;base64,iVBORw0KGgo="
	got, err := NormalizeContact(Contact{
		DisplayName:  "Ada Lovelace",
		Organization: "  Analytical Engine Co  ",
		Department:   "  Mathematics  ",
		JobTitle:     "  Lead Mathematician ",
		Birthday:     " 1815-12-10 ",
		Photo:        validPNG,
		Addresses: []Address{
			{Street: " 10 Downing ", City: " London ", PostalCode: " SW1A ", Country: " UK ", Label: " work "},
			{Street: "   "},
		},
		VcardExtra: map[string]any{"X-CUSTOM": "ok"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Organization != "Analytical Engine Co" || got.Department != "Mathematics" || got.JobTitle != "Lead Mathematician" || got.Birthday != "1815-12-10" || got.Photo != validPNG || len(got.Addresses) != 1 || got.Addresses[0].Label != "work" {
		t.Fatalf("unexpected normalized contact: %+v", got)
	}

	// Reject control chars in department/organization/job_title/birthday
	if _, err := NormalizeContact(Contact{DisplayName: "A", Department: "Eng\nEvil"}); !errors.Is(err, ErrInvalidContact) {
		t.Fatalf("expected ErrInvalidContact for control char in department, got %v", err)
	}
	if _, err := NormalizeContact(Contact{DisplayName: "A", Department: strings.Repeat("d", 201)}); !errors.Is(err, ErrInvalidContact) {
		t.Fatalf("expected ErrInvalidContact for long department, got %v", err)
	}
	if _, err := NormalizeContact(Contact{DisplayName: "A", Birthday: strings.Repeat("1", 33)}); !errors.Is(err, ErrInvalidContact) {
		t.Fatalf("expected ErrInvalidContact for long birthday, got %v", err)
	}

	// Reject unsafe photo URIs (XSS / SSRF)
	for _, bad := range []string{
		"https://evil.example/a.png",
		"http://127.0.0.1/a.png",
		"data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=",
		"data:text/html;base64,PGh0bWw+",
		"data:image/png;base64,not-valid-base64!!!",
	} {
		if _, err := NormalizeContact(Contact{DisplayName: "A", Photo: bad}); !errors.Is(err, ErrInvalidContact) {
			t.Fatalf("expected ErrInvalidContact for photo %q, got %v", bad, err)
		}
	}
}

func TestVCardEnhancedRoundTrip(t *testing.T) {
	in := Contact{
		DisplayName:  "Ada Lovelace",
		GivenName:    "Ada",
		FamilyName:   "Lovelace",
		Organization: "Analytical Co",
		Department:   "R&D",
		JobTitle:     "Architect",
		Birthday:     "1815-12-10",
		Photo:        "data:image/png;base64,iVBORw0KGgo=",
		Emails:       []Email{{Address: "ada@example.test", Label: "work"}},
		Phones:       []Phone{{Number: "+1 555 0100", Label: "cell"}},
		Addresses:    []Address{{Street: "1 Main St", City: "London", Region: "LDN", PostalCode: "EC1", Country: "UK", Label: "work"}},
		Note:         "Notes",
	}
	card, err := VCard(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(card, "ORG:Analytical Co;R&D") {
		t.Fatalf("missing ORG: %s", card)
	}
	got, err := ParseVCard(card)
	if err != nil {
		t.Fatal(err)
	}
	if got.Organization != "Analytical Co" || got.Department != "R&D" || got.JobTitle != "Architect" || got.Birthday != "1815-12-10" || got.Photo != in.Photo || len(got.Addresses) != 1 || got.Addresses[0].City != "London" {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}
}

func TestFormatAndParseContactsCSV(t *testing.T) {
	in := []Contact{{
		DisplayName:  "=cmd|' /C calc'!A0",
		GivenName:    "Ada",
		FamilyName:   "Lovelace",
		Emails:       []Email{{Address: "ada@example.test"}},
		Phones:       []Phone{{Number: "+15550100"}},
		Organization: "Acme",
		Department:   "Eng",
		JobTitle:     "VP",
		Addresses:    []Address{{Street: "1 Main", City: "NY", Region: "NY", PostalCode: "10001", Country: "US"}},
		Birthday:     "1990-01-01",
		Note:         "+formula",
	}}
	out, err := FormatContactsCSV(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "'=cmd") || !strings.Contains(out, "'+15550100") || !strings.Contains(out, "'+formula") {
		t.Fatalf("missing CSV formula guard: %s", out)
	}
	parsed, err := ParseContactsCSV(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed) != 1 || parsed[0].DisplayName != "=cmd|' /C calc'!A0" || parsed[0].Department != "Eng" || parsed[0].Addresses[0].PostalCode != "10001" {
		t.Fatalf("unexpected CSV roundtrip: %+v", parsed)
	}
}

func TestDetectDuplicatesAndMerge(t *testing.T) {
	clusters := DetectDuplicates([]DuplicateCandidate{
		{ID: 1, Contact: Contact{DisplayName: "Alice", Emails: []Email{{Address: "alice@example.test"}}, Phones: []Phone{{Number: "+1 (555) 010-9999"}}}},
		{ID: 2, Contact: Contact{DisplayName: "Alice A.", Emails: []Email{{Address: "ALICE@EXAMPLE.TEST"}}}},
		{ID: 3, Contact: Contact{DisplayName: "Bob", Phones: []Phone{{Number: "15550109999"}}}},
		{ID: 4, Contact: Contact{DisplayName: "Charlie", Emails: []Email{{Address: "c1@example.test"}}}},
		{ID: 5, Contact: Contact{DisplayName: " charlie ", Emails: []Email{{Address: "c2@example.test"}}}},
	})
	if len(clusters) != 3 {
		t.Fatalf("expected 3 clusters, got %+v", clusters)
	}
	if clusters[0].Reason != DuplicateByEmail || clusters[0].Key != "alice@example.test" || len(clusters[0].IDs) != 2 {
		t.Fatalf("cluster 0=%+v", clusters[0])
	}
	if clusters[1].Reason != DuplicateByPhone || clusters[1].Key != "15550109999" || len(clusters[1].IDs) != 2 {
		t.Fatalf("cluster 1=%+v", clusters[1])
	}
	if clusters[2].Reason != DuplicateByName || clusters[2].Key != "charlie" || len(clusters[2].IDs) != 2 {
		t.Fatalf("cluster 2=%+v", clusters[2])
	}

	newTitle := "Principal"
	merged, err := MergeContacts(
		Contact{DisplayName: "Alice", Emails: []Email{{Address: "alice@example.test"}}},
		[]Contact{{DisplayName: "Alice", Department: "Platform", Emails: []Email{{Address: "alice@example.test"}, {Address: "alice2@example.test"}}, Phones: []Phone{{Number: "555-0100"}}}},
		&ContactOverrides{JobTitle: &newTitle},
	)
	if err != nil {
		t.Fatal(err)
	}
	if merged.Department != "Platform" || merged.JobTitle != "Principal" || len(merged.Emails) != 2 || len(merged.Phones) != 1 {
		t.Fatalf("merged=%+v", merged)
	}
}
