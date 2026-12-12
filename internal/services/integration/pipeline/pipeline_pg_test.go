package pipeline

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

const (
	afterDecl  = `{"id":"ping"}`
	snippetDec = `{"id":"ping","include_snippet":true}`
)

func (f *fixture) installNotifier(decl string, scopes ...string) {
	f.installApp("notify", scopes, map[string][]string{plugingo.ProviderAfterStore: {decl}})
	f.enableStages("notify", nil, StageAfterStore)
}

// ---- after_store ---------------------------------------------------------

func TestEnqueueArrivalIsIdempotentAndMailboxScoped(t *testing.T) {
	f := newFixture(t)
	f.installNotifier(afterDecl, "mail:read")
	f.access.grant("notify", f.m1, "mail:read")
	f.access.grant("notify", f.m2) // 应用已对 m2 启用，但成员没有委托 mail:read

	a := arrival(testTenant, f.m1, "m1@pipe.test", 11, "<msg-1@corp.test>", false)
	for i := 0; i < 3; i++ { // 水位线重放 / 多实例竞争：重复入队只产生一个任务
		if err := f.enqueue(a); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.enqueue(arrival(testTenant, f.m2, "m2@pipe.test", 11, "<msg-1@corp.test>", false)); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM integration.pipeline_tasks WHERE kind='after_store' AND mailbox_id=$1`, f.m1); n != 1 {
		t.Fatalf("m1 tasks = %d, want 1", n)
	}
	if n := f.count(`SELECT count(*) FROM integration.pipeline_tasks WHERE mailbox_id=$1`, f.m2); n != 0 {
		t.Fatalf("m2 has no delegated consent, tasks = %d", n)
	}
	// 另一封邮件产生新任务；停用阶段后不再入队。
	if err := f.enqueue(arrival(testTenant, f.m1, "m1@pipe.test", 12, "<msg-2@corp.test>", false)); err != nil {
		t.Fatal(err)
	}
	f.enableStages("notify", nil)
	if err := f.enqueue(arrival(testTenant, f.m1, "m1@pipe.test", 13, "<msg-3@corp.test>", false)); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM integration.pipeline_tasks WHERE kind='after_store'`); n != 2 {
		t.Fatalf("tasks = %d, want 2", n)
	}
}

func TestAfterStorePayloadHasMetadataOnly(t *testing.T) {
	f := newFixture(t)
	f.installNotifier(afterDecl, "mail:read")
	f.access.grant("notify", f.m1, "mail:read")
	if err := f.enqueue(arrival(testTenant, f.m1, "m1@pipe.test", 11, "<m@corp.test>", true)); err != nil {
		t.Fatal(err)
	}
	if f.runDue() != 1 {
		t.Fatal("expected one task")
	}
	calls := f.prov.byContract(plugingo.ProviderAfterStore)
	if len(calls) != 1 || calls[0].MailboxID != f.m1 || calls[0].RequestID == "" {
		t.Fatalf("calls = %+v", calls)
	}
	var generic map[string]any
	_ = json.Unmarshal(calls[0].Payload, &generic)
	msg, _ := generic["message"].(map[string]any)
	for _, forbidden := range []string{"body", "text", "html", "content", "attachments", "snippet", "email"} {
		if _, has := msg[forbidden]; has {
			t.Fatalf("payload message must not contain %q: %v", forbidden, msg)
		}
	}
	if msg["subject"] != "Quarterly report" || msg["folder"] != "INBOX" {
		t.Fatalf("metadata missing: %v", msg)
	}
	if f.mail.snippetHits != 0 {
		t.Fatal("no snippet may be fetched unless declared and consented")
	}
	if got := f.taskStatuses(KindAfterStore); !slices.Equal(got, []string{TaskSucceeded}) {
		t.Fatalf("statuses = %v", got)
	}
	st, err := f.svc.Tasks.Stats(f.ctx, "notify", f.clock.Now())
	if err != nil || st.AfterStoreDelivered != 1 {
		t.Fatalf("stats = %+v err=%v", st, err)
	}
}

func TestAfterStoreSnippetNeedsDelegatedSnippetScope(t *testing.T) {
	f := newFixture(t)
	f.installNotifier(snippetDec, "mail:read", "mail.snippet:read")
	f.access.grant("notify", f.m1, "mail:read")
	f.access.grant("notify", f.m2, "mail:read", "mail.snippet:read")
	for _, mb := range []struct {
		id    int64
		email string
	}{{f.m1, "m1@pipe.test"}, {f.m2, "m2@pipe.test"}} {
		if err := f.enqueue(arrival(testTenant, mb.id, mb.email, 5, "<s@corp.test>", false)); err != nil {
			t.Fatal(err)
		}
	}
	f.runDue()
	snippets := map[int64]string{}
	for _, c := range f.prov.byContract(plugingo.ProviderAfterStore) {
		var req plugingo.AfterStoreRequest
		_ = json.Unmarshal(c.Payload, &req)
		snippets[c.MailboxID] = req.Message.Snippet
	}
	if snippets[f.m1] != "" {
		t.Fatalf("m1 did not consent to snippets but app received %q", snippets[f.m1])
	}
	if snippets[f.m2] != "hello snippet" {
		t.Fatalf("m2 consented, snippet = %q", snippets[f.m2])
	}
}

func TestAfterStoreRetriesWithBackoffThenDeadLettersAndRequeues(t *testing.T) {
	f := newFixture(t)
	f.installNotifier(afterDecl, "mail:read")
	f.access.grant("notify", f.m1, "mail:read")
	f.prov.set(func(plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
		return plugingo.ProviderResponse{OK: false}, nil
	})
	if err := f.enqueue(arrival(testTenant, f.m1, "m1@pipe.test", 1, "<r@corp.test>", false)); err != nil {
		t.Fatal(err)
	}
	f.exec(`UPDATE integration.pipeline_tasks SET max_attempts=3`)

	// 第一次失败后在退避窗口内不会再次被调用（对邮件投递零影响，对应用零放大）。
	f.runDue()
	if n := len(f.prov.byContract(plugingo.ProviderAfterStore)); n != 1 {
		t.Fatalf("calls = %d", n)
	}
	f.runDue()
	if n := len(f.prov.byContract(plugingo.ProviderAfterStore)); n != 1 {
		t.Fatalf("must wait for back-off, calls = %d", n)
	}
	for i := 0; i < 2; i++ {
		f.clock.advance(31 * time.Minute)
		f.runDue()
	}
	calls := f.prov.byContract(plugingo.ProviderAfterStore)
	if len(calls) != 3 {
		t.Fatalf("attempts = %d, want 3", len(calls))
	}
	keys := map[string]bool{}
	for _, c := range calls {
		keys[c.RequestID] = true
	}
	if len(keys) != 1 {
		t.Fatalf("every retry must reuse one idempotency key, got %v", keys)
	}
	if got := f.taskStatuses(KindAfterStore); !slices.Equal(got, []string{TaskDead}) {
		t.Fatalf("statuses = %v", got)
	}
	// 死信不再自动重试，管理员重放后恢复。
	f.clock.advance(time.Hour)
	f.runDue()
	if len(f.prov.byContract(plugingo.ProviderAfterStore)) != 3 {
		t.Fatal("dead-lettered tasks must not run")
	}
	f.prov.set(nil)
	if n, err := f.svc.Tasks.RequeueDead(f.ctx, "notify", 10); err != nil || n != 1 {
		t.Fatalf("requeue = %d %v", n, err)
	}
	f.runDue()
	if got := f.taskStatuses(KindAfterStore); !slices.Equal(got, []string{TaskSucceeded}) {
		t.Fatalf("statuses after requeue = %v", got)
	}
}

func TestAfterStoreAuthorizationIsRecheckedBeforeEveryCall(t *testing.T) {
	cases := map[string]func(f *fixture){
		"member consent revoked":   func(f *fixture) { f.access.grant("notify", f.m1) },
		"app disabled for mailbox": func(f *fixture) { f.access.revoke("notify", f.m1) },
		"operator approval removed": func(f *fixture) {
			f.plugins.update("notify", func(r *plugin.PluginRecord) { r.ApprovedByOperator = false })
		},
		"scope approval removed": func(f *fixture) {
			f.plugins.update("notify", func(r *plugin.PluginRecord) { r.ApprovedScopes = nil })
		},
		"stage turned off": func(f *fixture) { f.enableStages("notify", nil) },
	}
	for name, revoke := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.installNotifier(afterDecl, "mail:read")
			f.access.grant("notify", f.m1, "mail:read")
			if err := f.enqueue(arrival(testTenant, f.m1, "m1@pipe.test", 1, "<a@corp.test>", false)); err != nil {
				t.Fatal(err)
			}
			revoke(f)
			f.runDue()
			if n := len(f.prov.byContract(plugingo.ProviderAfterStore)); n != 0 {
				t.Fatalf("a revoked app must not be called, calls = %d", n)
			}
			if got := f.taskStatuses(KindAfterStore); !slices.Equal(got, []string{TaskCanceled}) {
				t.Fatalf("statuses = %v (revocation cancels, it must not dead-letter)", got)
			}
		})
	}
}

func TestAfterStoreBudgetDefersWithoutConsumingAttempts(t *testing.T) {
	f := newFixture(t)
	f.installNotifier(afterDecl, "mail:read")
	f.enableStages("notify", func(s *Settings) { s.MaxPerMinute = 1 }, StageAfterStore)
	f.access.grant("notify", f.m1, "mail:read")
	for uid := uint32(1); uid <= 4; uid++ {
		if err := f.enqueue(arrival(testTenant, f.m1, "m1@pipe.test", uid, "<b"+string(rune('0'+uid))+"@corp.test>", false)); err != nil {
			t.Fatal(err)
		}
	}
	f.runDue()
	delivered := len(f.prov.byContract(plugingo.ProviderAfterStore))
	if delivered >= 4 {
		t.Fatalf("budget must throttle a burst, delivered %d/4", delivered)
	}
	if n := f.count(`SELECT count(*) FROM integration.pipeline_tasks WHERE status='dead'`); n != 0 {
		t.Fatalf("throttled tasks must never be dead-lettered, dead=%d", n)
	}
}

// ---- 规则 ----------------------------------------------------------------

const (
	condDecl = `{"id":"big","label_key":"k.big","params_schema":{"type":"object","properties":{"mb":{"type":"integer","minimum":1,"maximum":100}},"required":["mb"]}}`
	actDecl  = `{"id":"tag","label_key":"k.tag"}`
)

func (f *fixture) installRuleApp(id string) {
	f.installApp(id, []string{"mail.rules:extend"}, map[string][]string{
		plugingo.ProviderRuleCondition: {condDecl}, plugingo.ProviderRuleAction: {actDecl},
	})
	f.enableStages(id, nil, StageRuleExt)
	f.access.grant(id, f.m1)
}

func (f *fixture) saveRule(mailbox int64, r Rule) (Rule, error) {
	ext, err := f.svc.Extensions(f.ctx, testTenant, mailbox)
	if err != nil {
		return Rule{}, err
	}
	checked, err := ValidateRule(r, ext)
	if err != nil {
		return Rule{}, err
	}
	return RuleStore{S: f.svc}.Save(f.ctx, testTenant, mailbox, checked)
}

func bigRule() Rule {
	return Rule{
		Name: "big files", Enabled: true, Match: "all",
		Conditions: []RuleItem{{Type: "plugin.rules.big", Params: json.RawMessage(`{"mb":5}`)}},
		Actions:    []RuleItem{{Type: "plugin.rules.tag"}},
	}
}

func TestRuleExtensionsAreOfferedOnlyWhereAuthorized(t *testing.T) {
	f := newFixture(t)
	f.installRuleApp("rules")
	ext, err := f.svc.Extensions(f.ctx, testTenant, f.m1)
	if err != nil || len(ext) != 2 || ext[0].Type != "plugin.rules.big" || ext[1].Type != "plugin.rules.tag" {
		t.Fatalf("m1 extensions = %+v err=%v", ext, err)
	}
	if ext, _ := f.svc.Extensions(f.ctx, testTenant, f.m2); len(ext) != 0 {
		t.Fatalf("m2 must not see an app that is not enabled for it: %+v", ext)
	}
	// 渗透测试：成员手写另一个邮箱可用的类型 / 别的应用的类型，保存必须被拒绝。
	if _, err := f.saveRule(f.m2, bigRule()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("m2 saving an unavailable app type must fail, got %v", err)
	}
	other := bigRule()
	other.Conditions[0].Type = "plugin.ghost.big"
	if _, err := f.saveRule(f.m1, other); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown app type must fail, got %v", err)
	}
}

func TestRuleStoreIsScopedPerMailbox(t *testing.T) {
	f := newFixture(t)
	f.installRuleApp("rules")
	saved, err := f.saveRule(f.m1, bigRule())
	if err != nil || saved.ID == 0 {
		t.Fatalf("save = %+v %v", saved, err)
	}
	rs := RuleStore{S: f.svc}
	if list, _ := rs.List(f.ctx, testTenant, f.m2); len(list) != 0 {
		t.Fatalf("m2 must not list m1's rules: %+v", list)
	}
	if err := rs.Delete(f.ctx, testTenant, f.m2, saved.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("m2 must not delete m1's rule by guessing the id: %v", err)
	}
	if _, err := rs.Save(f.ctx, testTenant, f.m2, Rule{ID: saved.ID, Name: "hijack", Match: "all", Actions: saved.Actions}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("m2 must not overwrite m1's rule: %v", err)
	}
	if err := rs.Delete(f.ctx, f.tenant2, f.m1, saved.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another tenant must not delete the rule: %v", err)
	}
	if list, _ := rs.List(f.ctx, testTenant, f.m1); len(list) != 1 || list[0].Name != "big files" {
		t.Fatalf("m1 rules = %+v", list)
	}
}

func TestValidateRuleRejectsHostileInput(t *testing.T) {
	ext := []Extension{
		{Type: "plugin.rules.big", Kind: ExtKindCondition, AppID: "rules", ID: "big", ParamsSchema: json.RawMessage(condDeclSchema)},
		{Type: "plugin.rules.tag", Kind: ExtKindAction, AppID: "rules", ID: "tag"},
	}
	good := bigRule
	mutate := map[string]func(r *Rule){
		"params violate the app schema": func(r *Rule) { r.Conditions[0].Params = json.RawMessage(`{"mb":"lots"}`) },
		"params out of range":           func(r *Rule) { r.Conditions[0].Params = json.RawMessage(`{"mb":1000}`) },
		"required param missing":        func(r *Rule) { r.Conditions[0].Params = json.RawMessage(`{}`) },
		"params not an object":          func(r *Rule) { r.Conditions[0].Params = json.RawMessage(`[1]`) },
		"params too large": func(r *Rule) {
			r.Conditions[0].Params = json.RawMessage(`{"mb":1,"pad":"` + strings.Repeat("x", MaxParamsBytes) + `"}`)
		},
		"condition used as an action": func(r *Rule) { r.Actions[0].Type = "plugin.rules.big" },
		"action used as a condition":  func(r *Rule) { r.Conditions[0].Type = "plugin.rules.tag" },
		"core privileged action forward": func(r *Rule) {
			r.Actions = append(r.Actions, RuleItem{Type: "forward", Params: json.RawMessage(`{"value":"x@evil.test"}`)})
		},
		"core privileged action discard": func(r *Rule) { r.Actions = append(r.Actions, RuleItem{Type: "discard"}) },
		"malformed app type":             func(r *Rule) { r.Actions[0].Type = "plugin.rules" },
		"no actions":                     func(r *Rule) { r.Actions = nil },
		"too many actions":               func(r *Rule) { r.Actions = slices.Repeat(r.Actions, MaxActionsPerRule+1) },
		"no app condition or action at all": func(r *Rule) {
			r.Conditions = []RuleItem{{Type: CondHasAttachment}}
			r.Actions = []RuleItem{{Type: ActStar}}
		},
		"empty name": func(r *Rule) { r.Name = "  " },
		"bad match":  func(r *Rule) { r.Match = "xor" },
		"label with injection": func(r *Rule) {
			r.Actions = append(r.Actions, RuleItem{Type: ActLabel, Params: json.RawMessage(`{"value":"a b\r\nX"}`)})
		},
		"move folder with control character": func(r *Rule) {
			r.Actions = append(r.Actions, RuleItem{Type: ActMove, Params: json.RawMessage(`{"value":"a\nb"}`)})
		},
	}
	for name, fn := range mutate {
		t.Run(name, func(t *testing.T) {
			r := good()
			fn(&r)
			if _, err := ValidateRule(r, ext); !errors.Is(err, ErrInvalid) {
				t.Fatalf("want ErrInvalid, got %v", err)
			}
		})
	}
	if _, err := ValidateRule(good(), ext); err != nil {
		t.Fatalf("baseline rule must validate: %v", err)
	}
}

const condDeclSchema = `{"type":"object","properties":{"mb":{"type":"integer","minimum":1,"maximum":100}},"required":["mb"]}`

func TestRuleConditionFailureIsNoMatchAndActionRunsOnlyOnMatch(t *testing.T) {
	f := newFixture(t)
	f.installRuleApp("rules")
	if _, err := f.saveRule(f.m1, bigRule()); err != nil {
		t.Fatal(err)
	}
	var match, fail bool
	f.prov.set(func(in plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
		switch in.Contract {
		case plugingo.ProviderRuleCondition:
			if fail {
				return plugingo.ProviderResponse{}, errors.New("host down")
			}
			return okJSON(plugingo.RuleConditionResult{Match: match})
		case plugingo.ProviderRuleAction:
			return okJSON(plugingo.RuleActionResult{Effects: []plugingo.RuleEffect{{Op: plugingo.EffectLabel, Value: "vip"}, {Op: plugingo.EffectStar}}})
		}
		return okJSON(struct{}{})
	})
	run := func(uid uint32, id string) {
		if err := f.enqueue(arrival(testTenant, f.m1, "m1@pipe.test", uid, id, false)); err != nil {
			t.Fatal(err)
		}
		f.runDue()
	}

	fail = true
	run(1, "<r1@corp.test>") // 应用故障：按「不匹配」处理，不产生动作
	match, fail = false, false
	run(2, "<r2@corp.test>") // 应用明确说不匹配
	if len(f.prov.byContract(plugingo.ProviderRuleAction)) != 0 || len(f.mail.applied) != 0 {
		t.Fatal("a failing or non-matching condition must not trigger actions")
	}
	match = true
	run(3, "<r3@corp.test>")
	if len(f.prov.byContract(plugingo.ProviderRuleAction)) != 1 {
		t.Fatalf("matching message must run the action once, calls=%d", len(f.prov.byContract(plugingo.ProviderRuleAction)))
	}
	if len(f.mail.applied) != 2 || f.mail.applied[0].Op != plugingo.EffectLabel || f.mail.applied[1].Op != plugingo.EffectStar {
		t.Fatalf("effects = %+v", f.mail.applied)
	}
	// 重放同一封邮件：动作幂等键相同，不会重复执行。
	run(3, "<r3@corp.test>")
	if len(f.prov.byContract(plugingo.ProviderRuleAction)) != 1 {
		t.Fatal("replaying the same message must not re-run the action")
	}
	if n := f.count(`SELECT count(*) FROM integration.pipeline_tasks WHERE kind='rule_action' AND status='succeeded'`); n != 1 {
		t.Fatalf("rule_action tasks succeeded = %d", n)
	}
}

func TestRuleActionEffectsAreWhitelistedAndBoundToTheTriggeringMessage(t *testing.T) {
	bad := map[string][]plugingo.RuleEffect{
		"delete":             {{Op: "delete"}},
		"forward":            {{Op: "forward", Value: "x@evil.test"}},
		"move with newline":  {{Op: plugingo.EffectMove, Value: "INBOX\r\nA1 DELETE x"}},
		"label with space":   {{Op: plugingo.EffectLabel, Value: "a b"}},
		"valid then invalid": {{Op: plugingo.EffectStar}, {Op: "expunge"}},
		"too many effects":   slices.Repeat([]plugingo.RuleEffect{{Op: plugingo.EffectStar}}, MaxEffectsPerAction+1),
	}
	for name, effects := range bad {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.installRuleApp("rules")
			if _, err := f.saveRule(f.m1, bigRule()); err != nil {
				t.Fatal(err)
			}
			f.prov.set(func(in plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
				if in.Contract == plugingo.ProviderRuleCondition {
					return okJSON(plugingo.RuleConditionResult{Match: true})
				}
				return okJSON(plugingo.RuleActionResult{Effects: effects})
			})
			if err := f.enqueue(arrival(testTenant, f.m1, "m1@pipe.test", 9, "<e@corp.test>", false)); err != nil {
				t.Fatal(err)
			}
			f.runDue()
			if len(f.mail.applied) != 0 {
				t.Fatalf("no effect may be applied when any effect is invalid: %+v", f.mail.applied)
			}
			if got := f.taskStatuses(KindRuleAction); !slices.Equal(got, []string{TaskDead}) {
				t.Fatalf("statuses = %v", got)
			}
		})
	}
}

func TestRuleActionDoesNotRunAfterRuleIsDeletedOrAppRevoked(t *testing.T) {
	f := newFixture(t)
	f.installRuleApp("rules")
	saved, err := f.saveRule(f.m1, bigRule())
	if err != nil {
		t.Fatal(err)
	}
	f.prov.set(func(in plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
		if in.Contract == plugingo.ProviderRuleCondition {
			return okJSON(plugingo.RuleConditionResult{Match: true})
		}
		return okJSON(plugingo.RuleActionResult{Effects: []plugingo.RuleEffect{{Op: plugingo.EffectStar}}})
	})
	// 评估后、动作执行前：成员删除规则。
	if err := f.enqueue(arrival(testTenant, f.m1, "m1@pipe.test", 1, "<d@corp.test>", false)); err != nil {
		t.Fatal(err)
	}
	w := f.worker()
	w.Now = f.clock.Now
	if n, _ := w.RunOnce(f.ctx, 10); n != 1 { // 只跑 rule_eval
		t.Fatalf("ran %d", n)
	}
	if err := (RuleStore{S: f.svc}).Delete(f.ctx, testTenant, f.m1, saved.ID); err != nil {
		t.Fatal(err)
	}
	f.runDue()
	if len(f.mail.applied) != 0 || len(f.prov.byContract(plugingo.ProviderRuleAction)) != 0 {
		t.Fatal("a deleted rule's queued action must be voided")
	}
	if got := f.taskStatuses(KindRuleAction); !slices.Equal(got, []string{TaskCanceled}) {
		t.Fatalf("statuses = %v", got)
	}
}

func TestRulePluginConditionBudgetPerMessage(t *testing.T) {
	f := newFixture(t)
	f.installRuleApp("rules")
	r := bigRule()
	r.Match = "any"
	r.Conditions = slices.Repeat(r.Conditions, MaxConditionsPerRule)
	for i := 0; i < 4; i++ { // 4 条规则 × 8 个条件 = 32 次潜在同步调用
		r.Name = "r" + string(rune('a'+i))
		if _, err := f.saveRule(f.m1, r); err != nil {
			t.Fatal(err)
		}
	}
	f.prov.set(func(in plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
		return okJSON(plugingo.RuleConditionResult{Match: false})
	})
	if err := f.enqueue(arrival(testTenant, f.m1, "m1@pipe.test", 1, "<dos@corp.test>", false)); err != nil {
		t.Fatal(err)
	}
	f.runDue()
	if n := len(f.prov.byContract(plugingo.ProviderRuleCondition)); n > MaxPluginConditionsPerMessage {
		t.Fatalf("a single message may trigger at most %d app condition calls, got %d", MaxPluginConditionsPerMessage, n)
	}
}

// ---- 附件扫描 ------------------------------------------------------------

const scanDecl = `{"id":"av","modes":["deferred"],"content":true}`

var (
	shaA = strings.Repeat("a", 64)
	shaB = strings.Repeat("b", 64)
)

func (f *fixture) installScanner(failMode string, granted bool) {
	f.installApp("av", []string{"attachment:scan", "attachment:scan_content"}, map[string][]string{plugingo.ProviderAttachmentScan: {scanDecl}})
	f.enableStages("av", func(s *Settings) { s.ScanFailMode = failMode; s.ContentGranted = granted }, StageAttachmentScan)
	f.access.grant("av", f.m1)
	f.mail.attachments = []ScannedAttachment{
		{PartID: "2", Filename: "invoice.pdf.exe", ContentType: "application/octet-stream", Size: 4, SHA256: shaA, Content: []byte("MZ!!")},
	}
}

func verdictHandler(verdict string, calls *int) func(plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
	return func(in plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
		*calls++
		var req plugingo.AttachmentScanRequest
		_ = json.Unmarshal(in.Payload, &req)
		vs := make([]plugingo.AttachmentVerdict, 0, len(req.Attachments))
		for _, a := range req.Attachments {
			vs = append(vs, plugingo.AttachmentVerdict{SHA256: a.SHA256, Verdict: verdict, Reason: "test"})
		}
		return okJSON(plugingo.AttachmentScanResult{Verdicts: vs})
	}
}

func TestAttachmentScanQuarantinesInfectedAndRecordsFinding(t *testing.T) {
	f := newFixture(t)
	f.installScanner(FailOpen, false)
	var calls int
	f.prov.set(verdictHandler(plugingo.ScanVerdictInfected, &calls))
	if err := f.enqueue(arrival(testTenant, f.m1, "m1@pipe.test", 21, "<av1@corp.test>", true)); err != nil {
		t.Fatal(err)
	}
	f.runDue()
	if !slices.Equal(f.mail.quarantined, []uint32{21}) {
		t.Fatalf("quarantined = %v", f.mail.quarantined)
	}
	findings, err := f.svc.RecentFindings(f.ctx, testTenant, "av", 10)
	if err != nil || len(findings) != 1 || findings[0].Verdict != plugingo.ScanVerdictInfected || findings[0].Action != "quarantined" {
		t.Fatalf("findings = %+v err=%v", findings, err)
	}
	if other, _ := f.svc.RecentFindings(f.ctx, f.tenant2, "av", 10); len(other) != 0 {
		t.Fatalf("another tenant must not see findings: %+v", other)
	}
}

func TestAttachmentScanNeverLeaksContentWithoutAdminGrant(t *testing.T) {
	for name, tc := range map[string]struct {
		granted      bool
		scopeOK      bool
		wantContent  bool
		scannerScope []string
	}{
		"no admin grant":     {granted: false, scopeOK: true, wantContent: false},
		"grant but no scope": {granted: true, scopeOK: false, wantContent: false},
		"grant and scope":    {granted: true, scopeOK: true, wantContent: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.installScanner(FailOpen, tc.granted)
			if !tc.scopeOK {
				f.plugins.update("av", func(r *plugin.PluginRecord) { r.ApprovedScopes = []string{"attachment:scan"} })
			}
			var calls int
			inner := verdictHandler(plugingo.ScanVerdictClean, &calls)
			var seen []plugingo.HookAttachment
			f.prov.set(func(in plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
				var req plugingo.AttachmentScanRequest
				_ = json.Unmarshal(in.Payload, &req)
				seen = append(seen, req.Attachments...)
				return inner(in)
			})
			if err := f.enqueue(arrival(testTenant, f.m1, "m1@pipe.test", 30, "<c@corp.test>", true)); err != nil {
				t.Fatal(err)
			}
			f.runDue()
			if len(seen) != 1 || seen[0].SHA256 != shaA || seen[0].Filename == "" {
				t.Fatalf("metadata must always be sent: %+v", seen)
			}
			gotContent := seen[0].ContentBase64 != ""
			if gotContent != tc.wantContent {
				t.Fatalf("content sent = %v, want %v", gotContent, tc.wantContent)
			}
			if tc.wantContent {
				raw, _ := base64.StdEncoding.DecodeString(seen[0].ContentBase64)
				if string(raw) != "MZ!!" {
					t.Fatalf("content = %q", raw)
				}
			}
			// 核心没有内容访问授权时，连下载都不应该发生。
			if len(f.mail.withContent) != 1 || f.mail.withContent[0] != tc.wantContent {
				t.Fatalf("download with content = %v", f.mail.withContent)
			}
		})
	}
}

func TestAttachmentScanCachesVerdictPerTenantAndSha(t *testing.T) {
	f := newFixture(t)
	f.installScanner(FailOpen, false)
	var calls int
	f.prov.set(verdictHandler(plugingo.ScanVerdictClean, &calls))
	for uid, id := range map[uint32]string{1: "<k1@corp.test>", 2: "<k2@corp.test>"} {
		if err := f.enqueue(arrival(testTenant, f.m1, "m1@pipe.test", uid, id, true)); err != nil {
			t.Fatal(err)
		}
		f.runDue()
	}
	if calls != 1 {
		t.Fatalf("the same sha256 must be scanned once, scanner calls = %d", calls)
	}
	if n := f.count(`SELECT count(*) FROM integration.pipeline_scan_cache WHERE tenant_id=$1 AND plugin_id='av'`, testTenant); n != 1 {
		t.Fatalf("cache rows = %d", n)
	}
	// 缓存不跨租户：租户 2 的同哈希附件仍要送扫。
	f.exec(`INSERT INTO integration.pipeline_scan_cache(tenant_id,plugin_id,sha256,verdict,expires_at) VALUES($1,'av',$2,'infected', now()+interval '1h')`, f.tenant2, shaB)
	h := &ScanHandler{S: f.svc}
	if _, ok := h.cached(f.ctx, Task{TenantID: testTenant, PluginID: "av"}, shaB); ok {
		t.Fatal("another tenant's cache entry leaked")
	}
	if v, ok := h.cached(f.ctx, Task{TenantID: f.tenant2, PluginID: "av"}, shaB); !ok || v.Verdict != plugingo.ScanVerdictInfected {
		t.Fatalf("own cache lookup = %+v %v", v, ok)
	}
}

func TestAttachmentScanFailModeAdminChoice(t *testing.T) {
	for _, tc := range []struct {
		mode       string
		wantQuaran bool
	}{{FailOpen, false}, {FailClosed, true}} {
		t.Run(tc.mode, func(t *testing.T) {
			f := newFixture(t)
			f.installScanner(tc.mode, false)
			f.prov.set(func(plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
				return plugingo.ProviderResponse{}, errors.New("scanner crashed")
			})
			if err := f.enqueue(arrival(testTenant, f.m1, "m1@pipe.test", 40, "<fm@corp.test>", true)); err != nil {
				t.Fatal(err)
			}
			f.exec(`UPDATE integration.pipeline_tasks SET max_attempts=2`)
			f.runDue()
			if len(f.mail.quarantined) != 0 {
				t.Fatal("must keep retrying before deciding the fail mode")
			}
			f.clock.advance(time.Hour)
			f.runDue()
			if got := len(f.mail.quarantined) == 1; got != tc.wantQuaran {
				t.Fatalf("quarantined = %v, want %v", f.mail.quarantined, tc.wantQuaran)
			}
		})
	}
}

func TestAttachmentScanIsNotQueuedForMessagesWithoutAttachments(t *testing.T) {
	f := newFixture(t)
	f.installScanner(FailOpen, false)
	if err := f.enqueue(arrival(testTenant, f.m1, "m1@pipe.test", 50, "<na@corp.test>", false)); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM integration.pipeline_tasks WHERE kind='attachment_scan'`); n != 0 {
		t.Fatalf("tasks = %d", n)
	}
}

// ---- 撰写模板 ------------------------------------------------------------

const tplDecl = `{"id":"hello","label_key":"k.hello","subject":"Hello {{name}}","body_text":"Dear {{name}} <b>x</b>\nfrom {{mailbox_email}}","variables":["name"]}`

func TestComposeTemplateRenderEscapesAndIgnoresUndeclaredOverrides(t *testing.T) {
	f := newFixture(t)
	f.installApp("tpl", []string{"compose:template"}, map[string][]string{plugingo.ProviderComposeTemplate: {tplDecl}})
	f.enableStages("tpl", nil, StageComposeTemplate)
	f.access.grant("tpl", f.m1)
	tc := TemplateContext{MailboxEmail: "m1@pipe.test", DisplayName: "M One", Date: "2026-12-11"}

	got, err := f.svc.RenderTemplate(f.ctx, testTenant, f.m1, tc, "tpl", "hello", map[string]string{
		"name":          `<script>alert(1)</script>{{mailbox_email}}`,
		"mailbox_email": "attacker@evil.test", // 调用方不能覆盖内建变量
		"undeclared":    "x",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.BodyHTML, "<script") || strings.Contains(got.BodyHTML, "<b>") {
		t.Fatalf("html must be fully escaped: %q", got.BodyHTML)
	}
	if !strings.Contains(got.BodyHTML, "&lt;script&gt;") || !strings.Contains(got.BodyHTML, "<br>") {
		t.Fatalf("html = %q", got.BodyHTML)
	}
	if strings.Contains(got.BodyText, "attacker@evil.test") || !strings.Contains(got.BodyText, "from m1@pipe.test") {
		t.Fatalf("built-in variable overridden: %q", got.BodyText)
	}
	// 变量值里的占位符不会被二次展开。
	if !strings.Contains(got.BodyText, "{{mailbox_email}}") {
		t.Fatalf("placeholder in a value must stay literal: %q", got.BodyText)
	}
	if strings.ContainsAny(got.Subject, "\r\n") {
		t.Fatalf("subject must be a single line: %q", got.Subject)
	}
}

func TestComposeTemplateIsMailboxScoped(t *testing.T) {
	f := newFixture(t)
	f.installApp("tpl", []string{"compose:template"}, map[string][]string{plugingo.ProviderComposeTemplate: {tplDecl}})
	f.enableStages("tpl", nil, StageComposeTemplate)
	f.access.grant("tpl", f.m1)
	if list, err := f.svc.Templates(f.ctx, testTenant, f.m1); err != nil || len(list) != 1 || list[0].AppID != "tpl" {
		t.Fatalf("m1 templates = %+v err=%v", list, err)
	}
	if list, _ := f.svc.Templates(f.ctx, testTenant, f.m2); len(list) != 0 {
		t.Fatalf("m2 must not see templates of an app not enabled for it: %+v", list)
	}
	if _, err := f.svc.RenderTemplate(f.ctx, testTenant, f.m2, TemplateContext{}, "tpl", "hello", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("m2 render must look like not found, got %v", err)
	}
	f.enableStages("tpl", nil)
	if _, err := f.svc.RenderTemplate(f.ctx, testTenant, f.m1, TemplateContext{}, "tpl", "hello", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("disabled stage must not render: %v", err)
	}
}

func TestComposeTemplateDynamicOutputIsTreatedAsPlainText(t *testing.T) {
	f := newFixture(t)
	dynamic := `{"id":"dyn","label_key":"k","kind":"dynamic","action":"gen","variables":["name"]}`
	f.installApp("tpl", []string{"compose:template"}, map[string][]string{plugingo.ProviderComposeTemplate: {dynamic}})
	f.enableStages("tpl", nil, StageComposeTemplate)
	f.access.grant("tpl", f.m1)
	f.prov.set(func(plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
		return okJSON(plugingo.ComposeTemplateResult{Subject: "Hi\r\nBcc: spy@evil.test", BodyText: `<img src=x onerror=alert(1)> {{mailbox_email}}`})
	})
	got, err := f.svc.RenderTemplate(f.ctx, testTenant, f.m1, TemplateContext{MailboxEmail: "m1@pipe.test"}, "tpl", "dyn", map[string]string{"name": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(got.Subject, "\r\n") {
		t.Fatalf("header injection through the subject: %q", got.Subject)
	}
	if strings.Contains(got.BodyHTML, "<img") || !strings.Contains(got.BodyHTML, "&lt;img") {
		t.Fatalf("dynamic output must be escaped: %q", got.BodyHTML)
	}
	if !strings.Contains(got.BodyText, "{{mailbox_email}}") {
		t.Fatalf("dynamic output must not be re-expanded: %q", got.BodyText)
	}
}

// ---- 归档导出 ------------------------------------------------------------

const exportDecl = `{"id":"s3","label_key":"k.s3","formats":["eml"],"include_attachments":true}`

func (f *fixture) installExporter(granted bool) {
	f.installApp("arch", []string{"archive:export", "attachment:scan_content"}, map[string][]string{plugingo.ProviderArchiveExport: {exportDecl}})
	f.enableStages("arch", func(s *Settings) { s.ContentGranted = granted }, StageArchiveExport)
	f.access.grant("arch", f.m1)
	f.access.grant("arch", f.m2)
	f.mail.items = map[uint32]plugingo.ArchiveItem{
		1: {PipelineMessage: plugingo.PipelineMessage{MessageID: "<x1>", UID: 1, Subject: "one"}, Text: "body one"},
		2: {PipelineMessage: plugingo.PipelineMessage{MessageID: "<x2>", UID: 2, Subject: "two"}, Text: "body two"},
	}
}

func exportReq(mailboxes ...int64) ExportRequest {
	return ExportRequest{PluginID: "arch", Target: "s3", Format: "eml", MailboxIDs: mailboxes}
}

func TestCreateExportAuthorization(t *testing.T) {
	f := newFixture(t)
	f.installExporter(false)

	if _, err := f.svc.CreateExport(f.ctx, testTenant, "admin:1", exportReq(f.m1, f.m2)); err != nil {
		t.Fatalf("valid export: %v", err)
	}
	// 渗透测试：其它租户的邮箱 / 不存在的邮箱 → 整个申请被拒绝，不做部分导出。
	if _, err := f.svc.CreateExport(f.ctx, testTenant, "admin:1", exportReq(f.m1, f.m3)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant mailbox must be rejected, got %v", err)
	}
	// 应用没有对该邮箱启用。
	f.access.revoke("arch", f.m2)
	if _, err := f.svc.CreateExport(f.ctx, testTenant, "admin:1", exportReq(f.m2)); err == nil || !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("app not enabled for the mailbox: %v", err)
	}
	f.access.grant("arch", f.m2)

	bad := map[string]func(r *ExportRequest){
		"unknown target":          func(r *ExportRequest) { r.Target = "nope" },
		"unsupported format":      func(r *ExportRequest) { r.Format = "mbox" },
		"attachments not granted": func(r *ExportRequest) { r.IncludeAttachments = true },
		"no mailboxes":            func(r *ExportRequest) { r.MailboxIDs = nil },
		"too many messages":       func(r *ExportRequest) { r.MaxMessages = MaxExportMessages + 1 },
		"inverted dates": func(r *ExportRequest) {
			a, b := time.Now(), time.Now().Add(-time.Hour)
			r.From, r.To = &a, &b
		},
		"folder with control chars": func(r *ExportRequest) { r.Folder = "INBOX\r\nX" },
	}
	for name, mutate := range bad {
		t.Run(name, func(t *testing.T) {
			r := exportReq(f.m1)
			mutate(&r)
			if _, err := f.svc.CreateExport(f.ctx, testTenant, "admin:1", r); err == nil {
				t.Fatal("expected rejection")
			}
		})
	}
	// 另一个应用不能借用别人的导出声明。
	f.installApp("other", []string{"archive:export"}, nil)
	f.enableStages("other", nil, StageArchiveExport)
	r := exportReq(f.m1)
	r.PluginID = "other"
	if _, err := f.svc.CreateExport(f.ctx, testTenant, "admin:1", r); err == nil {
		t.Fatal("an app without the declaration must be rejected")
	}
}

func TestExportQuotaOfActiveJobs(t *testing.T) {
	f := newFixture(t)
	f.installExporter(false)
	for i := 0; i < maxActiveExportsPerTenant; i++ {
		if _, err := f.svc.CreateExport(f.ctx, testTenant, "admin:1", exportReq(f.m1)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.svc.CreateExport(f.ctx, testTenant, "admin:1", exportReq(f.m1)); !errors.Is(err, ErrQuota) {
		t.Fatalf("active export quota: %v", err)
	}
}

func TestExportRunsInBatchesAndDownloadIsTenantScoped(t *testing.T) {
	f := newFixture(t)
	f.installExporter(false)
	zip := []byte("PK-fake-archive")
	f.prov.set(func(in plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
		var req plugingo.ArchiveExportRequest
		_ = json.Unmarshal(in.Payload, &req)
		if in.Operation == plugingo.ArchiveOpFinish {
			return okJSON(plugingo.ArchiveExportResult{Download: &plugingo.ArchiveDownload{
				Filename: "../../evil.zip", ContentType: "text/html", ContentBase64: base64.StdEncoding.EncodeToString(zip),
			}})
		}
		return okJSON(struct{}{})
	})
	e, err := f.svc.CreateExport(f.ctx, testTenant, "admin:7", exportReq(f.m1))
	if err != nil {
		t.Fatal(err)
	}
	runner := &ExportRunner{S: f.svc}
	if ran, err := runner.RunOnce(f.ctx); err != nil || !ran {
		t.Fatalf("run: %v %v", ran, err)
	}
	var status, name string
	var count int
	if err := f.platform.QueryRow(f.ctx, `SELECT status, COALESCE(artifact_name,''), message_count FROM integration.archive_exports WHERE id=$1`, e.ID).Scan(&status, &name, &count); err != nil {
		t.Fatal(err)
	}
	if status != ExportSucceeded || count != 2 {
		t.Fatalf("status=%s count=%d", status, count)
	}
	if strings.ContainsAny(name, "/\\") || strings.HasPrefix(name, ".") {
		t.Fatalf("artifact name must be sanitized, got %q", name)
	}
	batchCalls := 0
	for _, c := range f.prov.byContract(plugingo.ProviderArchiveExport) {
		if c.Operation == plugingo.ArchiveOpBatch {
			batchCalls++
			if c.MailboxID != f.m1 {
				t.Fatalf("batch call bound to the wrong mailbox: %d", c.MailboxID)
			}
		}
	}
	if batchCalls != 1 {
		t.Fatalf("batch calls = %d", batchCalls)
	}

	// 通过受 RLS 约束的应用连接验证租户隔离：别的租户既看不到也下载不了、取消不了。
	appSvc := NewService(f.app)
	if list, err := appSvc.ListExports(f.ctx, f.tenant2); err != nil || len(list) != 0 {
		t.Fatalf("tenant2 list = %+v %v", list, err)
	}
	if _, _, err := appSvc.Download(f.ctx, f.tenant2, e.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("tenant2 download must fail: %v", err)
	}
	if err := appSvc.CancelExport(f.ctx, f.tenant2, e.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("tenant2 cancel must fail: %v", err)
	}
	gotName, data, err := appSvc.Download(f.ctx, testTenant, e.ID)
	if err != nil || string(data) != string(zip) || gotName != name {
		t.Fatalf("download = %q %q %v", gotName, data, err)
	}
	// 取消会清掉产物。
	if err := appSvc.CancelExport(f.ctx, testTenant, e.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := appSvc.Download(f.ctx, testTenant, e.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("canceled export must not be downloadable: %v", err)
	}
	// 过期的产物同样不可下载。
	e2, err := f.svc.CreateExport(f.ctx, testTenant, "admin:7", exportReq(f.m1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.RunOnce(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.exec(`UPDATE integration.archive_exports SET expires_at = now() - interval '1 minute' WHERE id=$1`, e2.ID)
	if _, _, err := f.svc.Download(f.ctx, testTenant, e2.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired export must not be downloadable: %v", err)
	}
}

func TestExportAbortsWhenAuthorizationIsRevokedMidFlight(t *testing.T) {
	f := newFixture(t)
	f.installExporter(false)
	f.prov.set(func(in plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
		// 第一批交付之前撤销批准：后续任何批次 / finish 都不得再发生。
		f.plugins.update("arch", func(r *plugin.PluginRecord) { r.ApprovedByOperator = false })
		return okJSON(struct{}{})
	})
	e, err := f.svc.CreateExport(f.ctx, testTenant, "admin:1", exportReq(f.m1, f.m2))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&ExportRunner{S: f.svc}).RunOnce(f.ctx); err != nil {
		t.Fatal(err)
	}
	var status, code string
	if err := f.platform.QueryRow(f.ctx, `SELECT status, COALESCE(error_code,'') FROM integration.archive_exports WHERE id=$1`, e.ID).Scan(&status, &code); err != nil {
		t.Fatal(err)
	}
	if status != ExportFailed || code != CodeNotAuthorized {
		t.Fatalf("status=%s code=%s", status, code)
	}
	if n := len(f.prov.byContract(plugingo.ProviderArchiveExport)); n != 1 {
		t.Fatalf("no provider call may follow the revocation, calls = %d", n)
	}
}

func TestExportTargetsListsOnlyAuthorizedApps(t *testing.T) {
	f := newFixture(t)
	f.installExporter(true)
	targets, err := f.svc.ExportTargets(f.ctx)
	if err != nil || len(targets) != 1 || targets[0].Target != "s3" || !targets[0].ContentGranted {
		t.Fatalf("targets = %+v err=%v", targets, err)
	}
	f.plugins.update("arch", func(r *plugin.PluginRecord) { r.Enabled = false })
	if targets, _ := f.svc.ExportTargets(f.ctx); len(targets) != 0 {
		t.Fatalf("disabled app must not be offered: %+v", targets)
	}
}

// ---- 设置 ----------------------------------------------------------------

func TestValidateSettingsBoundsAndGrants(t *testing.T) {
	f := newFixture(t)
	f.installScanner(FailOpen, false)
	rec, _ := f.plugins.GetPlugin(f.ctx, "av")
	ok := Settings{Stages: []string{StageAttachmentScan}, ScanFailMode: FailClosed, ContentGranted: true}
	out, err := ValidateSettings(rec, ok)
	if err != nil || out.PluginID != "av" || out.MaxPerMinute != 120 || out.DailyBudget != 100000 {
		t.Fatalf("settings = %+v %v", out, err)
	}
	bad := map[string]Settings{
		"undeclared stage":        {Stages: []string{StageAfterStore}},
		"unknown stage":           {Stages: []string{"bogus"}},
		"bad fail mode":           {Stages: []string{StageAttachmentScan}, ScanFailMode: "maybe"},
		"timeout too large":       {Stages: []string{StageAttachmentScan}, TimeoutMS: 31000},
		"budget out of range":     {Stages: []string{StageAttachmentScan}, MaxPerMinute: 7000},
		"content without a stage": {ContentGranted: true},
	}
	for name, s := range bad {
		if _, err := ValidateSettings(rec, s); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: want ErrInvalid, got %v", name, err)
		}
	}
	f.plugins.update("av", func(r *plugin.PluginRecord) { r.ApprovedScopes = []string{"attachment:scan"} })
	rec, _ = f.plugins.GetPlugin(f.ctx, "av")
	if _, err := ValidateSettings(rec, ok); !errors.Is(err, ErrInvalid) {
		t.Fatalf("content grant needs the approved content scope: %v", err)
	}
}

func TestBackoffIsBoundedAndMonotonic(t *testing.T) {
	prev := time.Duration(0)
	for a := 1; a <= 30; a++ {
		d := Backoff(a)
		if d < prev || d > 30*time.Minute {
			t.Fatalf("Backoff(%d) = %v", a, d)
		}
		prev = d
	}
	if Backoff(1) != 15*time.Second {
		t.Fatalf("Backoff(1) = %v", Backoff(1))
	}
}
