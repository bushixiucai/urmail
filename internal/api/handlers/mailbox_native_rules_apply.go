package handlers

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/sieve"
	"github.com/bushixiucai/urmail/internal/webmail"
)

const applyExistingMaxMessages = 500

func matchConditionAgainstSummary(cond sieve.RuleCondition, msg webmail.MessageSummary, body []string) bool {
	val := strings.ToLower(strings.TrimSpace(cond.Value))
	header := strings.ToLower(strings.TrimSpace(cond.Header))
	match := strings.ToLower(strings.TrimSpace(cond.Match))

	if header == "always" {
		return true
	}
	if header == "has_attachment" {
		want := val == "" || val == "true" || val == "1" || val == "yes"
		return msg.HasAttachments == (want != (match == "is_not"))
	}
	if header == "size" {
		limit, err := strconv.ParseInt(val, 10, 64)
		if err != nil || limit < 0 {
			return false
		}
		if match == "under" {
			return msg.Size < limit
		}
		return msg.Size > limit
	}

	var candidates []string
	switch header {
	case "from":
		for _, a := range msg.From {
			candidates = append(candidates, strings.ToLower(a.Email), strings.ToLower(a.Name))
		}
	case "to":
		for _, a := range msg.To {
			candidates = append(candidates, strings.ToLower(a.Email), strings.ToLower(a.Name))
		}
	case "cc":
		for _, a := range msg.Cc {
			candidates = append(candidates, strings.ToLower(a.Email), strings.ToLower(a.Name))
		}
	case "subject":
		candidates = append(candidates, strings.ToLower(msg.Subject))
	case "body":
		for _, part := range body {
			candidates = append(candidates, strings.ToLower(part))
		}
	case "subaddress":
		for _, a := range msg.To {
			if _, rest, ok := strings.Cut(strings.ToLower(a.Email), "+"); ok {
				if tag, _, ok2 := strings.Cut(rest, "@"); ok2 {
					candidates = append(candidates, tag)
				}
			}
		}
	}

	matched := false
	for _, c := range candidates {
		switch match {
		case "is", "is_not":
			if c == val {
				matched = true
			}
		case "matches":
			matched = matched || sieveWildcardMatch(c, val)
		case "contains", "not_contains":
			if strings.Contains(c, val) {
				matched = true
			}
		}
	}
	if match == "not_contains" || match == "is_not" {
		return !matched
	}
	return matched
}

func sieveWildcardMatch(value, pattern string) bool {
	var expr strings.Builder
	expr.WriteString("(?s)^")
	escaped := false
	for _, ch := range pattern {
		switch {
		case escaped:
			expr.WriteString(regexp.QuoteMeta(string(ch)))
			escaped = false
		case ch == '\\':
			escaped = true
		case ch == '*':
			expr.WriteString(".*")
		case ch == '?':
			expr.WriteString(".")
		default:
			expr.WriteString(regexp.QuoteMeta(string(ch)))
		}
	}
	if escaped {
		expr.WriteString(`\\`)
	}
	expr.WriteString("$")
	matched, _ := regexp.MatchString(expr.String(), value)
	return matched
}

func matchRuleAgainstSummary(rule sieve.Rule, msg webmail.MessageSummary, body []string) bool {
	if rule.Disabled {
		return false
	}
	conds := rule.Conditions
	if len(conds) == 0 && rule.Header != "" {
		conds = []sieve.RuleCondition{{Header: rule.Header, Match: rule.Match, Value: rule.Value}}
	}
	if len(conds) == 0 {
		return false
	}
	if strings.ToLower(rule.MatchType) == "any" {
		for _, c := range conds {
			if matchConditionAgainstSummary(c, msg, body) {
				return true
			}
		}
		return false
	}
	for _, c := range conds {
		if !matchConditionAgainstSummary(c, msg, body) {
			return false
		}
	}
	return true
}

// ApplyExistingRules evaluates active filter rules against up to 500 newest INBOX messages
// and applies safe IMAP actions (fileinto, mark_read, star, labels) without forwarding or vacation.
func (h *MailboxNativeHandler) ApplyExistingRules(c *gin.Context) {
	session, ok := h.rulesReady(c)
	if !ok {
		return
	}
	script, mode, err := h.Rules.Sieve(c.Request.Context(), session.TenantID, session.MailboxID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if mode != "managed" || strings.TrimSpace(script) == "" {
		c.JSON(http.StatusOK, gin.H{"scanned": 0, "matched": 0, "moved": 0, "flagged": 0})
		return
	}
	parsed, decErr := sieve.Decode(script)
	if decErr != nil || len(parsed.Rules) == 0 {
		c.JSON(http.StatusOK, gin.H{"scanned": 0, "matched": 0, "moved": 0, "flagged": 0})
		return
	}

	client, _, ok := h.dialIMAP(c)
	if !ok {
		return
	}
	defer func() { _ = client.Close() }()

	listRes, err := client.ListMessages(c.Request.Context(), "INBOX", webmail.ListOpts{
		Limit:    webmail.MaxPageSize,
		SortBy:   "date",
		SortDesc: true,
	})
	if err != nil {
		authError(c, http.StatusBadGateway, "IMAP_UNAVAILABLE")
		return
	}
	uidValidity := listRes.UIDValidity
	all := append([]webmail.MessageSummary{}, listRes.Messages...)
	for len(all) < applyExistingMaxMessages && listRes.NextCursor > 0 {
		nextRes, nextErr := client.ListMessages(c.Request.Context(), "INBOX", webmail.ListOpts{
			Limit:     webmail.MaxPageSize,
			CursorUID: listRes.NextCursor,
			SortBy:    "date",
			SortDesc:  true,
		})
		if nextErr != nil || nextRes.UIDValidity != uidValidity {
			authError(c, http.StatusBadGateway, "IMAP_UNAVAILABLE")
			return
		}
		if len(nextRes.Messages) == 0 {
			break
		}
		all = append(all, nextRes.Messages...)
		listRes = nextRes
	}
	if len(all) > applyExistingMaxMessages {
		all = all[:applyExistingMaxMessages]
	}

	needsBody := false
	for _, rule := range parsed.Rules {
		if rule.Disabled {
			continue
		}
		needsBody = needsBody || rule.Header == "body"
		for _, cond := range rule.Conditions {
			needsBody = needsBody || cond.Header == "body"
		}
	}
	bodies := make(map[uint32][]string)
	if needsBody {
		for _, msg := range all {
			detail, err := client.GetMessage(c.Request.Context(), "INBOX", msg.UID)
			if err != nil || detail.UIDValidity != uidValidity {
				authError(c, http.StatusBadGateway, "IMAP_UNAVAILABLE")
				return
			}
			for _, part := range []string{detail.Text, detail.HTML} {
				if part != "" {
					bodies[msg.UID] = append(bodies[msg.UID], part)
				}
			}
		}
	}

	matched, moved, flagged := 0, 0, 0
	for _, msg := range all {
		var addFlags []string
		destFolder := ""
		msgMatched := false
		for _, rule := range parsed.Rules {
			if rule.Action == "discard" || !matchRuleAgainstSummary(rule, msg, bodies[msg.UID]) {
				continue
			}
			msgMatched = true
			if rule.MarkRead {
				addFlags = append(addFlags, "\\Seen")
			}
			if rule.Star {
				addFlags = append(addFlags, "\\Flagged")
			}
			addFlags = append(addFlags, rule.Labels...)
			if rule.Action == "fileinto" && rule.Folder != "" && destFolder == "" {
				destFolder = rule.Folder
			}
			if !rule.Continue {
				break
			}
		}
		if !msgMatched {
			continue
		}
		matched++
		if len(addFlags) > 0 {
			if err := client.SetFlags(c.Request.Context(), "INBOX", []uint32{msg.UID}, addFlags, nil); err == nil {
				flagged++
			}
		}
		if destFolder != "" && !strings.EqualFold(destFolder, "INBOX") {
			if _, err := client.MoveMessages(c.Request.Context(), "INBOX", []uint32{msg.UID}, destFolder); err == nil {
				moved++
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"scanned": len(all),
		"matched": matched,
		"moved":   moved,
		"flagged": flagged,
	})
}
