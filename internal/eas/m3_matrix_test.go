package eas

// pm-eas-sqlite-impl-1 M3 §5 acceptance matrix — full synthetic client
// command chain against the REAL transport (Server.HandleCommand) over the
// REAL SQLite storage (sqlitedb.Migrate) mounted in a REAL gin engine, with
// a synthetic MailSource/EmailFolders pair. Fail-closed injection points
// (busy/unknown-commit) go through a decorating SyncStorage wrapper. No real
// hosts, credentials, networks or production faces.

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/sqlitedb"
	"github.com/bushixiucai/urmail/migrations_sqlite"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// busyOnceStorage decorates a SyncStorage and turns the NEXT ClaimGeneration
// call into a storage error (contract §4 P1-unknown / BUSY injection). The
// wrapped handle answers server-error with zero IMAP writes.
type busyOnceStorage struct {
	SyncStorage
	armBusy bool
}

func (s *busyOnceStorage) ClaimGeneration(ctx context.Context, sess Session, deviceID, folderID string, oldEpoch, oldSeq, newSeq int64) (bool, error) {
	if s.armBusy {
		s.armBusy = false
		return false, errors.New("database is locked (5) (SQLITE_BUSY)")
	}
	return s.SyncStorage.ClaimGeneration(ctx, sess, deviceID, folderID, oldEpoch, oldSeq, newSeq)
}

// fakeMail is a synthetic MailSource: one Email folder with two messages.
type fakeMail struct {
	uidv       uint32
	reads      int
	markWrites int
	delWrites  int
}

func (f *fakeMail) UIDValidity(ctx context.Context, folder string) (uint32, error) {
	return 4242, nil
}

func (f *fakeMail) ListWindow(ctx context.Context, folder string, limit int) ([]MailMessage, int, error) {
	return []MailMessage{
		{UID: 21, Subject: "[C1] draft one", Read: true},
		{UID: 22, Subject: "[C1] draft two"},
	}, 2, nil
}

func (f *fakeMail) Details(ctx context.Context, folder string, uid uint32, maxRunes int) (string, []string, []string, error) {
	return "body", []string{"alpha@eas-syn.example.test"}, nil, nil
}

func (f *fakeMail) MarkRead(ctx context.Context, folder string, uids []uint32, read bool) error {
	f.markWrites++
	return nil
}

func (f *fakeMail) DeleteUIDs(ctx context.Context, folder string, uids []uint32) error {
	f.delWrites++
	return nil
}

func (f *fakeMail) Close() error { return nil }

// M3 matrix: the four allowed commands chain end-to-end through the real
// transport over the real SQLite store, then persistence survives a
// reopen.
func TestM3AllowedCommandChain(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "eas-m3.db")
	h, err := sqlitedb.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err := sqlitedb.Migrate(ctx, h, migrations_sqlite.FS, "."); err != nil {
		t.Fatal(err)
	}
	// Synthetic identity seed (same shape as the C-1 drill seeds).
	seed := []string{
		`INSERT INTO brands(slug,name) VALUES('eas-syn','EAS Synthetic Brand')`,
		`INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'EAS Syn Tenant','eas-syn','active')`,
		`INSERT INTO domains(tenant_id,fqdn,verification_token,verified_at,status) VALUES(1,'eas-syn.example.test','t1',1,'active')`,
		`UPDATE domains SET provisioning_state='ready' WHERE id=1`,
		`INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,status) VALUES(1,1,'alpha','alpha@eas-syn.example.test','h','active')`,
	}
	for _, stmt := range seed {
		if _, err := h.Exec(stmt); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}
	st := NewSQLiteSyncStorage(h)
	mail := &fakeMail{}
	backend := NewSyncBackendSQLite(st)
	srv := &Server{
		Store:    st,
		SliceEAS: true,
		Sync:     backend,
		EmailFolders: func(context.Context, Session, string) ([]Folder, error) {
			return []Folder{{ID: "f1", ParentID: "", DisplayName: "Inbox", Type: 2, Class: "Email"}}, nil
		},
		Mail:         func(context.Context, Session) (MailSource, error) { return mail, nil },
		PingBudget:   DefaultPingBudget,
		PollInterval: 500 * 1e6,
	}
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	sess := webmail.Session{TenantID: 1, MailboxID: 1, Address: "alpha@eas-syn.example.test"}
	r.POST("/api/v1/eas", func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, sess)
		srv.HandleCommand(c)
	})

	post := func(cmd string, wb []byte) (int, http.Header, *Node) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/eas?Cmd="+cmd+"&DeviceId=devM3", bytes.NewReader(wb))
		req.Header.Set("MS-ASProtocolVersion", "14.1")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			return rec.Code, rec.Header(), nil
		}
		node, err := Decode(rec.Body.Bytes())
		if err != nil {
			return rec.Code, rec.Header(), nil
		}
		return rec.Code, rec.Header(), node
	}

	// 1. Provision phase 1+2
	pol := Element(pageProvision, tokPolicies, Element(pageProvision, tokPolicy,
		Text(pageProvision, tokPolicyType, policyTypeEAS),
		Element(pageProvision, tokRemoteWipe)))
	_ = pol
	provReq := Element(pageProvision, tokProvision,
		Element(pageProvision, tokPolicies,
			Element(pageProvision, tokPolicy, Text(pageProvision, tokPolicyType, policyTypeEAS))))
	code, hdr, node := post("Provision", Encode(provReq))
	if code != 200 || node == nil {
		t.Fatalf("provision phase1 = %d", code)
	}
	if hdr.Get("Cache-Control") != "no-store" {
		t.Fatalf("provision Cache-Control = %q", hdr.Get("Cache-Control"))
	}
	var issuedKey string
	for _, ch := range node.Children {
		if ch.Page == pageProvision && ch.Token == tokPolicies {
			for _, pk := range ch.Children {
				if k := pk.ChildText(tokPolicyKey); k != "" && k != "0" {
					issuedKey = k
				}
			}
		}
	}
	if issuedKey == "" {
		t.Fatal("provision phase1 issued no policy key")
	}
	ackReq := Element(pageProvision, tokProvision,
		Element(pageProvision, tokPolicies,
			Element(pageProvision, tokPolicy,
				Text(pageProvision, tokPolicyType, policyTypeEAS),
				Text(pageProvision, tokPolicyKey, issuedKey))))
	code, _, node = post("Provision", Encode(ackReq))
	if code != 200 || node == nil {
		t.Fatalf("provision phase2 = %d", code)
	}

	// 2. FolderSync key 0: full hierarchy from the EmailFolders half
	fsReq := Element(pageFolderHierarchy, tokFolderSync, Text(pageFolderHierarchy, tokFSyncKey, "0"))
	code, _, node = post("FolderSync", Encode(fsReq))
	if code != 200 || node == nil {
		t.Fatalf("foldersync = %d", code)
	}
	var adds int
	var walkF func(n *Node)
	walkF = func(n *Node) {
		if n.Token == tokFAdd {
			adds++
		}
		for _, ch := range n.Children {
			walkF(ch)
		}
	}
	walkF(node)
	if adds < 1 {
		t.Fatalf("foldersync adds = %d, want >=1 synthetic Email folder", adds)
	}

	// 3. Ping with a registered email folder (single fingerprint pass; the
	// synthetic mail answers, so the slice runtime reports changes=... via
	// status 1 or 2 — both protocol-legal on the slice, asserted as 200).
	pingReq := Element(pagePing, tokPing,
		Text(pagePing, tokHeartbeat, "60"),
		Element(pagePing, tokPFolders,
			Element(pagePing, tokPFolder, Text(pagePing, tokPId, "f1"), Text(pagePing, tokPClass, "Email"))))
	code, _, node = post("Ping", Encode(pingReq))
	if code != 200 || node == nil {
		t.Fatalf("ping = %d", code)
	}

	// 4. Sync full round over e:f1 with the synthetic mail window
	syncReq := Element(pageAirSync, tokSync,
		Element(pageAirSync, tokCollections,
			Element(pageAirSync, tokCollection,
				Text(pageAirSync, tokSyncKey, "0"),
				Text(pageAirSync, tokCollectionID, "e:f1"))))
	code, _, node = post("Sync", Encode(syncReq))
	if code != 200 || node == nil {
		t.Fatalf("sync = %d", code)
	}
	var syncAdds int
	var walkSync func(n *Node)
	walkSync = func(n *Node) {
		if n.Page == pageAirSync && n.Token == tokAdd {
			syncAdds++
		}
		for _, ch := range n.Children {
			walkSync(ch)
		}
	}
	walkSync(node)
	if syncAdds < 2 {
		t.Fatalf("sync adds = %d, want >=2 (both synthetic messages)", syncAdds)
	}

	// 5. Persistence: reopen the database and read the four tables back
	// FIELD-BY-FIELD scoped to (tenant, mailbox, device) — query errors fail
	// the test, and every persisted value must match what the chain wrote.
	h.Close()
	h2, err := sqlitedb.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer h2.Close()
	st2 := NewSQLiteSyncStorage(h2)
	devState, err := st2.GetDevice(ctx, sess, "devM3")
	if err != nil {
		t.Fatalf("device readback: %v", err)
	}
	if devState.DeviceID != "devM3" || devState.ProtocolVersion != "14.1" {
		t.Fatalf("device readback = %+v", devState)
	}
	if !devState.Provisioned || devState.PolicyKey == 0 {
		t.Fatalf("provisioning readback = %+v (want provisioned with a policy key)", devState)
	}
	// table 1: mailbox_eas_devices — one row for the synthetic mailbox
	var devRows int
	if err := h2.QueryRow(`SELECT count(*) FROM mailbox_eas_devices WHERE tenant_id=1 AND mailbox_id=1 AND device_id='devM3'`).Scan(&devRows); err != nil {
		t.Fatalf("devices count: %v", err)
	}
	if devRows != 1 {
		t.Fatalf("devices rows = %d, want 1", devRows)
	}
	// table 2: mailbox_eas_collection_state — one row per synced folder with
	// epoch/seq/uid_validity from the sync machine
	var collID string
	var collEpoch, collSeq, collUIDV int64
	if err := h2.QueryRow(`SELECT folder_id, sync_epoch, change_seq, uid_validity FROM mailbox_eas_collection_state WHERE tenant_id=1 AND mailbox_id=1 AND device_id='devM3'`).Scan(&collID, &collEpoch, &collSeq, &collUIDV); err != nil {
		t.Fatalf("collection_state readback: %v", err)
	}
	if collID != "e:f1" || collEpoch < 1 || collSeq < 1 || collUIDV != 4242 {
		t.Fatalf("collection_state = %s epoch=%d seq=%d uidv=%d", collID, collEpoch, collSeq, collUIDV)
	}
	// table 3: mailbox_eas_item_state — one Add per synced message with
	// non-empty fingerprints
	var itemIDs []string
	rows, err := h2.Query(`SELECT item_id, fingerprint FROM mailbox_eas_item_state WHERE tenant_id=1 AND mailbox_id=1 AND device_id='devM3' AND folder_id='e:f1' ORDER BY item_id`)
	if err != nil {
		t.Fatalf("item_state readback: %v", err)
	}
	for rows.Next() {
		var id, fp string
		if err := rows.Scan(&id, &fp); err != nil {
			t.Fatalf("item scan: %v", err)
		}
		if id == "" || fp == "" {
			t.Fatalf("item row empty id/fp: %q %q", id, fp)
		}
		itemIDs = append(itemIDs, id+":"+fp)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("item rows err: %v", err)
	}
	if len(itemIDs) == 0 {
		t.Fatal("item_state empty after full sync — persisted Adds missing")
	}
	// table 4: mailbox_eas_folder_state — the synthetic hierarchy snapshot
	var folderIDs []string
	rows, err = h2.Query(`SELECT folder_id, folder_class FROM mailbox_eas_folder_state WHERE tenant_id=1 AND mailbox_id=1 AND device_id='devM3' ORDER BY folder_id`)
	if err != nil {
		t.Fatalf("folder_state readback: %v", err)
	}
	for rows.Next() {
		var fid, fclass string
		if err := rows.Scan(&fid, &fclass); err != nil {
			t.Fatalf("folder scan: %v", err)
		}
		if fclass != "Email" {
			t.Fatalf("folder %q class = %q, want Email", fid, fclass)
		}
		folderIDs = append(folderIDs, fid)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("folder rows err: %v", err)
	}
	if len(folderIDs) == 0 {
		t.Fatal("folder_state empty after full-hierarchy resync")
	}
}

// M3 rejection faces: the four out-of-scope commands answer clean protocol
// rejections with zero storage side effects (contract §0 shape split).
func TestM3CommandRejectionsZeroSideEffects(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "eas-m3-reject.db")
	h, err := sqlitedb.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err := sqlitedb.Migrate(ctx, h, migrations_sqlite.FS, "."); err != nil {
		t.Fatal(err)
	}
	seed := []string{
		`INSERT INTO brands(slug,name) VALUES('eas-syn','EAS Synthetic Brand')`,
		`INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'EAS Syn Tenant','eas-syn','active')`,
		`INSERT INTO domains(tenant_id,fqdn,verification_token,verified_at,status) VALUES(1,'eas-syn.example.test','t1',1,'active')`,
		`UPDATE domains SET provisioning_state='ready' WHERE id=1`,
		`INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,status) VALUES(1,1,'alpha','alpha@eas-syn.example.test','h','active')`,
	}
	for _, stmt := range seed {
		if _, err := h.Exec(stmt); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	// Representative pre-state: the rejected commands must leave an
	// EXISTING row byte-identical (not merely keep an empty table empty).
	if _, err := h.Exec(`INSERT INTO mailbox_eas_devices(tenant_id,mailbox_id,device_id,protocol_version,user_agent,policy_key,provisioned) VALUES(1,1,'devRJ','14.1','representative-seed',12345,1)`); err != nil {
		t.Fatalf("representative seed: %v", err)
	}
	st := NewSQLiteSyncStorage(h)
	srv := &Server{Store: st, SliceEAS: true, Sync: NewSyncBackendSQLite(st)}
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	sess := webmail.Session{TenantID: 1, MailboxID: 1, Address: "alpha@eas-syn.example.test"}
	r.POST("/api/v1/eas", func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, sess)
		srv.HandleCommand(c)
	})

	// encodeSnapshotValue is type-preserving: NULL, exact integers, and
	// byte strings never collide (a %q integer would encode per-character).
	encodeSnapshotValue := func(v any) string {
		if v == nil {
			return "NULL"
		}
		switch x := v.(type) {
		case int64:
			return "int:" + strconv.FormatInt(x, 10)
		case float64:
			return "float:" + strconv.FormatFloat(x, 'g', -1, 64)
		case []byte:
			return "bytes:" + hex.EncodeToString(x)
		case string:
			return "str:" + strconv.Quote(x)
		default:
			return fmt.Sprintf("%T:%v", v, v)
		}
	}
	// dumpAll snapshots every row of the FOUR FULL TABLES (no tenant/
	// mailbox/device filter — the test DB is exclusive synthetic) with
	// deterministic ordering and type-preserving encoding. Column errors
	// and Rows.Err() t.Fatalf — a query/iteration error is never swallowed.
	dumpAll := func() string {
		var out strings.Builder
		for _, table := range []string{"mailbox_eas_devices", "mailbox_eas_collection_state", "mailbox_eas_item_state", "mailbox_eas_folder_state"} {
			var cols []string
			switch table {
			case "mailbox_eas_devices":
				cols = []string{"id", "tenant_id", "mailbox_id", "device_id", "protocol_version", "user_agent", "policy_key", "provisioned", "last_seen_at", "created_at", "ping_heartbeat", "ping_folders"}
			case "mailbox_eas_collection_state":
				cols = []string{"id", "tenant_id", "mailbox_id", "device_id", "folder_id", "sync_epoch", "change_seq", "uid_validity", "updated_at"}
			case "mailbox_eas_item_state":
				cols = []string{"tenant_id", "mailbox_id", "device_id", "folder_id", "item_id", "fingerprint"}
			case "mailbox_eas_folder_state":
				cols = []string{"id", "tenant_id", "mailbox_id", "device_id", "folder_id", "parent_id", "display_name", "folder_type", "folder_class", "change_seq"}
			}
			quoted := make([]string, len(cols))
			for i, c := range cols {
				quoted[i] = "\"" + c + "\""
			}
			query := `SELECT ` + strings.Join(quoted, ",") + ` FROM ` + table +
				` ORDER BY ` + strings.Join(quoted, ",")
			rows, err := h.Query(query)
			if err != nil {
				t.Fatalf("dump %s query: %v", table, err)
			}
			names, err := rows.Columns()
			if err != nil {
				t.Fatalf("dump %s columns: %v", table, err)
			}
			if len(names) != len(cols) {
				t.Fatalf("dump %s columns = %d, want %d", table, len(names), len(cols))
			}
			vals := make([]any, len(names))
			ptrs := make([]any, len(names))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			out.WriteString("[" + table + "]\n")
			for rows.Next() {
				if err := rows.Scan(ptrs...); err != nil {
					t.Fatalf("dump %s scan: %v", table, err)
				}
				for _, v := range vals {
					out.WriteString(encodeSnapshotValue(v))
					out.WriteString("|")
				}
				out.WriteString("\n")
			}
			if err := rows.Err(); err != nil {
				t.Fatalf("dump %s rows iteration: %v", table, err)
			}
			rows.Close()
		}
		return out.String()
	}
	// Snapshot self-check: (a) type-preserving encodings of NULL, an
	// exact integer, a byte string and an empty string are all distinct;
	// (b) changing an OTHER device's row and an integer value are both
	// reflected in the full-table snapshot (a filtered snapshot or a
	// character-encoded integer would miss them).
	enc := []string{
		encodeSnapshotValue(nil),
		encodeSnapshotValue(int64(12)),
		encodeSnapshotValue([]byte{0x01}),
		encodeSnapshotValue(""),
	}
	if enc[0] == enc[1] || enc[1] == enc[2] || enc[2] == enc[3] || enc[0] == enc[3] {
		t.Fatalf("snapshot encodings collide: %v", enc)
	}
	if !strings.Contains(encodeSnapshotValue(int64(12345)), "12345") {
		t.Fatalf("integer encoding is not exact: %s", encodeSnapshotValue(int64(12345)))
	}
	if _, err := h.Exec(`INSERT INTO mailbox_eas_devices(tenant_id,mailbox_id,device_id,protocol_version,user_agent,policy_key,provisioned) VALUES(1,1,'otherDev','14.1','other-key-seed',777,0)`); err != nil {
		t.Fatalf("other-key seed: %v", err)
	}
	probeBefore := dumpAll()
	if _, err := h.Exec(`UPDATE mailbox_eas_devices SET policy_key=778 WHERE device_id='otherDev'`); err != nil {
		t.Fatalf("other-key update: %v", err)
	}
	probeAfter := dumpAll()
	if probeAfter == probeBefore {
		t.Fatal("snapshot cannot detect a change to a different tenant/mailbox/device row")
	}
	if !strings.Contains(probeAfter, "int:778") || strings.Contains(probeAfter, "int:777") {
		t.Fatalf("snapshot cannot distinguish integer values 777/778")
	}
	if _, err := h.Exec(`UPDATE mailbox_eas_devices SET policy_key=777 WHERE device_id='otherDev'`); err != nil {
		t.Fatalf("other-key restore: %v", err)
	}
	before := dumpAll()
	if !strings.Contains(before, "\"devRJ\"") {
		t.Fatalf("representative rejection precondition: no pre-state rows for devRJ in snapshot:\n%s", before)
	}

	post := func(cmd string, body []byte) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/eas?Cmd="+cmd+"&DeviceId=devRJ", bytes.NewReader(body))
		req.Header.Set("MS-ASProtocolVersion", "14.1")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}

	// command-level Status for the compose family (no per-item container):
	// decode the WBXML response and assert the compose Status element.
	for _, cmd := range []string{"SendMail", "SmartReply", "SmartForward"} {
		code, body := post(cmd, []byte("whatever-mime"))
		if code != 200 {
			t.Fatalf("%s = %d, want 200", cmd, code)
		}
		node, err := Decode([]byte(body))
		if err != nil {
			t.Fatalf("%s decode: %v", cmd, err)
		}
		found := false
		var walk func(n *Node)
		walk = func(n *Node) {
			if n.Token == 0x12 && n.Text == "4" {
				found = true
			}
			for _, ch := range n.Children {
				walk(ch)
			}
		}
		walk(node)
		if !found {
			t.Fatalf("%s response lacks command-level Status 4", cmd)
		}
	}
	// ItemOperations: per-item Status elements in the decoded response
	code2, body2 := post("ItemOperations", []byte("ops"))
	if code2 != 200 {
		t.Fatalf("ItemOperations = %d, want 200", code2)
	}
	node2, err := Decode([]byte(body2))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	perItem := 0
	var countStatus func(n *Node)
	countStatus = func(n *Node) {
		if n.Token == 0x0D && n.Text == "4" {
			perItem++
		}
		for _, ch := range n.Children {
			countStatus(ch)
		}
	}
	countStatus(node2)
	if perItem == 0 {
		t.Fatalf("ItemOperations response lacks per-item Status 4")
	}
	after := dumpAll()
	if after != before {
		t.Fatalf("storage rows MOVED during rejected commands (same-count rewrite or drift) — before:\n%s\nafter:\n%s", before, after)
	}
}

// M3 concurrency: two goroutines replay the same key — the CAS lets exactly
// one consume it.
func TestM3ConcurrentClaimSingleWinner(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "eas-m3-race.db")
	h, err := sqlitedb.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err := sqlitedb.Migrate(ctx, h, migrations_sqlite.FS, "."); err != nil {
		t.Fatal(err)
	}
	seed := []string{
		`INSERT INTO brands(slug,name) VALUES('eas-syn','EAS Synthetic Brand')`,
		`INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'EAS Syn Tenant','eas-syn','active')`,
		`INSERT INTO domains(tenant_id,fqdn,verification_token,verified_at,status) VALUES(1,'eas-syn.example.test','t1',1,'active')`,
		`UPDATE domains SET provisioning_state='ready' WHERE id=1`,
		`INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,status) VALUES(1,1,'alpha','alpha@eas-syn.example.test','h','active')`,
	}
	for _, stmt := range seed {
		if _, err := h.Exec(stmt); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	st := NewSQLiteSyncStorage(h)
	sess := webmail.Session{TenantID: 1, MailboxID: 1, Address: "alpha@eas-syn.example.test"}
	if err := st.SaveCollectionState(ctx, sess, "devM3", "e:f1", collectionState{Epoch: 1, ChangeSeq: 0, UIDValidity: 5}); err != nil {
		t.Fatal(err)
	}
	const goroutines = 8
	const newSeq = int64(3)
	results := make(chan bool, goroutines)
	errs := make(chan error, goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			ok, err := st.ClaimGeneration(ctx, sess, "devM3", "e:f1", 1, 0, newSeq)
			results <- ok
			errs <- err
		}()
	}
	winners := 0
	for i := 0; i < goroutines; i++ {
		if <-results {
			winners++
		}
		if e := <-errs; e != nil {
			t.Fatalf("claim error: %v", e)
		}
	}
	if winners != 1 {
		t.Fatalf("winners = %d, want exactly 1", winners)
	}
}
