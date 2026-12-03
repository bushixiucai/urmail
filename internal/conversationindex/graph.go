// Package conversationindex maintains mailbox-scoped, header-only conversation projections.
package conversationindex

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"

	storepg "github.com/bushixiucai/urmail/internal/store/generated/postgres"
)

// Header identifiers are case-sensitive on the left and DNS-insensitive on
// the right. Arbitrary subject text, addresses and timestamps are never edges.
const (
	maxReplyHeaderBytes = 64 << 10
	maxReplyIDs         = 128
	atom                = "[A-Za-z0-9!#$%&'*+/=?^_`{|}~-]+"
	dotAtom             = atom + "(?:\\." + atom + ")*"
	// Obsolete quoted local parts are permitted as reference IDs (RFC 5256).
	quoted        = `"(?:[\x20-\x21\x23-\x5b\x5d-\x7e]|\\[\x20-\x7e])*"`
	domainLiteral = `\[[\x21-\x5a\x5e-\x7e]+\]`
)

var messageIDPattern = regexp.MustCompile("^<(" + dotAtom + "|" + quoted + ")@(" + dotAtom + "|" + domainLiteral + ")>")

func headerIDs(value string) []string {
	ids := []string{}
	if len(value) > maxReplyHeaderBytes {
		return ids
	}
	// Angle-bracket text inside RFC comments and quoted display phrases
	// is not a message identifier. Skip those lexical regions first, including
	// nested comments and escaped parentheses or quotation marks.
	seen := map[string]bool{}
	depth, count := 0, 0
	quotedText := false
	for i := 0; i < len(value); i++ {
		c := value[i]
		if depth > 0 || quotedText {
			switch {
			case c == '\\':
				i++
			case depth > 0 && c == '(':
				depth++
			case depth > 0 && c == ')':
				depth--
			case depth == 0 && c == '"':
				quotedText = false
			}
			continue
		}
		switch c {
		case '(':
			depth++
			continue
		case '"':
			quotedText = true
			continue
		case '<':
		default:
			continue
		}
		// RFC 5322 limits a header line to 998 characters. Bound each
		// candidate as well as the entire field before matching.
		limit := min(len(value), i+998)
		match := messageIDPattern.FindStringSubmatch(value[i:limit])
		if match == nil {
			// An inner angle bracket of a malformed token cannot prove an edge.
			end := strings.IndexByte(value[i:], '>')
			if end < 0 {
				break
			}
			i += end
			continue
		}
		i += len(match[0]) - 1
		count++
		if count > maxReplyIDs {
			return []string{}
		}
		left := match[1]
		if strings.HasPrefix(left, `"`) {
			var dest strings.Builder
			for i := 1; i < len(left)-1; i++ {
				if left[i] == '\\' {
					i++
				}
				dest.WriteByte(left[i])
			}
			left = dest.String()
		}
		if left == "" {
			continue
		}
		key := left + "@" + strings.ToLower(match[2])
		if !seen[key] {
			ids = append(ids, key)
			seen[key] = true
		}
	}
	return ids
}

func replyIDs(references, inReplyTo string) []string {
	if ids := headerIDs(references); len(ids) > 0 {
		return ids
	}
	// RFC 5256 uses the first valid ID when older mail only supplies In-Reply-To.
	if ids := headerIDs(inReplyTo); len(ids) > 0 {
		return ids[:1]
	}
	return []string{}
}

type groupUpdate struct {
	changedExisting bool
	oldGroup        string
	Folder          string `json:"folder"`
	UID             int64  `json:"uid"`
	GroupID         string `json:"group_id"`
}

func assignGroups(rows []storepg.ConversationEdgesRow) []groupUpdate {
	parent := map[string]string{}
	child := map[string]bool{}
	find := func(x string) string {
		if _, ok := parent[x]; !ok {
			parent[x] = x
		}
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	// Duplicate Message-IDs occur on independent deliveries. Only an unambiguous
	// source may stand in for a referenced ancestor; duplicates stay physical
	// nodes unless their own reply headers establish a relationship.
	owners := map[string]int{}
	for _, r := range rows {
		if r.MessageID != "" {
			owners[r.MessageID]++
		}
	}
	keys := make([]string, len(rows))
	for i, r := range rows {
		// Coordinate-only nodes stay distinct even when two identical alerts land together.
		key := fmt.Sprintf("uid:%q:%d:%d", r.Folder, r.UidValidity, r.Uid)
		if r.MessageID != "" && owners[r.MessageID] == 1 {
			key = "mid:" + r.MessageID
		}
		keys[i] = key
		root := find(key)
		for n, id := range r.ReplyIds {
			ref := "mid:" + id
			if id == r.MessageID || owners[id] > 1 {
				continue
			}
			if n > 0 {
				child[ref] = true
			}
			child[key] = true
			other := find(ref)
			if other != root {
				parent[other] = root
			}
		}
	}
	// A new reply leaves the existing ancestor's ID intact. Multiple possible
	// ancestors (including cyclic references) use a deterministic lexical tie-break.
	anchors := map[string]string{}
	for key := range parent {
		root := find(key)
		old, ok := anchors[root]
		if !ok || (child[old] && !child[key]) || (child[old] == child[key] && key < old) {
			anchors[root] = key
		}
	}
	updates := []groupUpdate{}
	for i, r := range rows {
		digest := sha256.Sum256([]byte(anchors[find(keys[i])]))
		group := hex.EncodeToString(digest[:])
		if group != r.ConversationID {
			updates = append(updates, groupUpdate{Folder: r.Folder, UID: r.Uid, GroupID: group, oldGroup: r.ConversationID, changedExisting: r.ConversationID != ""})
		}
	}
	return updates
}
