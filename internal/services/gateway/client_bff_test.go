package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/platform/problem"
	"github.com/bushixiucai/urmail/internal/platform/resourcetoken"
	"github.com/bushixiucai/urmail/internal/services/integration/push"
	mailsync "github.com/bushixiucai/urmail/internal/services/mailbox/sync"
)

// conformanceSyncBackend is an in-memory reference implementation of the
// /api/client/v1 delta and LWW+server-authority batch protocol for conformance testing.
type conformanceSyncBackend struct {
	mu       sync.Mutex
	now      func() time.Time
	messages map[int64]map[string]*conformanceMsg
	batchOps int
}

type conformanceMsg struct {
	LinkedAccountID int64
	Provider        string
	MessageID       string
	Folder          string
	UID             int64
	ModSeq          int64
	Subject         string
	Flags           []string
	Deleted         bool
	ReceivedAt      time.Time
}

func newConformanceSyncBackend(now func() time.Time) *conformanceSyncBackend {
	b := &conformanceSyncBackend{
		now:      now,
		messages: make(map[int64]map[string]*conformanceMsg),
	}
	b.messages[10] = map[string]*conformanceMsg{
		"1001:m1": {
			LinkedAccountID: 1001,
			Provider:        mailsync.ProviderLocalDovecot,
			MessageID:       "m1",
			Folder:          "INBOX",
			UID:             1,
			ModSeq:          10,
			Subject:         "Welcome",
			Flags:           []string{},
			ReceivedAt:      now().Add(-2 * time.Hour),
		},
		"1002:m2": {
			LinkedAccountID: 1002,
			Provider:        mailsync.ProviderGmail,
			MessageID:       "m2",
			Folder:          "INBOX",
			UID:             2,
			ModSeq:          20,
			Subject:         "Invoice",
			Flags:           []string{"\\Seen"},
			ReceivedAt:      now().Add(-1 * time.Hour),
		},
	}
	return b
}

func (b *conformanceSyncBackend) Delta(_ context.Context, q DeltaQuery) (DeltaResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	var sinceDovecot uint64
	var sinceGmail int64
	if q.Cursor != nil {
		if st, ok := q.Cursor.Accounts[1001]; ok {
			sinceDovecot = st.HighestModSeq
		}
		if st, ok := q.Cursor.Accounts[1002]; ok {
			sinceGmail, _ = strconv.ParseInt(st.HistoryID, 10, 64)
		}
	}

	var changes []SyncChangeItem
	maxDovecot := sinceDovecot
	maxGmail := sinceGmail

	for _, msg := range b.messages[q.ProfileID] {
		if q.AccountID > 0 && msg.LinkedAccountID != q.AccountID {
			continue
		}
		if q.Folder != "" && msg.Folder != q.Folder {
			continue
		}
		if msg.LinkedAccountID == 1001 && uint64(msg.ModSeq) > sinceDovecot {
			changes = append(changes, SyncChangeItem{
				LinkedAccountID: msg.LinkedAccountID,
				Provider:        msg.Provider,
				MessageID:       msg.MessageID,
				Folder:          msg.Folder,
				UID:             msg.UID,
				ModSeq:          msg.ModSeq,
				Subject:         msg.Subject,
				Flags:           append([]string(nil), msg.Flags...),
				Deleted:         msg.Deleted,
				ReceivedAt:      msg.ReceivedAt,
			})
			if uint64(msg.ModSeq) > maxDovecot {
				maxDovecot = uint64(msg.ModSeq)
			}
		}
		if msg.LinkedAccountID == 1002 && msg.ModSeq > sinceGmail {
			changes = append(changes, SyncChangeItem{
				LinkedAccountID: msg.LinkedAccountID,
				Provider:        msg.Provider,
				MessageID:       msg.MessageID,
				Folder:          msg.Folder,
				UID:             msg.UID,
				ModSeq:          msg.ModSeq,
				Subject:         msg.Subject,
				Flags:           append([]string(nil), msg.Flags...),
				Deleted:         msg.Deleted,
				ReceivedAt:      msg.ReceivedAt,
			})
			if msg.ModSeq > maxGmail {
				maxGmail = msg.ModSeq
			}
		}
	}

	next := mailsync.NewCompositeCursor(q.ProfileID, b.now())
	next, _ = next.WithAccountState(mailsync.AccountCursorState{
		LinkedAccountID: 1001,
		Provider:        mailsync.ProviderLocalDovecot,
		UIDValidity:     1,
		HighestModSeq:   maxDovecot,
	})
	next, _ = next.WithAccountState(mailsync.AccountCursorState{
		LinkedAccountID: 1002,
		Provider:        mailsync.ProviderGmail,
		HistoryID:       strconv.FormatInt(maxGmail, 10),
	})

	return DeltaResult{
		Accounts: []AccountSyncState{
			{LinkedAccountID: 1001, Provider: mailsync.ProviderLocalDovecot},
			{LinkedAccountID: 1002, Provider: mailsync.ProviderGmail},
		},
		Changes:    changes,
		NextCursor: next,
		ServerTime: b.now(),
	}, nil
}

func (b *conformanceSyncBackend) ApplyBatch(_ context.Context, profileID int64, ops []SyncBatchOperation) (BatchResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.batchOps++

	profileMsgs := b.messages[profileID]
	results := make([]SyncBatchOperationResult, 0, len(ops))
	applied := 0

	for _, op := range ops {
		key := strconv.FormatInt(op.LinkedAccountID, 10) + ":" + op.MessageID
		msg, ok := profileMsgs[key]
		if !ok {
			results = append(results, SyncBatchOperationResult{
				OpID:      op.OpID,
				Status:    "not_found",
				ErrorCode: "MESSAGE_NOT_FOUND",
			})
			continue
		}
		if op.ExpectedModSeq > 0 && msg.ModSeq != op.ExpectedModSeq {
			results = append(results, SyncBatchOperationResult{
				OpID:         op.OpID,
				Status:       "conflict",
				ServerModSeq: msg.ModSeq,
				ServerFolder: msg.Folder,
				ServerFlags:  append([]string(nil), msg.Flags...),
				ErrorCode:    "MODSEQ_CONFLICT",
			})
			continue
		}
		msg.ModSeq++
		switch op.Action {
		case "mark_read":
			msg.Flags = []string{"\\Seen"}
		case "mark_unread":
			msg.Flags = []string{}
		case "move":
			if op.TargetFolder != "" {
				msg.Folder = op.TargetFolder
			}
		case "archive":
			msg.Folder = "Archive"
		case "delete":
			msg.Deleted = true
		}
		applied++
		results = append(results, SyncBatchOperationResult{
			OpID:         op.OpID,
			Status:       "applied",
			ServerModSeq: msg.ModSeq,
			ServerFolder: msg.Folder,
			ServerFlags:  append([]string(nil), msg.Flags...),
		})
	}

	next := mailsync.NewCompositeCursor(profileID, b.now())
	if m1, ok := profileMsgs["1001:m1"]; ok {
		next, _ = next.WithAccountState(mailsync.AccountCursorState{
			LinkedAccountID: 1001,
			Provider:        mailsync.ProviderLocalDovecot,
			UIDValidity:     1,
			HighestModSeq:   uint64(m1.ModSeq),
		})
	}
	return BatchResult{
		Applied:    applied,
		Results:    results,
		NextCursor: next,
	}, nil
}

type conformanceDeviceStore struct {
	mu      sync.Mutex
	now     func() time.Time
	devices map[int64]map[string]DeviceRegistration
}

func newConformanceDeviceStore(now func() time.Time) *conformanceDeviceStore {
	return &conformanceDeviceStore{
		now:     now,
		devices: make(map[int64]map[string]DeviceRegistration),
	}
}

func (s *conformanceDeviceStore) RegisterDevice(_ context.Context, profileID int64, req RegisterDeviceRequest) (DeviceRegistration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.devices[profileID] == nil {
		s.devices[profileID] = make(map[string]DeviceRegistration)
	}
	reg := DeviceRegistration{
		AccountProfileID: profileID,
		DeviceID:         req.DeviceID,
		Platform:         req.Platform,
		DeviceName:       req.DeviceName,
		AppVersion:       req.AppVersion,
		PushProvider:     req.PushProvider,
		RegisteredAt:     s.now(),
	}
	s.devices[profileID][req.DeviceID] = reg
	return reg, nil
}

func (s *conformanceDeviceStore) DeleteDevice(_ context.Context, profileID int64, deviceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	byProfile := s.devices[profileID]
	if byProfile == nil {
		return ErrDeviceNotFound
	}
	if _, ok := byProfile[deviceID]; !ok {
		return ErrDeviceNotFound
	}
	delete(byProfile, deviceID)
	return nil
}

func setupClientBFFRouter(t *testing.T) (*gin.Engine, *conformanceSyncBackend, *mailsync.Codec, time.Time) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	now := time.Date(2026, 12, 6, 14, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return now }

	codec, err := mailsync.NewCodec([]byte("test-cursor-secret-32-bytes-min!"), mailsync.WithClock(nowFn))
	if err != nil {
		t.Fatalf("NewCodec: %v", err)
	}
	signer, err := resourcetoken.NewSigner([]byte("test-ticket-secret-32-bytes-min!"), resourcetoken.WithClock(nowFn))
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}
	syncBackend := newConformanceSyncBackend(nowFn)
	deviceStore := newConformanceDeviceStore(nowFn)

	handler, err := NewClientBFFHandler(ClientBFFDeps{
		CursorCodec:      codec,
		TicketSigner:     signer,
		SyncBackend:      syncBackend,
		DeviceStore:      deviceStore,
		MinClientVersion: "1.2.0",
		Now:              nowFn,
	})
	if err != nil {
		t.Fatalf("NewClientBFFHandler: %v", err)
	}

	r := gin.New()
	r.Use(func(c *gin.Context) {
		// Test auth injector via X-Test-Profile-ID header.
		if raw := c.GetHeader("X-Test-Profile-ID"); raw != "" {
			if pid, err := strconv.ParseInt(raw, 10, 64); err == nil {
				p := principal.Principal{
					TenantID:         1,
					MailboxID:        pid,
					SubType:          principal.SubTypeMailbox,
					AccountProfileID: pid,
					AuthType:         principal.AuthTypeOAuth,
				}
				c.Request = c.Request.WithContext(principal.WithContext(c.Request.Context(), p))
			}
		}
		c.Next()
	})
	handler.RegisterRoutes(r.Group("/api/client/v1"))
	return r, syncBackend, codec, now
}

func TestClientBFFConformance_CursorTamperRejected(t *testing.T) {
	r, _, codec, now := setupClientBFFRouter(t)

	cur, _ := mailsync.NewCompositeCursor(10, now).WithAccountState(mailsync.AccountCursorState{
		LinkedAccountID: 1001,
		Provider:        mailsync.ProviderLocalDovecot,
		UIDValidity:     1,
		HighestModSeq:   10,
	})
	tok, _ := codec.Encode(cur)
	tampered := tok[:len(tok)-2] + "XX"

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/client/v1/sync/delta?cursor="+tampered, nil)
	req.Header.Set("X-Test-Profile-ID", "10")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for tampered cursor, got %d (%s)", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Header().Get("Content-Type"), problem.ContentType) {
		t.Fatalf("expected RFC 9457 content type, got %q", w.Header().Get("Content-Type"))
	}
}

func TestClientBFFConformance_DeltaIdempotentAndResume(t *testing.T) {
	r, backend, _, _ := setupClientBFFRouter(t)

	// 1. Initial sync (no cursor) returns all 2 messages across local_dovecot + gmail.
	req1 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/client/v1/sync/delta", nil)
	req1.Header.Set("X-Test-Profile-ID", "10")
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, req1)
	if w1.Code != http.StatusOK {
		t.Fatalf("initial delta failed: %d %s", w1.Code, w1.Body.String())
	}
	var resp1 SyncDeltaResponse
	if err := json.Unmarshal(w1.Body.Bytes(), &resp1); err != nil {
		t.Fatalf("unmarshal resp1: %v", err)
	}
	if len(resp1.Changes) != 2 || resp1.NextCursor == "" {
		t.Fatalf("expected 2 changes and next_cursor, got %+v", resp1)
	}

	// 2. Re-fetching with next_cursor is idempotent (0 changes).
	req2 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/client/v1/sync/delta?cursor="+resp1.NextCursor, nil)
	req2.Header.Set("X-Test-Profile-ID", "10")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("idempotent delta failed: %d", w2.Code)
	}
	var resp2 SyncDeltaResponse
	_ = json.Unmarshal(w2.Body.Bytes(), &resp2)
	if len(resp2.Changes) != 0 {
		t.Fatalf("expected 0 changes on idempotent resume, got %d", len(resp2.Changes))
	}

	// 3. New server change on account 1001 is returned on breakpoint resume.
	backend.mu.Lock()
	backend.messages[10]["1001:m3"] = &conformanceMsg{
		LinkedAccountID: 1001,
		Provider:        mailsync.ProviderLocalDovecot,
		MessageID:       "m3",
		Folder:          "INBOX",
		UID:             3,
		ModSeq:          11,
		Subject:         "Follow-up",
		ReceivedAt:      backend.now(),
	}
	backend.mu.Unlock()

	req3 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/client/v1/sync/delta?cursor="+resp2.NextCursor, nil)
	req3.Header.Set("X-Test-Profile-ID", "10")
	w3 := httptest.NewRecorder()
	r.ServeHTTP(w3, req3)
	var resp3 SyncDeltaResponse
	_ = json.Unmarshal(w3.Body.Bytes(), &resp3)
	if len(resp3.Changes) != 1 || resp3.Changes[0].MessageID != "m3" {
		t.Fatalf("expected only m3 on incremental resume, got %+v", resp3.Changes)
	}
}

func TestClientBFFConformance_BatchIdempotencyReplay(t *testing.T) {
	r, backend, _, _ := setupClientBFFRouter(t)

	payload := `{"operations":[{"op_id":"op-1","linked_account_id":1001,"message_id":"m1","action":"mark_read"}]}`

	// Missing Idempotency-Key -> 400.
	reqMissing := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/client/v1/sync/batch", bytes.NewBufferString(payload))
	reqMissing.Header.Set("X-Test-Profile-ID", "10")
	reqMissing.Header.Set("Content-Type", "application/json")
	wMissing := httptest.NewRecorder()
	r.ServeHTTP(wMissing, reqMissing)
	if wMissing.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing Idempotency-Key, got %d", wMissing.Code)
	}

	// First call executes mutation.
	req1 := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/client/v1/sync/batch", bytes.NewBufferString(payload))
	req1.Header.Set("X-Test-Profile-ID", "10")
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("Idempotency-Key", "batch-key-1")
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, req1)
	if w1.Code != http.StatusOK || w1.Header().Get(HeaderIdempotencyReplayed) != "false" {
		t.Fatalf("first batch failed: %d replayed=%q %s", w1.Code, w1.Header().Get(HeaderIdempotencyReplayed), w1.Body.String())
	}

	// Second call with same Idempotency-Key replays without executing backend again.
	req2 := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/client/v1/sync/batch", bytes.NewBufferString(payload))
	req2.Header.Set("X-Test-Profile-ID", "10")
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Idempotency-Key", "batch-key-1")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK || w2.Header().Get(HeaderIdempotencyReplayed) != "true" {
		t.Fatalf("replayed batch failed: %d replayed=%q", w2.Code, w2.Header().Get(HeaderIdempotencyReplayed))
	}
	if w1.Body.String() != w2.Body.String() {
		t.Fatalf("replayed body mismatch: %s vs %s", w1.Body.String(), w2.Body.String())
	}
	if backend.batchOps != 1 {
		t.Fatalf("expected backend ApplyBatch called once, got %d", backend.batchOps)
	}
}

func TestClientBFFConformance_BatchConflictLWWServerAuthority(t *testing.T) {
	r, _, _, _ := setupClientBFFRouter(t)

	// Stale expected_modseq=5 (server has 10) -> conflict with authoritative state.
	payload := `{"operations":[{"op_id":"op-conflict","linked_account_id":1001,"message_id":"m1","action":"archive","expected_modseq":5}]}`
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/client/v1/sync/batch", bytes.NewBufferString(payload))
	req.Header.Set("X-Test-Profile-ID", "10")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "batch-conflict-1")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 with conflict item, got %d", w.Code)
	}
	var resp SyncBatchResponse
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if len(resp.Results) != 1 || resp.Results[0].Status != "conflict" || resp.Results[0].ServerModSeq != 10 {
		t.Fatalf("expected conflict with server_modseq=10, got %+v", resp.Results)
	}
}

func TestClientBFFConformance_CrossProfileForbidden(t *testing.T) {
	r, _, codec, now := setupClientBFFRouter(t)

	// 1. Cursor belonging to profile 10 used by profile 20 -> 403.
	cur, _ := mailsync.NewCompositeCursor(10, now).WithAccountState(mailsync.AccountCursorState{
		LinkedAccountID: 1001,
		Provider:        mailsync.ProviderLocalDovecot,
		UIDValidity:     1,
		HighestModSeq:   10,
	})
	tok, _ := codec.Encode(cur)

	reqDelta := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/client/v1/sync/delta?cursor="+tok, nil)
	reqDelta.Header.Set("X-Test-Profile-ID", "20")
	wDelta := httptest.NewRecorder()
	r.ServeHTTP(wDelta, reqDelta)
	if wDelta.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-profile cursor, got %d", wDelta.Code)
	}

	// 2. Batch targeting profile 10 while authenticated as profile 20 -> 403.
	reqBatch := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/client/v1/sync/batch", bytes.NewBufferString(`{"account_profile_id":10,"operations":[{"op_id":"1","linked_account_id":1001,"message_id":"m1","action":"mark_read"}]}`))
	reqBatch.Header.Set("X-Test-Profile-ID", "20")
	reqBatch.Header.Set("Content-Type", "application/json")
	reqBatch.Header.Set("Idempotency-Key", "cross-profile-1")
	wBatch := httptest.NewRecorder()
	r.ServeHTTP(wBatch, reqBatch)
	if wBatch.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-profile batch, got %d", wBatch.Code)
	}
}

func TestClientBFFConformance_EventTicketOneTimeAndOriginBound(t *testing.T) {
	r, _, _, _ := setupClientBFFRouter(t)

	// 1. Issue ticket bound to https://app.example.com
	reqTicket := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/client/v1/events/ticket", bytes.NewBufferString(`{"transport":"sse"}`))
	reqTicket.Header.Set("X-Test-Profile-ID", "10")
	reqTicket.Header.Set("Origin", "https://app.example.com")
	wTicket := httptest.NewRecorder()
	r.ServeHTTP(wTicket, reqTicket)
	if wTicket.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d %s", wTicket.Code, wTicket.Body.String())
	}
	var tResp EventsTicketResponse
	_ = json.Unmarshal(wTicket.Body.Bytes(), &tResp)

	// 2. Wrong Origin -> 403 Forbidden (ticket is NOT consumed on origin mismatch).
	reqWrongOrigin := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/client/v1/events?ticket="+tResp.Ticket, nil)
	reqWrongOrigin.Header.Set("Origin", "https://evil.example")
	wWrong := httptest.NewRecorder()
	r.ServeHTTP(wWrong, reqWrongOrigin)
	if wWrong.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong Origin, got %d", wWrong.Code)
	}

	// 3. Matching Origin -> 200 text/event-stream.
	reqOK := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/client/v1/events?ticket="+tResp.Ticket, nil)
	reqOK.Header.Set("Origin", "https://app.example.com")
	wOK := httptest.NewRecorder()
	r.ServeHTTP(wOK, reqOK)
	if wOK.Code != http.StatusOK || !strings.Contains(wOK.Body.String(), "event: connected") {
		t.Fatalf("expected 200 SSE connected event, got %d %q", wOK.Code, wOK.Body.String())
	}

	// 4. Replaying same ticket -> 401 Unauthorized.
	reqReplay := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/client/v1/events?ticket="+tResp.Ticket, nil)
	reqReplay.Header.Set("Origin", "https://app.example.com")
	wReplay := httptest.NewRecorder()
	r.ServeHTTP(wReplay, reqReplay)
	if wReplay.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on ticket replay, got %d", wReplay.Code)
	}
}

func TestClientBFFConformance_MinClientVersionNegotiation(t *testing.T) {
	r, _, _, _ := setupClientBFFRouter(t)

	// Client version 1.1.0 < MinClientVersion 1.2.0 -> 426 Upgrade Required.
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/client/v1/sync/delta", nil)
	req.Header.Set("X-Test-Profile-ID", "10")
	req.Header.Set("X-Client-Version", "1.1.0")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusUpgradeRequired {
		t.Fatalf("expected 426 Upgrade Required, got %d", w.Code)
	}
	if w.Header().Get(HeaderMinClientVersion) != "1.2.0" {
		t.Fatalf("expected X-Min-Client-Version=1.2.0, got %q", w.Header().Get(HeaderMinClientVersion))
	}
}

func TestClientBFFConformance_DeviceLifecycle(t *testing.T) {
	r, _, _, _ := setupClientBFFRouter(t)

	body := `{"device_id":"ios-dev-1","platform":"ios","push_provider":"` + push.ProviderRelay + `","push_token":"apns-tok"}`
	reqReg := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/client/v1/devices", bytes.NewBufferString(body))
	reqReg.Header.Set("X-Test-Profile-ID", "10")
	reqReg.Header.Set("Content-Type", "application/json")
	wReg := httptest.NewRecorder()
	r.ServeHTTP(wReg, reqReg)
	if wReg.Code != http.StatusCreated {
		t.Fatalf("expected 201 on device register, got %d %s", wReg.Code, wReg.Body.String())
	}

	// Cross-profile delete -> 404.
	reqOtherDel := httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/api/client/v1/devices/ios-dev-1", nil)
	reqOtherDel.Header.Set("X-Test-Profile-ID", "20")
	wOtherDel := httptest.NewRecorder()
	r.ServeHTTP(wOtherDel, reqOtherDel)
	if wOtherDel.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on cross-profile delete, got %d", wOtherDel.Code)
	}

	// Owner delete -> 204, second delete -> 404.
	reqDel := httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/api/client/v1/devices/ios-dev-1", nil)
	reqDel.Header.Set("X-Test-Profile-ID", "10")
	wDel := httptest.NewRecorder()
	r.ServeHTTP(wDel, reqDel)
	if wDel.Code != http.StatusNoContent {
		t.Fatalf("expected 204 on owner delete, got %d", wDel.Code)
	}

	reqDel2 := httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/api/client/v1/devices/ios-dev-1", nil)
	reqDel2.Header.Set("X-Test-Profile-ID", "10")
	wDel2 := httptest.NewRecorder()
	r.ServeHTTP(wDel2, reqDel2)
	if wDel2.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on second delete, got %d", wDel2.Code)
	}
}
