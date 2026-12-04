package webmail

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// ConversationStamp identifies the exact mailbox state used by a projection.
// Even flag-only changes advance HIGHESTMODSEQ on Dovecot.
type ConversationStamp struct {
	Validity, Next, Count, Modseq int64
}

// ConversationSource verifies published generations and fetches exact visible summaries.
type ConversationSource interface {
	SelectionReader
	ConversationStamp(context.Context, string) (ConversationStamp, error)
	ConversationSummaries(context.Context, string, uint32, []uint32, bool) ([]MessageSummary, error)
}

// ConversationFlagReader fetches authoritative per-UID IMAP flags after inline flag updates.
type ConversationFlagReader interface {
	ConversationUIDFlags(context.Context, string, []uint32) (map[uint32][]string, error)
}

// ErrConversationChanged reports an unverified or replaced projection source.
var ErrConversationChanged = errors.New("conversation mailbox changed")

// ErrConversationFolderUnavailable indicates an explicit IMAP ACL denial or
// vanished mailbox. Cached rows from that scope must be cleared immediately.
var ErrConversationFolderUnavailable = errors.New("conversation folder inaccessible")

func (c *imapConn) ConversationStamp(ctx context.Context, folder string) (_ ConversationStamp, resultErr error) {
	defer func() { c.finishIMAPError(ctx, resultErr) }()
	finish := c.guardIO(ctx)
	defer finish()
	wire := encodeMailboxWire(folder)
	tag := c.nextTag()
	if _, err := io.WriteString(c.conn, tag+" STATUS "+quoteIMAP(wire)+" (UIDVALIDITY UIDNEXT MESSAGES HIGHESTMODSEQ)\r\n"); err != nil {
		return ConversationStamp{}, err
	}
	var stamp *ConversationStamp
	for {
		line, err := c.readLogicalLine()
		if err != nil {
			return ConversationStamp{}, err
		}
		switch {
		case strings.HasPrefix(line, "* STATUS "):
			name, rest, ok := readIMAPString(strings.TrimPrefix(line, "* STATUS "))
			if !ok || stamp != nil || name != wire && (!strings.EqualFold(name, "INBOX") || !strings.EqualFold(wire, "INBOX")) {
				return ConversationStamp{}, ErrConversationChanged
			}
			rest = strings.TrimSpace(rest)
			if len(rest) < 2 || rest[0] != '(' || rest[len(rest)-1] != ')' {
				return ConversationStamp{}, ErrConversationChanged
			}
			fields := strings.Fields(rest[1 : len(rest)-1])
			if len(fields) != 8 {
				return ConversationStamp{}, ErrConversationChanged
			}
			n := map[string]int64{}
			for i := 0; i < len(fields); i += 2 {
				value, e := strconv.ParseInt(fields[i+1], 10, 64)
				if e != nil || value < 0 {
					return ConversationStamp{}, ErrConversationChanged
				}
				n[strings.ToUpper(fields[i])] = value
			}
			count, ok := n["MESSAGES"]
			if !ok || n["UIDVALIDITY"] < 1 || n["UIDNEXT"] < 1 || n["HIGHESTMODSEQ"] < 1 {
				return ConversationStamp{}, ErrConversationChanged
			}
			stamp = &ConversationStamp{n["UIDVALIDITY"], n["UIDNEXT"], count, n["HIGHESTMODSEQ"]}
		case strings.HasPrefix(line, tag+" OK"):
			if stamp == nil {
				return ConversationStamp{}, ErrConversationChanged
			}
			return *stamp, nil
		case strings.HasPrefix(line, tag+" "):
			failure := strings.ToUpper(line)
			if strings.Contains(failure, "[NONEXISTENT]") || strings.Contains(failure, "[NOPERM]") {
				return ConversationStamp{}, ErrConversationFolderUnavailable
			}
			return ConversationStamp{}, imapCommandRejected(line)
		}
	}
}

func (c *imapConn) ConversationSummaries(ctx context.Context, folder string, validity uint32, uids []uint32, preview bool) ([]MessageSummary, error) {
	if len(uids) == 0 {
		return []MessageSummary{}, nil
	}
	actual, err := c.FolderUIDValidity(ctx, folder)
	if err != nil {
		return nil, err
	}
	if actual != validity || validity == 0 || len(uids) > 50 {
		return nil, ErrConversationChanged
	}
	rows, err := c.uidFetchSummaries(ctx, uids)
	if err != nil {
		return nil, err
	}
	if len(rows) != len(uids) {
		return nil, ErrConversationChanged
	}
	for i := range rows {
		for _, flag := range rows[i].Flags {
			if strings.EqualFold(flag, `\Deleted`) {
				return nil, ErrConversationChanged
			}
		}
		rows[i].UIDValidity = validity
	}
	if preview {
		err = c.attachPreviews(ctx, rows)
	}
	return rows, err
}

// ConversationUIDFlags fetches the current IMAP FLAGS for each specified UID in folder.
func (c *imapConn) ConversationUIDFlags(ctx context.Context, folder string, uids []uint32) (_ map[uint32][]string, resultErr error) {
	if len(uids) == 0 {
		return map[uint32][]string{}, nil
	}
	if _, err := c.selectMailbox(ctx, folder, true); err != nil {
		return nil, err
	}
	defer func() { c.finishIMAPError(ctx, resultErr) }()
	finish := c.guardIO(ctx)
	defer finish()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tag := c.nextTag()
	cmd := fmt.Sprintf("%s UID FETCH %s (UID FLAGS)\r\n", tag, formatUIDSet(uids))
	if _, err := io.WriteString(c.conn, cmd); err != nil {
		return nil, err
	}
	byUID := make(map[uint32][]string, len(uids))
	for {
		line, err := c.readLogicalLine()
		if err != nil {
			return nil, err
		}
		if attrsPayload, ok := extractFetchPayload(line); ok {
			attrs := parseFetchAttrs(attrsPayload)
			uid, uidErr := parseUID(attrs["UID"])
			if uidErr == nil {
				flags := parseFlags(attrs["FLAGS"])
				if flags == nil {
					flags = []string{}
				}
				byUID[uid] = flags
			}
			continue
		}
		if strings.HasPrefix(line, tag+" OK") {
			break
		}
		if strings.HasPrefix(line, tag+" ") {
			return nil, imapCommandRejected(line)
		}
	}
	return byUID, nil
}
