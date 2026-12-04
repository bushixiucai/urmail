package webmail

import (
	"bufio"
	"context"
	"io"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestConversationUIDFlags(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	t.Cleanup(func() {
		_ = serverConn.Close()
		_ = clientConn.Close()
	})

	go func() {
		w := bufio.NewWriter(serverConn)
		r := bufio.NewReader(serverConn)
		_, _ = io.WriteString(w, "* OK ready\r\n")
		_ = w.Flush()
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			tag := fields[0]
			switch {
			case strings.Contains(line, "SELECT "):
				_, _ = io.WriteString(w, "* 2 EXISTS\r\n* OK [UIDVALIDITY 99] ok\r\n"+tag+" OK [READ-WRITE] Select completed\r\n")
			case strings.Contains(line, "UID FETCH "):
				_, _ = io.WriteString(w, "* 1 FETCH (UID 10 FLAGS (\\Seen \\Flagged))\r\n* 2 FETCH (UID 12 FLAGS ())\r\n"+tag+" OK Fetch completed\r\n")
			default:
				_, _ = io.WriteString(w, tag+" OK done\r\n")
			}
			_ = w.Flush()
		}
	}()

	ic := &imapConn{
		conn:    clientConn,
		r:       bufio.NewReader(clientConn),
		timeout: 2 * time.Second,
	}
	if _, err := ic.r.ReadString('\n'); err != nil {
		t.Fatalf("greeting: %v", err)
	}

	got, err := ic.ConversationUIDFlags(context.Background(), "INBOX", []uint32{10, 12})
	if err != nil {
		t.Fatalf("ConversationUIDFlags: %v", err)
	}
	want := map[uint32][]string{
		10: {`\Seen`, `\Flagged`},
		12: {},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}

	empty, err := ic.ConversationUIDFlags(context.Background(), "INBOX", nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty ConversationUIDFlags = (%#v, %v)", empty, err)
	}
}
