package plugingo

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

type fakeSync struct {
	gotMailbox int64
	upsert     SourceSyncUpsertRequest
	err        error
}

func (f *fakeSync) Describe(mb int64) (SourceSyncDescribeResult, error) {
	f.gotMailbox = mb
	return SourceSyncDescribeResult{CanWrite: true, Features: []string{SourceSyncFeatureChanges, SourceSyncFeatureETag},
		Scheduling: &SourceSyncScheduling{Mode: "server", SelfAddresses: []string{"me@example.com"}}}, f.err
}
func (f *fakeSync) Changes(mb int64, in SourceSyncChangesRequest) (SourceSyncChangesResult, error) {
	f.gotMailbox = mb
	return SourceSyncChangesResult{Mode: "delta", Items: []SourceSyncItem{{Key: "k1", ETag: "e1"}}, NextCursor: in.Cursor + "+"}, f.err
}
func (f *fakeSync) Fetch(mb int64, in SourceSyncFetchRequest) (SourceSyncFetchResult, error) {
	return SourceSyncFetchResult{Items: []SourceSyncItem{{Key: in.Keys[0], Content: "BEGIN:VCALENDAR"}}}, f.err
}
func (f *fakeSync) Upsert(mb int64, in SourceSyncUpsertRequest) (SourceSyncUpsertResult, error) {
	f.upsert = in
	return SourceSyncUpsertResult{Key: "new", ETag: "e2", Status: "created",
		ScheduleResults: []SourceSyncScheduleResult{{Address: "bob@example.com", Status: "delivered"}}}, f.err
}
func (f *fakeSync) Delete(mb int64, in SourceSyncDeleteRequest) (SourceSyncDeleteResult, error) {
	return SourceSyncDeleteResult{Status: "already_deleted"}, f.err
}

func syncReq(op, payload string) ProviderRequest {
	return ProviderRequest{Contract: ProviderCalendarSync, ID: "agenda_sync", Operation: op, MailboxID: 42, Payload: json.RawMessage(payload)}
}

func TestHandleSourceSyncDispatch(t *testing.T) {
	f := &fakeSync{}
	resp := HandleSourceSync(syncReq(SourceSyncOpDescribe, ``), f)
	if !resp.OK || f.gotMailbox != 42 {
		t.Fatalf("describe: %+v (mailbox %d)", resp, f.gotMailbox)
	}
	var d SourceSyncDescribeResult
	if err := json.Unmarshal(resp.Data, &d); err != nil || !d.CanWrite || d.Scheduling == nil || d.Scheduling.Mode != "server" {
		t.Fatalf("describe data: %v %+v", err, d)
	}

	resp = HandleSourceSync(syncReq(SourceSyncOpChanges, `{"cursor":"c","limit":50}`), f)
	var c SourceSyncChangesResult
	if err := json.Unmarshal(resp.Data, &c); err != nil || !resp.OK || c.NextCursor != "c+" || len(c.Items) != 1 {
		t.Fatalf("changes: %+v %v", resp, err)
	}

	resp = HandleSourceSync(syncReq(SourceSyncOpFetch, `{"keys":["k1"]}`), f)
	if !resp.OK || !strings.Contains(string(resp.Data), "BEGIN:VCALENDAR") {
		t.Fatalf("fetch: %+v", resp)
	}

	resp = HandleSourceSync(syncReq(SourceSyncOpUpsert,
		`{"if_none_match":true,"content":"BEGIN:VCALENDAR","request_id":"r1","scheduling":{"notify":"default","scope":"all","confirm_id":7}}`), f)
	if !resp.OK || f.upsert.RequestID != "r1" || !f.upsert.IfNoneMatch || f.upsert.Scheduling == nil || f.upsert.Scheduling.ConfirmID != 7 {
		t.Fatalf("upsert: %+v / %+v", resp, f.upsert)
	}
	if !strings.Contains(string(resp.Data), `"address":"bob@example.com"`) {
		t.Fatalf("schedule_results missing: %s", resp.Data)
	}

	resp = HandleSourceSync(syncReq(SourceSyncOpDelete, `{"key":"k1","request_id":"r2"}`), f)
	if !resp.OK || !strings.Contains(string(resp.Data), "already_deleted") {
		t.Fatalf("delete: %+v", resp)
	}
}

func TestHandleSourceSyncRejectsBadInput(t *testing.T) {
	f := &fakeSync{}
	for name, tc := range map[string]struct {
		req  ProviderRequest
		want string
	}{
		"wrong contract":            {ProviderRequest{Contract: ProviderCalendarSource, Operation: SourceSyncOpDescribe}, SourceSyncErrUnsupported},
		"unknown op":                {syncReq("snapshot", `{}`), SourceSyncErrUnsupported},
		"bad json":                  {syncReq(SourceSyncOpChanges, `{"cursor":`), SourceSyncErrRejected},
		"upsert without request_id": {syncReq(SourceSyncOpUpsert, `{"content":"x"}`), SourceSyncErrRejected},
		"delete without request_id": {syncReq(SourceSyncOpDelete, `{"key":"k"}`), SourceSyncErrRejected},
	} {
		resp := HandleSourceSync(tc.req, f)
		if resp.OK || resp.Error != tc.want {
			t.Errorf("%s: %+v, want %s", name, resp, tc.want)
		}
	}
	if f.upsert.Content != "" {
		t.Fatal("handler must not run for rejected requests")
	}
}

func TestHandleSourceSyncErrorMapping(t *testing.T) {
	resp := HandleSourceSync(syncReq(SourceSyncOpDescribe, ``), &fakeSync{err: &SourceSyncError{Code: SourceSyncErrRateLimited, RetryAfter: 1500 * time.Millisecond}})
	if resp.OK || resp.Error != SourceSyncErrRateLimited || !strings.Contains(string(resp.Data), `"retry_after_ms":1500`) {
		t.Fatalf("rate limited: %+v", resp)
	}
	resp = HandleSourceSync(syncReq(SourceSyncOpDescribe, ``), &fakeSync{err: errors.New("secret token abc leaked in message")})
	if resp.OK || resp.Error != SourceSyncErrTemporary || strings.Contains(resp.Error+string(resp.Data), "secret") {
		t.Fatalf("arbitrary errors must collapse to TEMPORARY without text: %+v", resp)
	}
}

func TestSourceSyncContractConstants(t *testing.T) {
	if ProviderCalendarSync != "source.calendar.sync@1" || ProviderContactsSync != "source.contacts.sync@1" {
		t.Fatal("contract ids are frozen")
	}
	if ScopeSourceCalendarWrite != "source.calendar:write" || ScopeSourceContactsWrite != "source.contacts:write" {
		t.Fatal("scopes are frozen")
	}
}
