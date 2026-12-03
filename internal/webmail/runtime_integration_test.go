package webmail_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/webmail"
)

// TestNativeWebmailRuntime runs only inside the isolated fixture started by
// scripts/native-webmail-protocol-acceptance.py. It never uses a product database.
func TestNativeWebmailRuntime(t *testing.T) {
	if os.Getenv("URMAIL_WEBMAIL_RUNTIME") != "1" {
		t.Skip("requires isolated native webmail protocol fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	raw, err := os.ReadFile("/tmp/native-mail-runtime/cert.pem")
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(raw) {
		t.Fatal("fixture CA not loaded")
	}
	tlsConfig := &tls.Config{RootCAs: roots, ServerName: "runtime.example.test", MinVersion: tls.VersionTLS12}
	dialer := webmail.NetDialer{Addr: "127.0.0.1:993", TLS: tlsConfig, Timeout: 5 * time.Second}
	const password = "isolated-fixture-password"
	sender, err := dialer.Dial(ctx, "alice@example.test", password)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sender.Close() }()
	payload := bytes.Repeat([]byte{0, 1, 127, 128, 255}, 2<<20)
	const subject = "native-runtime-protocol-marker"
	outgoing := webmail.Outgoing{
		From: "alice@example.test", To: []string{"bob@example.test"}, Bcc: []string{"hidden@example.test"}, Subject: subject,
		Text: "native body marker", HTML: "<p>native html marker</p>",
		Attachments: []webmail.OutgoingAttachment{{Filename: "exact.bin", ContentType: "application/octet-stream", Content: payload}},
	}
	draft, err := sender.SaveDraft(ctx, "alice@example.test", outgoing, 0, 0)
	if err != nil || draft.UID == 0 || draft.UIDValidity == 0 {
		t.Fatalf("real APPEND: result=%+v err=%v", draft, err)
	}
	t.Logf("PASS real APPEND UID=%d UIDVALIDITY=%d", draft.UID, draft.UIDValidity)
	opened, err := sender.GetMessage(ctx, draft.Folder, draft.UID)
	if err != nil {
		t.Fatal(err)
	}
	if len(opened.Bcc) != 1 || opened.Bcc[0].Email != "hidden@example.test" || strings.TrimSpace(opened.HTML) != outgoing.HTML || strings.TrimSpace(opened.Text) != outgoing.Text {
		t.Fatalf("draft body/recipient mismatch: %+v", opened)
	}
	replaced, err := sender.SaveDraft(ctx, "alice@example.test", outgoing, draft.UID, draft.UIDValidity)
	if err != nil || replaced.CleanupPending || replaced.UID == draft.UID {
		t.Fatalf("real replacement: result=%+v err=%v", replaced, err)
	}
	if _, err = sender.GetMessage(ctx, draft.Folder, draft.UID); err == nil {
		t.Fatal("old draft remained after replacement")
	}
	if _, err = sender.SaveDraft(ctx, "alice@example.test", outgoing, replaced.UID, replaced.UIDValidity+1); !errors.Is(err, webmail.ErrDraftChanged) {
		t.Fatalf("stale validity accepted: %v", err)
	}
	result, err := sender.ListMessages(ctx, replaced.Folder, webmail.ListOpts{Query: "subject:" + subject})
	if err != nil || result.Total != 1 {
		t.Fatalf("search after replacement: total=%d err=%v", result.Total, err)
	}
	selectionReader := sender.(webmail.SelectionReader)
	selectionValidity, matching, err := selectionReader.MatchingUIDs(ctx, replaced.Folder, "subject:"+subject+" has:attachment", false)
	if err != nil || selectionValidity != replaced.UIDValidity || len(matching) != 1 || matching[0] != replaced.UID {
		t.Fatalf("selection captured wrong generation or copies: validity=%d uids=%v err=%v", selectionValidity, matching, err)
	}
	existing, err := selectionReader.ExistingUIDs(ctx, replaced.Folder, []uint32{draft.UID, replaced.UID})
	if err != nil || len(existing) != 1 || existing[0] != replaced.UID {
		t.Fatalf("selection stale-copy check: uids=%v err=%v", existing, err)
	}
	t.Log("PASS real selection snapshot, attachment scope and exact surviving source UIDs")
	rebuilt, err := webmail.OutgoingFromDraft(ctx, sender, replaced.Folder, replaced.UID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rebuilt.Attachments) != 1 || sha256.Sum256(rebuilt.Attachments[0].Content) != sha256.Sum256(payload) {
		t.Fatal("rebuilt draft attachment hash mismatch")
	}
	rebuilt.From = "alice@example.test"
	t.Log("PASS real draft replacement, stale UIDVALIDITY refusal, search, Bcc/HTML/attachment roundtrip")
	exerciseRuntimeFolders(ctx, t, sender, replaced)
	exerciseRuntimeSortedDates(ctx, t, sender)
	if _, err = (webmail.NetSubmitter{Addr: "127.0.0.1:587", Timeout: 10 * time.Second}).Send(ctx, "alice@example.test", password, rebuilt); err != nil {
		t.Fatalf("real SMTP submission: %v", err)
	}
	for _, address := range []string{"bob@example.test", "hidden@example.test"} {
		recipient, err := dialer.Dial(ctx, address, password)
		if err != nil {
			t.Fatal(err)
		}
		verifyRuntimeDelivery(ctx, t, recipient, subject, payload)
		_ = recipient.Close()
	}
	t.Logf("PASS SMTP AUTH→Postfix→Dovecot LMTP→strict fixture-TLS IMAP for To+Bcc, attachment SHA256=%x", sha256.Sum256(payload))
	// Recreate the mailbox through an independent IMAP session, then prove that
	// the stale saved generation cannot replace a new mailbox's messages.
	_ = sender.Close()
	time.Sleep(1100 * time.Millisecond)
	rawConn, err := (&tls.Dialer{Config: tlsConfig}).DialContext(ctx, "tcp", "127.0.0.1:993")
	if err != nil {
		t.Fatal(err)
	}
	_ = rawConn.SetDeadline(time.Now().Add(5 * time.Second))
	reader := bufio.NewReader(rawConn)
	_, err = reader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	for i, command := range []string{`LOGIN "alice@example.test" "` + password + `"`, `DELETE "Drafts"`, `CREATE "Drafts"`} {
		tag := fmt.Sprintf("R%d", i)
		if _, err = io.WriteString(rawConn, tag+" "+command+"\r\n"); err != nil {
			t.Fatal(err)
		}
		for {
			line, readErr := reader.ReadString('\n')
			if readErr != nil {
				t.Fatal(readErr)
			}
			if strings.HasPrefix(line, tag+" OK") {
				break
			}
			if strings.HasPrefix(line, tag+" ") {
				t.Fatalf("mailbox recreation failed: %s", line)
			}
		}
	}
	_ = rawConn.Close()
	sender, err = dialer.Dial(ctx, "alice@example.test", password)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sender.Close() }()
	validity, err := sender.FolderUIDValidity(ctx, "Drafts")
	if err != nil || validity == replaced.UIDValidity {
		t.Fatalf("mailbox recreation validity=%d previous=%d err=%v", validity, replaced.UIDValidity, err)
	}
	if _, err = sender.SaveDraft(ctx, "alice@example.test", outgoing, replaced.UID, replaced.UIDValidity); !errors.Is(err, webmail.ErrDraftChanged) {
		t.Fatalf("recreated mailbox accepted old draft identity: %v", err)
	}
	t.Logf("PASS real Drafts recreation changed UIDVALIDITY %d→%d; stale replacement blocked", replaced.UIDValidity, validity)
}

func exerciseRuntimeSortedDates(ctx context.Context, t *testing.T, client webmail.Client) {
	t.Helper()
	const subject = "runtime-sort-dates"
	copies := make([]uint32, 0, 4)
	var folder string
	before := time.Now().UTC().Add(-2 * time.Second)
	for i, date := range []string{"", "Fri, 13 Feb 2009 23:31:30 +0000", "invalid date", "Sun, 1 Dec 2024 09:05 +0000"} {
		raw := fmt.Sprintf("From: sender@example.test\r\nTo: alice@example.test\r\nSubject: %s\r\nMessage-ID: <date-%d@example.test>\r\nReceived: from original by example.test; Sun, 18 Feb 2024 20:40:23 +0800\r\n", subject, i)
		if i > 0 {
			raw += "References: <date-0@example.test>\r\n"
		}
		if date != "" {
			raw += "Date: " + date + "\r\n"
		}
		ref, err := client.SaveSentCopy(ctx, []byte(raw+"\r\nbody"))
		if err != nil {
			t.Fatal(err)
		}
		copies = append(copies, ref.UID)
		folder = ref.Folder
	}
	for _, descending := range []bool{true, false} {
		want := []uint32{copies[1], copies[3], copies[0], copies[2]}
		if descending {
			want = []uint32{copies[3], copies[1], copies[2], copies[0]}
		}
		var cursor uint32
		for i, uid := range want {
			res, err := client.ListMessages(ctx, folder, webmail.ListOpts{Limit: 1, SortBy: "date", SortDesc: descending, Thread: true, Query: "subject:" + subject, CursorUID: cursor})
			if err != nil || len(res.Messages) != 1 || res.Total != len(copies) || res.CursorReset {
				t.Fatalf("date page %d: %+v error=%v", i, res, err)
			}
			m := res.Messages[0]
			if m.UID != uid || (m.Date == nil) != (i >= 2) || m.InternalDate == nil || m.InternalDate.Before(before) || m.ThreadCount != len(copies) {
				t.Fatalf("unexpected date ordering/detail across thread pages: page=%d row=%+v want=%d", i, m, uid)
			}
			cursor = res.NextCursor
		}
		if cursor != 0 {
			t.Fatal("unexpected next page")
		}
	}
	query := "is:undated subject:" + subject
	res, err := client.ListMessages(ctx, folder, webmail.ListOpts{SortBy: "date", Query: query})
	if err != nil || res.Total != 2 || len(res.Messages) != 2 {
		t.Fatalf("undated filter returned %+v, %v", res, err)
	}
	_, ids, err := client.(webmail.SelectionReader).MatchingUIDs(ctx, folder, query, false)
	if err != nil || len(ids) != 2 {
		t.Fatalf("undated selection = %v, %v", ids, err)
	}
	detail, err := client.GetMessage(ctx, folder, copies[0])
	if err != nil || detail.Date != nil || detail.ReceivedDate == nil || detail.ReceivedDate.UTC().Format(time.RFC3339) != "2024-02-18T12:40:23Z" || detail.InternalDate == nil || detail.InternalDate.Before(before) {
		t.Fatalf("missing distinct date sources: %+v %v", detail, err)
	}
	t.Log("PASS sender dates across four thread pages, undated always last, arrival and original relay timestamp kept distinct, matching undated selection")
}

func verifyRuntimeDelivery(ctx context.Context, t *testing.T, client webmail.Client, subject string, payload []byte) {
	t.Helper()
	var result webmail.ListResult
	var err error
	for attempt := 0; attempt < 100; attempt++ {
		result, err = client.ListMessages(ctx, "INBOX", webmail.ListOpts{Query: "subject:" + subject + " from:alice@example.test text:marker"})
		if err != nil {
			t.Fatal(err)
		}
		if result.Total > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if result.Total != 1 {
		t.Fatalf("expected one delivered message, got %d", result.Total)
	}
	message, err := client.GetMessage(ctx, "INBOX", result.Messages[0].UID)
	if err != nil {
		t.Fatal(err)
	}
	if len(message.Bcc) != 0 || !strings.Contains(message.HTML, "native html marker") || !strings.Contains(message.Text, "native body marker") || len(message.Attachments) != 1 {
		t.Fatalf("delivered MIME mismatch: %+v", message)
	}
	_, _, download, err := client.GetAttachment(ctx, "INBOX", message.UID, message.Attachments[0].PartID)
	if err != nil || sha256.Sum256(download) != sha256.Sum256(payload) {
		t.Fatalf("delivered attachment mismatch: %v", err)
	}
}

func exerciseRuntimeFolders(ctx context.Context, t *testing.T, client webmail.Client, draft webmail.DraftSaveResult) {
	t.Helper()
	manager, ok := client.(webmail.FolderManager)
	if !ok {
		t.Fatal("real IMAP lacks folder management")
	}
	name := "项目 & 资料"
	if err := manager.CreateFolder(ctx, name); err != nil {
		t.Fatal(err)
	}
	folders, err := client.ListFolders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, folder := range folders {
		if folder.Name == name {
			found = true
		}
	}
	if !found {
		t.Fatal("Unicode created folder not decoded from LIST")
	}
	copyResult, err := manager.TransferMessages(ctx, draft.Folder, []uint32{draft.UID}, name, false)
	if err != nil || len(copyResult.Results) != 1 || copyResult.Results[0].Status != "success" || copyResult.UIDValidity == 0 {
		t.Fatalf("real COPYUID result %+v %v", copyResult, err)
	}
	if _, err = client.GetMessage(ctx, draft.Folder, draft.UID); err != nil {
		t.Fatal("copy removed original")
	}
	uid := copyResult.Results[0].DestinationUID
	if _, err = client.GetMessage(ctx, name, uid); err != nil {
		t.Fatal(err)
	}
	renamed := "已改名"
	if err = manager.RenameFolder(ctx, name, renamed); err != nil {
		t.Fatal(err)
	}
	if _, err = client.GetMessage(ctx, renamed, uid); err != nil {
		t.Fatal("rename lost message")
	}
	if err = manager.CreateFolder(ctx, "Recycle-test"); err != nil {
		t.Fatal(err)
	}
	moved, err := manager.TransferMessages(ctx, renamed, []uint32{uid}, "Recycle-test", true)
	if err != nil || moved.Results[0].Status != "success" {
		t.Fatalf("real MOVEUID %+v %v", moved, err)
	}
	if source, err := client.ListMessages(ctx, renamed, webmail.ListOpts{}); err != nil || source.Total != 0 {
		t.Fatalf("moved message remains in source: %+v, %v", source, err)
	}
	if _, err := client.GetMessage(ctx, renamed, uid); err == nil {
		t.Fatal("moved message remains fetchable at its source UID")
	}
	if target, err := client.ListMessages(ctx, "Recycle-test", webmail.ListOpts{}); err != nil || target.Total != 1 || target.Messages[0].UID != moved.Results[0].DestinationUID {
		t.Fatalf("unexpected Trash after move: %+v, %v", target, err)
	}
	if err = manager.DeleteFolder(ctx, renamed); err != nil {
		t.Fatal(err)
	}
	restored, err := manager.TransferMessages(ctx, "Recycle-test", []uint32{moved.Results[0].DestinationUID}, "INBOX", true)
	if err != nil || restored.Results[0].Status != "success" {
		t.Fatalf("real restore %+v %v", restored, err)
	}
	if err = client.DeleteMessages(ctx, "INBOX", []uint32{restored.Results[0].DestinationUID}, true); err != nil {
		t.Fatal(err)
	}
	movedDraft, err := manager.TransferMessages(ctx, draft.Folder, []uint32{draft.UID}, "Recycle-test", true)
	if err != nil || movedDraft.Results[0].Status != "success" {
		t.Fatalf("draft move: %+v, %v", movedDraft, err)
	}
	source, err := client.ListMessages(ctx, draft.Folder, webmail.ListOpts{})
	if err != nil || source.Total != 0 {
		t.Fatalf("draft remains in source: %+v, %v", source, err)
	}
	if _, err := client.GetMessage(ctx, draft.Folder, draft.UID); err == nil {
		t.Fatal("old draft UID still fetchable")
	}
	trash, err := client.ListMessages(ctx, "Recycle-test", webmail.ListOpts{})
	if err != nil || trash.Total != 1 || trash.Messages[0].UID != movedDraft.Results[0].DestinationUID {
		t.Fatalf("draft trash mismatch: %+v, %v", trash, err)
	}
	undo, err := manager.TransferMessages(ctx, "Recycle-test", []uint32{trash.Messages[0].UID}, draft.Folder, true)
	if err != nil || undo.Results[0].Status != "success" {
		t.Fatalf("draft restore: %+v, %v", undo, err)
	}
	source, err = client.ListMessages(ctx, draft.Folder, webmail.ListOpts{})
	if err != nil || source.Total != 1 || source.Messages[0].UID != undo.Results[0].DestinationUID {
		t.Fatalf("restored draft mismatch: %+v, %v", source, err)
	}
	t.Log("PASS Drafts to Trash, source list empty and UID absent, exact destination UID present, undo restored single draft")
	if err = manager.DeleteFolder(ctx, "Recycle-test"); err != nil {
		t.Fatal(err)
	}
	t.Log("PASS real Unicode folder create/rename/delete, UIDPLUS copy, recoverable move/restore and retained original")
}
