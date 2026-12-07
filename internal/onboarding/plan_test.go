package onboarding

import (
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/dnsprovider"
	"github.com/bushixiucai/urmail/internal/mail/nsd"
)

func TestPlanPreservesWebsiteAndThirdPartySPF(t *testing.T) {
	before := []dnsprovider.RemoteRecord{{ID: "site", Record: dnsprovider.Record{Type: "A", Name: "example.test", Value: "192.0.2.55", TTL: 3600}}, {ID: "spf", Record: dnsprovider.Record{Type: "TXT", Name: "example.test", Value: "v=spf1 include:thirdparty.example ~all", TTL: 3600}}}
	wanted := []dnsprovider.Record{{Type: "MX", Name: "@", Value: "mail.example.test", Priority: 10, TTL: 300}, {Type: "TXT", Name: "@", Value: "v=spf1 mx -all", TTL: 300}}
	changes, err := BuildChanges("example.test", before, wanted)
	if err != nil || len(changes.Conflicts) != 0 || len(changes.Actions) != 2 {
		t.Fatalf("%+v %v", changes, err)
	}
	if changes.Actions[1].Kind != "update" || changes.Actions[1].Before.ID != "spf" || changes.Actions[1].After.Value != "v=spf1 include:thirdparty.example mx ~all" {
		t.Fatalf("thirdparty SPF was overwritten: %+v", changes.Actions[1])
	}
	records, err := ManagedRecords("example.test", before, changes)
	if err != nil {
		t.Fatal(err)
	}
	files, err := nsd.Generate(nsd.NodeConfig{ListenAddresses: []string{"127.0.0.1"}, Hostname: "mail.example.test", PrimaryDomain: "example.test", PublicIPv4: "192.0.2.1", Nameservers: []string{"ns.example.test"}}, nsd.Snapshot{Zones: []nsd.Zone{{Domain: "example.test", Mode: "managed", Serial: 1, Explicit: true, Records: records}}})
	if err != nil {
		t.Fatal(err)
	}
	for path, body := range files {
		if strings.HasSuffix(path, ".zone") && (strings.Contains(body, "@ IN A 192.0.2.1") || !strings.Contains(body, "192.0.2.55")) {
			t.Fatalf("website takeover: %s", body)
		}
	}
}
func TestPlanRejectsConflictsAndOwnershipWrites(t *testing.T) {
	cases := []struct {
		name    string
		before  []dnsprovider.RemoteRecord
		wanted  []dnsprovider.Record
		wantErr bool
	}{
		{"foreign MX", []dnsprovider.RemoteRecord{{ID: "foreign", Record: dnsprovider.Record{Type: "MX", Name: "example.test", Value: "foreign.example.test", Priority: 10}}}, []dnsprovider.Record{{Type: "MX", Name: "@", Value: "mail.example.test", Priority: 10}}, false},
		{"duplicate SPF despite one exact", []dnsprovider.RemoteRecord{{ID: "one", Record: dnsprovider.Record{Type: "TXT", Name: "example.test", Value: "v=spf1 mx -all"}}, {ID: "two", Record: dnsprovider.Record{Type: "TXT", Name: "example.test", Value: "v=spf1 include:foreign.example ~all"}}}, []dnsprovider.Record{{Type: "TXT", Name: "@", Value: "v=spf1 mx -all"}}, false},
		{"ownership challenge", nil, []dnsprovider.Record{{Type: "TXT", Name: "_urmail-verify.example.test", Value: "forged"}}, true},
		{"foreign namespace", nil, []dnsprovider.Record{{Type: "TXT", Name: "other.test", Value: "forged"}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := BuildChanges("example.test", tc.before, tc.wanted)
			if tc.wantErr {
				if err == nil {
					t.Fatal("unsafe plan accepted")
				}
			} else if err != nil || len(plan.Conflicts) == 0 || len(plan.Actions) != 0 {
				t.Fatalf("conflict was overwritten %+v %v", plan, err)
			}
		})
	}
}

func TestBuildChangesWithOptions(t *testing.T) {
	before := []dnsprovider.RemoteRecord{
		{ID: "mx1", Record: dnsprovider.Record{Type: "MX", Name: "example.test", Value: "old-mx.example.test", Priority: 10, TTL: 300}},
		{ID: "dmarc1", Record: dnsprovider.Record{Type: "TXT", Name: "_dmarc.example.test", Value: "v=DMARC1; p=none", TTL: 300}},
	}
	wanted := []dnsprovider.Record{
		{Type: "MX", Name: "@", Value: "mail.example.test", Priority: 10, TTL: 300},
		{Type: "TXT", Name: "@", Value: "v=spf1 mx -all", TTL: 300},
		{Type: "TXT", Name: "_dmarc.example.test", Value: "v=DMARC1; p=quarantine", TTL: 300},
		{Type: "CNAME", Name: "autoconfig.example.test", Value: "mail.example.test", TTL: 300},
		{Type: "CNAME", Name: "autodiscover.example.test", Value: "mail.example.test", TTL: 300},
	}

	opts := PlanOptions{
		IncludeOptional: map[string]bool{
			"autoconfig":   false,
			"autodiscover": false,
		},
		ConflictResolutions: map[string]string{
			"MX example.test":         "overwrite",
			"TXT _dmarc.example.test": "skip",
		},
	}
	changes, err := BuildChangesWithOptions("example.test", before, wanted, opts)
	if err != nil {
		t.Fatalf("BuildChangesWithOptions error: %v", err)
	}
	if len(changes.Conflicts) != 0 {
		t.Fatalf("expected 0 conflicts, got %+v", changes.Conflicts)
	}
	if len(changes.Actions) != 2 {
		t.Fatalf("expected 2 actions (MX update + SPF create), got %+v", changes.Actions)
	}
	if changes.Actions[0].Kind != "update" || changes.Actions[0].Before == nil || changes.Actions[0].Before.ID != "mx1" {
		t.Fatalf("expected MX overwrite action, got %+v", changes.Actions[0])
	}
	if changes.Actions[1].Kind != "create" || changes.Actions[1].After.Type != dnsprovider.RecordTypeTXT {
		t.Fatalf("expected SPF create action, got %+v", changes.Actions[1])
	}
	if err := validatePlannedActions("example.test", changes.Actions); err != nil {
		t.Fatalf("validatePlannedActions rejected valid PlanOptions actions: %v", err)
	}
	if err := validatePlannedActions("example.test", []Action{{Kind: "create", After: dnsprovider.Record{Type: "TXT", Name: "_urmail-verify.example.test", Value: "bad"}}}); err == nil {
		t.Fatal("expected validatePlannedActions to reject _urmail-verify.*")
	}
	if err := validatePlannedActions("example.test", []Action{{Kind: "create", After: dnsprovider.Record{Type: "TXT", Name: "other.test", Value: "bad"}}}); err == nil {
		t.Fatal("expected validatePlannedActions to reject outside-domain record")
	}

	fullMsgChanges, err := BuildChangesWithOptions("example.test", before, wanted, PlanOptions{
		IncludeOptional: map[string]bool{"autoconfig": false, "autodiscover": false},
		ConflictResolutions: map[string]string{
			"MX example.test requires manual resolution":                 "overwrite",
			"TXT _dmarc.example.test has duplicate incompatible records": "skip",
		},
	})
	if err != nil {
		t.Fatalf("BuildChangesWithOptions full-message keys error: %v", err)
	}
	if len(fullMsgChanges.Conflicts) != 0 || len(fullMsgChanges.Actions) != 2 {
		t.Fatalf("expected 0 conflicts and 2 actions with full-message keys, got %+v", fullMsgChanges)
	}

	dupSPF := []dnsprovider.RemoteRecord{
		{ID: "spf1", Record: dnsprovider.Record{Type: "TXT", Name: "example.test", Value: `"v=spf1 mx -all"`, TTL: 300}},
		{ID: "spf2", Record: dnsprovider.Record{Type: "TXT", Name: "example.test", Value: "v=spf1 mx -all", TTL: 300}},
	}
	dupChanges, err := BuildChangesWithOptions("example.test", dupSPF, []dnsprovider.Record{{Type: "TXT", Name: "@", Value: "v=spf1 mx -all", TTL: 300}}, PlanOptions{
		ConflictResolutions: map[string]string{"TXT example.test": "overwrite"},
	})
	if err != nil {
		t.Fatalf("duplicate SPF resolution error: %v", err)
	}
	if len(dupChanges.Conflicts) != 0 || len(dupChanges.Actions) != 1 || dupChanges.Actions[0].Kind != "delete" || dupChanges.Actions[0].Before == nil || dupChanges.Actions[0].Before.ID != "spf2" {
		t.Fatalf("expected 1 delete action for duplicate spf2, got %+v", dupChanges)
	}
	if err := validatePlannedActions("example.test", dupChanges.Actions); err != nil {
		t.Fatalf("validatePlannedActions rejected delete action: %v", err)
	}
}
