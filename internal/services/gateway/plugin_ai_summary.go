package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/platform/problem"
	"github.com/bushixiucai/urmail/internal/services/workspace/aitask"
)

// A plugin with summary-only access may receive the default summary. It must
// never receive source text, supplemental prompts or members' custom versions.
func (h *pluginHostHandler) summarizeMessage(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	mailbox, err := parsePositiveInt64(c.Param("id"))
	if err != nil {
		problem.Write(c, problem.BadRequest("INVALID_MAILBOX_ID", "Bad Request", "invalid mailbox id"))
		return
	}
	uid, err := parsePositiveInt64(c.Param("uid"))
	if err != nil || uid > math.MaxUint32 {
		problem.Write(c, problem.BadRequest("INVALID_UID", "Bad Request", "invalid uid"))
		return
	}
	if !h.authorizeMailboxOperation(c, ident, mailbox, "mail:read", ContentPolicySummary) {
		return
	}
	if h.deps.AI == nil {
		problem.Write(c, problem.New(503, "AI_UNAVAILABLE", "Service Unavailable", "summary provider unavailable"))
		return
	}
	var req PluginSummarizeRequest
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if c.Request.ContentLength != 0 && c.ShouldBindJSON(&req) != nil {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "invalid summary request"))
		return
	}
	if req.Folder == "" {
		req.Folder = c.DefaultQuery("folder", "INBOX")
	}
	if len(req.Folder) > 1024 || strings.ContainsAny(req.Folder, "\x00\r\n") || req.MaxWords < 0 || req.MaxWords > 4096 || len(req.Language) > 64 {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "invalid summary request"))
		return
	}
	result, err := h.deps.AI.SummarizeMessage(c.Request.Context(), mailbox, uid, req)
	if err != nil {
		status, code := 503, "AI_UNAVAILABLE"
		switch {
		case errors.Is(err, aitask.ErrConsent):
			status, code = 403, "AI_CLOUD_CONSENT_REQUIRED"
		case errors.Is(err, aitask.ErrDenied):
			status, code = 403, "FORBIDDEN"
		case errors.Is(err, aitask.ErrInvalid):
			status, code = 400, "INVALID_REQUEST"
		case errors.Is(err, aitask.ErrDeleted), errors.Is(err, aitask.ErrReadOnly):
			status, code = 404, "NOT_FOUND"
		case errors.Is(err, aitask.ErrBudget):
			status, code = 429, "AI_QUOTA_EXCEEDED"
		}
		problem.Write(c, problem.New(status, code, http.StatusText(status), "summary unavailable"))
		return
	}
	status := http.StatusOK
	if result.Status == "reserved" || result.Status == "uncertain" {
		status = http.StatusAccepted
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(status, result)
}

type mailSummaryService struct {
	mail  PluginMailProxy
	tasks *aitask.Service
}

func (s *mailSummaryService) SummarizeMessage(ctx context.Context, mailboxID, uid int64, req PluginSummarizeRequest) (PluginSummarizeResult, error) {
	var out PluginSummarizeResult
	if uid < 1 || uid > math.MaxUint32 {
		return out, aitask.ErrInvalid
	}
	msg, err := s.mail.GetMessage(ctx, mailboxID, uid, PluginGetMessageOpts{Folder: req.Folder, MarkSeen: "0", LoadImages: "0"})
	if err != nil {
		return out, err
	}
	if msg.TenantID <= 0 || msg.MailboxID != mailboxID || msg.UID != uid || msg.UIDValidity == 0 || msg.Folder == "" || (req.UIDValidity != 0 && req.UIDValidity != msg.UIDValidity) {
		return out, aitask.ErrDeleted
	}
	who := aitask.Owner{TenantID: msg.TenantID, MailboxID: mailboxID}
	key := aitask.NativeMessage(msg.Folder, uint32(uid), msg.UIDValidity)
	rows, err := s.tasks.Summaries(ctx, who, key)
	if err != nil {
		return out, err
	}
	var raw json.RawMessage
	for _, r := range rows {
		if r.IsDefault {
			out.OperationID = r.OperationID
			out.Status = "completed"
			raw = r.Result
			break
		}
	}
	if len(raw) == 0 {
		if req.ReadOnly {
			return out, aitask.ErrReadOnly
		}
		body := msg.TextBody
		if body == "" {
			body = msg.HTMLBody
		}
		from := msg.From
		if len(msg.FromAddresses) > 0 {
			from = msg.FromAddresses[0].Email
		}
		result, err := s.tasks.Run(ctx, aitask.RunRequest{Owner: who, Task: aitask.Summary, Message: &key, Input: aitask.Input{Body: body, Subject: msg.Subject, From: from}})
		if err != nil && result.Status != "uncertain" {
			return out, err
		}
		out.Status, out.OperationID = result.Status, result.OperationID
		raw = result.Result
	}
	if len(raw) > 0 {
		var data struct {
			Bullets  []string `json:"bullets"`
			Language string   `json:"language"`
		}
		if json.Unmarshal(raw, &data) != nil {
			return out, aitask.ErrProvider
		}
		out.Language = data.Language
		out.Summary = strings.Join(data.Bullets, "\n")
		if req.MaxWords > 0 {
			words := strings.Fields(out.Summary)
			if len(words) > req.MaxWords {
				out.Summary = strings.Join(words[:req.MaxWords], " ") + "…"
			}
		}
		out.SummaryText = out.Summary
	}
	return out, nil
}
