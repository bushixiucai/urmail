package webmail

import (
	"cmp"
	"context"
	"io"
	"slices"
	"strconv"
	"strings"
)

// MaxSortScan bounds the full-summary scan used for client-side threading.
const MaxSortScan = 2000

// uidSort runs UID SORT when the server advertises SORT and returns the
// ordered UID sequence.
func (c *imapConn) uidSort(ctx context.Context, criteria, key string) (_ []uint32, resultErr error) {
	defer func() { c.finishIMAPError(ctx, resultErr) }()
	finish := c.guardIO(ctx)
	defer finish()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tag := c.nextTag()
	if criteria == "" {
		criteria = "ALL"
	}
	// criteria originates from BuildSearchCriteria (quoted literals only).
	if _, err := io.WriteString(c.conn, tag+" UID SORT ("+key+") UTF-8 "+criteria+"\r\n"); err != nil {
		return nil, err
	}
	var uids []uint32
	for {
		line, err := c.readLogicalLine()
		if err != nil {
			return nil, err
		}
		if line == "* SORT" || strings.HasPrefix(line, "* SORT ") {
			if uids == nil {
				uids = []uint32{}
			}
			for _, f := range strings.Fields(strings.TrimPrefix(line, "* SORT")) {
				if n, err := parseUIDField(f); err == nil {
					uids = append(uids, n)
				}
			}
			continue
		}
		if strings.HasPrefix(line, tag+" OK") {
			return uids, nil
		}
		if strings.HasPrefix(line, tag+" ") {
			return nil, imapCommandRejected(line)
		}
	}
}

// sortMatchingUIDs retains one compact key per match. This keeps old UIDs
// reachable when SORT is unavailable without fetching bodies or reference chains.
func (c *imapConn) sortMatchingUIDs(ctx context.Context, uids []uint32, key string, desc bool) ([]uint32, error) {
	type entry struct {
		uid    uint32
		number int64
		text   string
	}
	fields := "UID ENVELOPE"
	switch key {
	case "arrival":
		fields = "UID INTERNALDATE"
	case "size":
		fields = "UID RFC822.SIZE"
	}
	entries := make([]entry, 0, len(uids))
	for batch := range slices.Chunk(uids, 256) {
		msgs, err := c.uidFetchSummaryFields(ctx, batch, fields)
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			v := entry{uid: m.UID}
			switch key {
			case "size":
				v.number = m.Size
			case "subject":
				v.text = strings.ToLower(m.Subject)
			case "from":
				v.text = strings.ToLower(firstFrom(m))
			default:
				if m.InternalDate != nil {
					v.number = m.InternalDate.Unix()
				}
			}
			entries = append(entries, v)
		}
	}
	slices.SortFunc(entries, func(a, b entry) int {
		order := cmp.Or(cmp.Compare(a.number, b.number), cmp.Compare(a.text, b.text), cmp.Compare(a.uid, b.uid))
		if desc {
			return -order
		}
		return order
	})
	ordered := uids[:0]
	for _, v := range entries {
		ordered = append(ordered, v.uid)
	}
	return ordered, nil
}

// imapCommandRejected means a command completed with a tagged error and the
// connection remains synchronized.
type imapCommandRejected string

func (e imapCommandRejected) Error() string { return string(e) }

// uidThread runs UID THREAD REFERENCES when the server advertises
// THREAD=REFERENCES and returns uid -> thread root plus the number of
// members in each thread. The server reports every member of a thread, so
// the counts are folder-wide and not limited to the loaded page.
func (c *imapConn) uidThread(ctx context.Context, criteria string) (_ map[uint32]uint32, _ map[uint32]int, resultErr error) {
	defer func() { c.finishIMAPError(ctx, resultErr) }()
	finish := c.guardIO(ctx)
	defer finish()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	tag := c.nextTag()
	if criteria == "" {
		criteria = "ALL"
	}
	if _, err := io.WriteString(c.conn, tag+" UID THREAD REFERENCES UTF-8 "+criteria+"\r\n"); err != nil {
		return nil, nil, err
	}
	var lines []string
	for {
		line, err := c.readLogicalLine()
		if err != nil {
			return nil, nil, err
		}
		if strings.HasPrefix(line, "* THREAD") {
			lines = append(lines, strings.TrimSpace(strings.TrimPrefix(line, "* THREAD")))
			continue
		}
		if strings.HasPrefix(line, tag+" OK") {
			return parseThreadRoots(strings.Join(lines, " "))
		}
		if strings.HasPrefix(line, tag+" ") {
			return nil, nil, imapCommandRejected(line)
		}
	}
}

func parseUIDField(s string) (uint32, error) {
	n, err := strconv.ParseUint(strings.TrimSpace(s), 10, 32)
	return uint32(n), err
}
