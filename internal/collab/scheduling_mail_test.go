package collab

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

const sampleGoogleICS = "BEGIN:VCALENDAR\r\nPRODID:-//Google Inc//Google Calendar 70.9054//EN\r\nVERSION:2.0\r\nMETHOD:REQUEST\r\nBEGIN:VEVENT\r\nDTSTART;TZID=Asia/Shanghai:20261210T093000\r\nDTEND;TZID=Asia/Shanghai:20261210T103000\r\nRRULE:FREQ=WEEKLY;WKST=MO;BYDAY=MO,TU,WE,TH,FR\r\nDTSTAMP:20261209T010000Z\r\nORGANIZER;CN=snow:mailto:snow@dforce.network\r\nUID:google-sync-1@google.com\r\nATTENDEE;PARTSTAT=NEEDS-ACTION:mailto:tiger@urmail.cn\r\nSUMMARY:Unified team meeting room.\r\nSEQUENCE:0\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

func TestParseSchedulingMailGoogleCalendarAndSenderMismatch(t *testing.T) {
	raw := strings.Join([]string{
		"From: Google Calendar <calendar-notification@google.com>",
		"To: tiger@urmail.cn",
		"Cc: backup@urmail.cn",
		"Message-ID: <gcal-1@google.com>",
		"MIME-Version: 1.0",
		"Content-Type: multipart/mixed; boundary=\"b1\"",
		"",
		"--b1",
		"Content-Type: text/calendar; charset=utf-8; method=REQUEST",
		"",
		sampleGoogleICS,
		"--b1",
		"Content-Type: application/ics; name=\"invite.ics\"",
		"Content-Disposition: attachment; filename=\"invite.ics\"",
		"",
		sampleGoogleICS,
		"--b1--",
		"",
	}, "\r\n")

	parsed, err := ParseSchedulingMail(context.Background(), []byte(raw), func(context.Context, string) ([]string, error) {
		return nil, nil
	})
	if err != nil {
		t.Fatalf("ParseSchedulingMail failed: %v", err)
	}
	if parsed.Verified {
		t.Fatalf("expected Verified=false for sender mismatch")
	}
	if parsed.VerificationReason != "SENDER_MISMATCH" {
		t.Fatalf("expected SENDER_MISMATCH, got %q", parsed.VerificationReason)
	}
	if parsed.Message.Event == nil || parsed.Message.Event.Summary != "Unified team meeting room." {
		t.Fatalf("unexpected event: %+v", parsed.Message.Event)
	}
	if len(parsed.Recipients) != 2 || parsed.Recipients[0] != "tiger@urmail.cn" || parsed.Recipients[1] != "backup@urmail.cn" {
		t.Fatalf("unexpected recipients: %+v", parsed.Recipients)
	}
}

func TestParseSchedulingMailIdenticalVsDifferentTextCalendarParts(t *testing.T) {
	sameRaw := fmt.Sprintf("From: snow@dforce.network\r\nTo: tiger@urmail.cn\r\nMessage-ID: <dup-1@dforce.network>\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=\"b2\"\r\n\r\n--b2\r\nContent-Type: text/calendar; charset=utf-8\r\n\r\n%s--b2\r\nContent-Type: text/calendar; charset=utf-8\r\n\r\n%s--b2--\r\n", sampleGoogleICS, sampleGoogleICS)
	if _, err := ParseSchedulingMail(context.Background(), []byte(sameRaw), func(context.Context, string) ([]string, error) {
		return nil, nil
	}); err != nil {
		t.Fatalf("expected identical text/calendar parts to succeed, got %v", err)
	}

	diffICS := strings.Replace(sampleGoogleICS, "SUMMARY:Unified team meeting room.", "SUMMARY:Different summary", 1)
	diffRaw := fmt.Sprintf("From: snow@dforce.network\r\nTo: tiger@urmail.cn\r\nMessage-ID: <dup-2@dforce.network>\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=\"b3\"\r\n\r\n--b3\r\nContent-Type: text/calendar; charset=utf-8\r\n\r\n%s--b3\r\nContent-Type: text/calendar; charset=utf-8\r\n\r\n%s--b3--\r\n", sampleGoogleICS, diffICS)
	if _, err := ParseSchedulingMail(context.Background(), []byte(diffRaw), func(context.Context, string) ([]string, error) {
		return nil, nil
	}); err == nil || !strings.Contains(err.Error(), "ambiguous calendar parts") {
		t.Fatalf("expected ambiguous calendar parts error, got %v", err)
	}
}

func TestParseSchedulingMailPublishAttachment(t *testing.T) {
	publishICS := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:pub-1@example.test\r\nDTSTART:20261210T100000Z\r\nDTEND:20261210T110000Z\r\nSUMMARY:Published Event\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	raw := fmt.Sprintf("From: sender@example.test\r\nCc: tiger@urmail.cn\r\nMessage-ID: <pub-1@example.test>\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=\"b4\"\r\n\r\n--b4\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nSee attached.\r\n--b4\r\nContent-Type: application/octet-stream; name=\"invite.ics\"\r\nContent-Disposition: attachment; filename=\"invite.ics\"\r\n\r\n%s--b4--\r\n", publishICS)

	parsed, err := ParseSchedulingMail(context.Background(), []byte(raw), func(context.Context, string) ([]string, error) {
		return nil, nil
	})
	if err != nil {
		t.Fatalf("ParseSchedulingMail failed: %v", err)
	}
	if parsed.Message.Method != "PUBLISH" {
		t.Fatalf("expected PUBLISH method, got %q", parsed.Message.Method)
	}
	if parsed.Verified || parsed.VerificationReason != "PUBLISH_ONLY" {
		t.Fatalf("expected unverified PUBLISH_ONLY, got verified=%v reason=%q", parsed.Verified, parsed.VerificationReason)
	}
	if parsed.Message.Event == nil || parsed.Message.Event.Summary != "Published Event" {
		t.Fatalf("unexpected event: %+v", parsed.Message.Event)
	}
}
