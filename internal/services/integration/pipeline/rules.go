package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// 规则条件 / 动作的内建类型。内建类型也可以出现在应用规则里，但只含内建类型的规则仍走 Sieve（不在此处）。
const (
	CondFromContains    = "from_contains"
	CondToContains      = "to_contains"
	CondSubjectContains = "subject_contains"
	CondHasAttachment   = "has_attachment"

	ActMarkRead = "mark_read"
	ActStar     = "star"
	ActLabel    = "label"
	ActMove     = "move"

	ExtKindCondition = "condition"
	ExtKindAction    = "action"

	// MaxPluginConditionsPerMessage 限制一封邮件上同步调用应用条件的总次数（防止规则放大成 DoS）。
	MaxPluginConditionsPerMessage = 16
)

// RuleItem 是规则里的一个条件或动作。
type RuleItem struct {
	Type   string          `json:"type"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Rule 是成员的一条应用规则。
type Rule struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Enabled    bool       `json:"enabled"`
	Match      string     `json:"match"`
	Conditions []RuleItem `json:"conditions"`
	Actions    []RuleItem `json:"actions"`
	Position   int        `json:"position"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

// Extension 是应用提供、对某个邮箱可用的规则条件 / 动作；控制台据 ParamsSchema 渲染参数表单。
type Extension struct {
	Type           string          `json:"type"`
	Kind           string          `json:"kind"`
	AppID          string          `json:"app_id"`
	ID             string          `json:"id"`
	LabelKey       string          `json:"label_key"`
	DescriptionKey string          `json:"description_key,omitempty"`
	ParamsSchema   json.RawMessage `json:"params_schema,omitempty"`
}

var (
	ruleTypePattern = regexp.MustCompile(`^plugin\.([a-z0-9][a-z0-9.-]{1,60})\.([a-z][a-z0-9_]{0,39})$`)
	labelPattern    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
)

// RuleType 组合命名空间类型名 plugin.<app_id>.<name>。
func RuleType(appID, id string) string { return plugingo.RuleTypePrefix + appID + "." + id }

// ParseRuleType 拆分 plugin.<app_id>.<name>；不是应用类型时 ok=false。
func ParseRuleType(t string) (appID, id string, ok bool) {
	m := ruleTypePattern.FindStringSubmatch(t)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// Extensions 返回对 (tenant, mailbox) 可用的全部应用规则条件 / 动作。每个应用都按当前状态完整复核授权。
func (s *Service) Extensions(ctx context.Context, tenantID, mailboxID int64) ([]Extension, error) {
	apps, err := s.Settings.ListWithStage(ctx, StageRuleExt)
	if err != nil {
		return nil, err
	}
	var out []Extension
	for _, st := range apps {
		g, err := s.Auth.App(ctx, st.PluginID, StageRuleExt)
		if err != nil {
			continue
		}
		if s.Auth.Mailbox(ctx, g, tenantID, mailboxID) != nil {
			continue
		}
		for _, kind := range []struct{ contract, kind string }{
			{plugingo.ProviderRuleCondition, ExtKindCondition}, {plugingo.ProviderRuleAction, ExtKindAction},
		} {
			for id, raw := range Declarations(g.Record.Manifest, kind.contract) {
				var d struct {
					LabelKey       string          `json:"label_key"`
					DescriptionKey string          `json:"description_key"`
					ParamsSchema   json.RawMessage `json:"params_schema"`
				}
				if json.Unmarshal(raw, &d) != nil {
					continue
				}
				out = append(out, Extension{
					Type: RuleType(g.Record.ID, id), Kind: kind.kind, AppID: g.Record.ID, ID: id,
					LabelKey: d.LabelKey, DescriptionKey: d.DescriptionKey, ParamsSchema: d.ParamsSchema,
				})
			}
		}
	}
	slices.SortFunc(out, func(a, b Extension) int { return strings.Compare(a.Type, b.Type) })
	return out, nil
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

func paramValue(raw json.RawMessage) (string, error) {
	var p struct {
		Value string `json:"value"`
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", nil
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	return p.Value, nil
}

// ValidateRule 校验并规范化一条规则。ext 是对该邮箱可用的应用扩展（Extensions 的结果）。
func ValidateRule(r Rule, ext []Extension) (Rule, error) {
	byType := make(map[string]Extension, len(ext))
	for _, e := range ext {
		byType[e.Kind+":"+e.Type] = e
	}
	r.Name = strings.TrimSpace(r.Name)
	if n := utf8.RuneCountInString(r.Name); n < 1 || n > 100 {
		return Rule{}, invalid("name must be 1-100 characters")
	}
	if r.Match == "" {
		r.Match = "all"
	}
	if r.Match != "all" && r.Match != "any" {
		return Rule{}, invalid("match must be all or any")
	}
	if len(r.Conditions) > MaxConditionsPerRule {
		return Rule{}, invalid("a rule has at most %d conditions", MaxConditionsPerRule)
	}
	if len(r.Actions) < 1 || len(r.Actions) > MaxActionsPerRule {
		return Rule{}, invalid("a rule needs 1-%d actions", MaxActionsPerRule)
	}
	plugins := 0
	conds := make([]RuleItem, 0, len(r.Conditions))
	for i, c := range r.Conditions {
		item, isPlugin, err := validateItem(c, ExtKindCondition, byType)
		if err != nil {
			return Rule{}, fmt.Errorf("conditions[%d]: %w", i, err)
		}
		if isPlugin {
			plugins++
		}
		conds = append(conds, item)
	}
	acts := make([]RuleItem, 0, len(r.Actions))
	for i, a := range r.Actions {
		item, isPlugin, err := validateItem(a, ExtKindAction, byType)
		if err != nil {
			return Rule{}, fmt.Errorf("actions[%d]: %w", i, err)
		}
		if isPlugin {
			plugins++
		}
		acts = append(acts, item)
	}
	if plugins == 0 {
		return Rule{}, invalid("a rule must use at least one app condition or action; plain rules belong to the standard rules")
	}
	r.Conditions, r.Actions = conds, acts
	return r, nil
}

func validateItem(it RuleItem, kind string, ext map[string]Extension) (RuleItem, bool, error) {
	it.Type = strings.TrimSpace(it.Type)
	if len(it.Params) > MaxParamsBytes {
		return it, false, invalid("params exceed %d bytes", MaxParamsBytes)
	}
	trimmed := bytes.TrimSpace(it.Params)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		trimmed = nil
	}
	it.Params = trimmed
	if trimmed != nil && trimmed[0] != '{' {
		return it, false, invalid("params must be a JSON object")
	}
	if strings.HasPrefix(it.Type, plugingo.RuleTypePrefix) {
		if _, _, ok := ParseRuleType(it.Type); !ok {
			return it, true, invalid("invalid app type %q", it.Type)
		}
		e, ok := ext[kind+":"+it.Type]
		if !ok {
			return it, true, invalid("app %s %q is not available for this mailbox", kind, it.Type)
		}
		params := it.Params
		if params == nil {
			params = json.RawMessage(`{}`)
		}
		if len(bytes.TrimSpace(e.ParamsSchema)) > 0 {
			if err := contracts.ValidateAgainstSchema(e.ParamsSchema, params); err != nil {
				return it, true, invalid("params do not satisfy the app's schema")
			}
		}
		return it, true, nil
	}
	value, err := paramValue(it.Params)
	if err != nil {
		return it, false, invalid("params must be {\"value\": string}")
	}
	switch it.Type {
	case CondFromContains, CondToContains, CondSubjectContains:
		if kind != ExtKindCondition || value == "" || len(value) > 200 {
			return it, false, invalid("%s needs a value of 1-200 characters", it.Type)
		}
	case CondHasAttachment:
		if kind != ExtKindCondition {
			return it, false, invalid("unknown action %q", it.Type)
		}
		it.Params = nil
	case ActMarkRead, ActStar:
		if kind != ExtKindAction {
			return it, false, invalid("unknown condition %q", it.Type)
		}
		it.Params = nil
	case ActLabel:
		if kind != ExtKindAction || !labelPattern.MatchString(value) {
			return it, false, invalid("label needs a value matching %s", labelPattern)
		}
	case ActMove:
		if kind != ExtKindAction || strings.TrimSpace(value) == "" || len(value) > 128 || strings.ContainsAny(value, "\x00\r\n") {
			return it, false, invalid("move needs a folder name")
		}
	default:
		return it, false, invalid("unknown %s type %q", kind, it.Type)
	}
	return it, false, nil
}

// RuleStore 持久化成员的应用规则（租户 RLS）。
type RuleStore struct{ S *Service }

const ruleCols = `id, name, enabled, match_mode, conditions, actions, position, created_at, updated_at`

func scanRule(row pgx.Row) (Rule, error) {
	var (
		r          Rule
		cond, acts []byte
	)
	if err := row.Scan(&r.ID, &r.Name, &r.Enabled, &r.Match, &cond, &acts, &r.Position, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return Rule{}, err
	}
	if err := json.Unmarshal(cond, &r.Conditions); err != nil {
		return Rule{}, err
	}
	if err := json.Unmarshal(acts, &r.Actions); err != nil {
		return Rule{}, err
	}
	if r.Conditions == nil {
		r.Conditions = []RuleItem{}
	}
	return r, nil
}

// List 返回邮箱的全部应用规则（按顺序）。
func (rs RuleStore) List(ctx context.Context, tenantID, mailboxID int64) ([]Rule, error) {
	var out []Rule
	err := tenantTx(ctx, rs.S.Pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+ruleCols+` FROM integration.pipeline_rules
			WHERE tenant_id=$1 AND mailbox_id=$2 ORDER BY position, id`, tenantID, mailboxID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanRule(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if out == nil {
		out = []Rule{}
	}
	return out, err
}

// Save 创建（r.ID == 0）或更新规则。规则必须先经过 ValidateRule。
func (rs RuleStore) Save(ctx context.Context, tenantID, mailboxID int64, r Rule) (Rule, error) {
	cond, _ := json.Marshal(r.Conditions)
	acts, _ := json.Marshal(r.Actions)
	var out Rule
	err := tenantTx(ctx, rs.S.Pool, tenantID, func(tx pgx.Tx) error {
		var err error
		if r.ID == 0 {
			var n int
			if err = tx.QueryRow(ctx, `SELECT count(*) FROM integration.pipeline_rules WHERE tenant_id=$1 AND mailbox_id=$2`,
				tenantID, mailboxID).Scan(&n); err != nil {
				return err
			}
			if n >= MaxRulesPerMailbox {
				return fmt.Errorf("%w: at most %d app rules per mailbox", ErrQuota, MaxRulesPerMailbox)
			}
			out, err = scanRule(tx.QueryRow(ctx, `INSERT INTO integration.pipeline_rules
				(tenant_id, mailbox_id, name, enabled, match_mode, conditions, actions, position)
				VALUES ($1,$2,$3,$4,$5,$6,$7,(SELECT COALESCE(max(position)+1,0) FROM integration.pipeline_rules WHERE tenant_id=$1 AND mailbox_id=$2))
				RETURNING `+ruleCols, tenantID, mailboxID, r.Name, r.Enabled, r.Match, cond, acts))
			return err
		}
		out, err = scanRule(tx.QueryRow(ctx, `UPDATE integration.pipeline_rules
			SET name=$4, enabled=$5, match_mode=$6, conditions=$7, actions=$8, updated_at=now()
			WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3 RETURNING `+ruleCols,
			r.ID, tenantID, mailboxID, r.Name, r.Enabled, r.Match, cond, acts))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return out, err
}

// Delete 删除规则（只能删本邮箱的）。
func (rs RuleStore) Delete(ctx context.Context, tenantID, mailboxID, id int64) error {
	return tenantTx(ctx, rs.S.Pool, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM integration.pipeline_rules WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3`, id, tenantID, mailboxID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (rs RuleStore) listEnabled(ctx context.Context, tenantID, mailboxID int64) ([]Rule, error) {
	all, err := rs.List(ctx, tenantID, mailboxID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(r Rule) bool { return !r.Enabled }), nil
}

// RuleEvalHandler 对一封新邮件评估该邮箱的应用规则：内建条件在核心内判断；应用条件受限同步调用
// （严格超时，失败 = 不匹配并记录日志）；动作中内建的立即执行，应用动作入队异步执行。
type RuleEvalHandler struct{ S *Service }

// Handle 实现 TaskHandler。
func (h *RuleEvalHandler) Handle(ctx context.Context, t Task) error {
	s := h.S
	var msg TaskMessage
	if err := json.Unmarshal(t.Payload, &msg); err != nil {
		return &TaskError{Code: CodeInvalid, Permanent: true}
	}
	rules, err := RuleStore{S: s}.listEnabled(ctx, t.TenantID, t.MailboxID)
	if err != nil {
		return err
	}
	budget := MaxPluginConditionsPerMessage
	var (
		sess    MailSession
		firstEr error
	)
	defer func() {
		if sess != nil {
			_ = sess.Close()
		}
	}()
	for _, r := range rules {
		if !h.matches(ctx, t, msg, r, &budget) {
			continue
		}
		for i, a := range r.Actions {
			if appID, id, ok := ParseRuleType(a.Type); ok {
				ref := strconv.FormatInt(r.ID, 10) + ":" + strconv.Itoa(i)
				payload, _ := json.Marshal(ruleActionPayload{Message: msg, ActionID: id, Params: a.Params, RuleID: r.ID, Index: i})
				if _, err := s.Tasks.Insert(ctx, Task{
					TenantID: t.TenantID, MailboxID: t.MailboxID, PluginID: appID, Kind: KindRuleAction, Ref: ref,
					IdempotencyKey: IdempotencyKey(KindRuleAction, t.TenantID, t.MailboxID, appID, ref,
						DeliveryKey(t.MailboxID, msg.Folder, msg.UIDValidity, msg.UID, msg.MessageID)), Payload: payload,
				}); err != nil && firstEr == nil {
					firstEr = err
				}
				continue
			}
			if s.Mail == nil {
				firstEr = errors.New("mail access is not configured")
				continue
			}
			if sess == nil {
				if sess, err = s.Mail.Open(ctx, t.TenantID, t.MailboxID, msg.Email); err != nil {
					sess = nil
					firstEr = err
					continue
				}
			}
			value, _ := paramValue(a.Params)
			effect := plugingo.RuleEffect{Op: a.Type, Value: value}
			if err := sess.Apply(ctx, msg.Folder, msg.UID, msg.UIDValidity, effect); err != nil {
				if errors.Is(err, ErrMailIdentityChanged) {
					return nil
				}
				s.logger().Warn("pipeline builtin rule action failed", zap.Int64("rule_id", r.ID), zap.String("action", a.Type), zap.Error(err))
				if !errors.Is(err, ErrInvalid) && firstEr == nil {
					firstEr = err
				}
			}
		}
	}
	if firstEr != nil {
		return &TaskError{Code: CodeMailAccess, Err: firstEr}
	}
	return nil
}

func (h *RuleEvalHandler) matches(ctx context.Context, t Task, msg TaskMessage, r Rule, budget *int) bool {
	if len(r.Conditions) == 0 {
		return r.Match == "all"
	}
	for _, c := range r.Conditions {
		ok := h.evalCondition(ctx, t, msg, r, c, budget)
		if r.Match == "any" && ok {
			return true
		}
		if r.Match == "all" && !ok {
			return false
		}
	}
	return r.Match == "all"
}

func (h *RuleEvalHandler) evalCondition(ctx context.Context, t Task, msg TaskMessage, r Rule, c RuleItem, budget *int) bool {
	value, _ := paramValue(c.Params)
	needle := strings.ToLower(value)
	switch c.Type {
	case CondFromContains:
		return strings.Contains(strings.ToLower(msg.From), needle)
	case CondToContains:
		return slices.ContainsFunc(msg.To, func(a string) bool { return strings.Contains(strings.ToLower(a), needle) })
	case CondSubjectContains:
		return strings.Contains(strings.ToLower(msg.Subject), needle)
	case CondHasAttachment:
		return msg.HasAttachments
	}
	appID, id, ok := ParseRuleType(c.Type)
	if !ok {
		return false
	}
	s := h.S
	log := s.logger().With(zap.Int64("rule_id", r.ID), zap.String("plugin_id", appID), zap.String("condition", id))
	if *budget <= 0 {
		log.Warn("pipeline rule condition skipped: per-message budget exhausted")
		return false
	}
	*budget--
	g, err := s.Auth.App(ctx, appID, StageRuleExt)
	if err != nil || s.Auth.Mailbox(ctx, g, t.TenantID, t.MailboxID) != nil {
		return false
	}
	if _, declared := Declarations(g.Record.Manifest, plugingo.ProviderRuleCondition)[id]; !declared {
		return false
	}
	params := c.Params
	if params == nil {
		params = json.RawMessage(`{}`)
	}
	m := msg.PipelineMessage
	m.MailboxID = t.MailboxID
	payload, _ := json.Marshal(plugingo.RuleConditionRequest{Type: id, Params: params, Message: m})
	data, err := s.callProvider(ctx, appID, g.Settings.TimeoutMS, plugingo.ProviderRequest{
		Contract: plugingo.ProviderRuleCondition, ID: id, Operation: "evaluate", MailboxID: t.MailboxID, Payload: payload,
	})
	if err != nil {
		log.Warn("pipeline rule condition failed; treated as no match", zap.Error(err))
		return false
	}
	var res plugingo.RuleConditionResult
	if json.Unmarshal(data, &res) != nil {
		log.Warn("pipeline rule condition returned an invalid result; treated as no match")
		return false
	}
	return res.Match
}

type ruleActionPayload struct {
	Message  TaskMessage     `json:"message"`
	ActionID string          `json:"action_id"`
	Params   json.RawMessage `json:"params,omitempty"`
	RuleID   int64           `json:"rule_id"`
	Index    int             `json:"index"`
}

// RuleActionHandler 异步执行应用规则动作：调用应用 → 校验它返回的效果白名单 → 只作用于触发规则的那一封邮件。
// 应用拿不到邮箱凭据，也不能指定别的邮件 / 邮箱：效果里没有这些字段。
type RuleActionHandler struct{ S *Service }

// MaxEffectsPerAction 限制一次动作返回的效果数。
const MaxEffectsPerAction = 5

// Handle 实现 TaskHandler。
func (h *RuleActionHandler) Handle(ctx context.Context, t Task) error {
	s := h.S
	var p ruleActionPayload
	if err := json.Unmarshal(t.Payload, &p); err != nil {
		return &TaskError{Code: CodeInvalid, Permanent: true}
	}
	g, err := s.Auth.App(ctx, t.PluginID, StageRuleExt)
	if err != nil {
		return cancelUnauthorized(err)
	}
	if err := s.Auth.Mailbox(ctx, g, t.TenantID, t.MailboxID); err != nil {
		return cancelUnauthorized(err)
	}
	if _, ok := Declarations(g.Record.Manifest, plugingo.ProviderRuleAction)[p.ActionID]; !ok {
		return &TaskError{Code: CodeNotAuthorized, Cancel: true}
	}
	// 规则必须仍然存在、启用，且仍然包含这个动作：成员删除 / 停用规则立即让排队中的动作作废。
	if !h.stillWanted(ctx, t, p) {
		return &TaskError{Code: CodeNotAuthorized, Cancel: true}
	}
	if err := s.budgetDefer(ctx, g, KindRuleAction); err != nil {
		return err
	}
	m := p.Message.PipelineMessage
	m.MailboxID = t.MailboxID
	params := p.Params
	if params == nil {
		params = json.RawMessage(`{}`)
	}
	payload, _ := json.Marshal(plugingo.RuleActionRequest{
		Type: p.ActionID, Params: params, IdempotencyKey: t.IdempotencyKey, Attempt: t.Attempt, Message: m,
	})
	data, err := s.callProvider(ctx, t.PluginID, g.Settings.TimeoutMS, plugingo.ProviderRequest{
		Contract: plugingo.ProviderRuleAction, ID: p.ActionID, Operation: "apply", RequestID: t.IdempotencyKey,
		MailboxID: t.MailboxID, Payload: payload,
	})
	if err != nil {
		return err
	}
	var res plugingo.RuleActionResult
	if len(data) > 0 && json.Unmarshal(data, &res) != nil {
		return &TaskError{Code: CodeInvalid, Permanent: true}
	}
	if len(res.Effects) > MaxEffectsPerAction {
		return &TaskError{Code: CodeInvalid, Permanent: true}
	}
	for _, e := range res.Effects {
		if ValidEffect(e) != nil {
			return &TaskError{Code: CodeInvalid, Permanent: true}
		}
	}
	if len(res.Effects) == 0 {
		return nil
	}
	if s.Mail == nil {
		return &TaskError{Code: CodeMailAccess, Err: errors.New("mail access is not configured")}
	}
	sess, err := s.Mail.Open(ctx, t.TenantID, t.MailboxID, p.Message.Email)
	if err != nil {
		return &TaskError{Code: CodeMailAccess, Err: err}
	}
	defer func() { _ = sess.Close() }()
	for _, e := range res.Effects {
		if err := sess.Apply(ctx, p.Message.Folder, p.Message.UID, p.Message.UIDValidity, e); err != nil {
			if errors.Is(err, ErrMailIdentityChanged) || errors.Is(err, ErrInvalid) {
				return &TaskError{Code: CodeInvalid, Permanent: true, Err: err}
			}
			return &TaskError{Code: CodeMailAccess, Err: err}
		}
	}
	return nil
}

func (h *RuleActionHandler) stillWanted(ctx context.Context, t Task, p ruleActionPayload) bool {
	rules, err := RuleStore{S: h.S}.listEnabled(ctx, t.TenantID, t.MailboxID)
	if err != nil {
		return true
	}
	for _, r := range rules {
		if r.ID != p.RuleID {
			continue
		}
		if p.Index >= 0 && p.Index < len(r.Actions) {
			appID, id, ok := ParseRuleType(r.Actions[p.Index].Type)
			return ok && appID == t.PluginID && id == p.ActionID
		}
	}
	return false
}
