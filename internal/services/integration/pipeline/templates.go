package pipeline

import (
	"context"
	"encoding/json"
	"strings"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/domain/pipelinetpl"
)

// Template 是应用提供、对某个邮箱可选的写信模板 / 片段。
type Template struct {
	AppID     string   `json:"app_id"`
	ID        string   `json:"id"`
	LabelKey  string   `json:"label_key"`
	Kind      string   `json:"kind"`
	Variables []string `json:"variables"`
}

// Rendered 是渲染后的模板：BodyText 是纯文本；BodyHTML 是整体转义后的安全 HTML 片段，可直接插入编辑器。
type Rendered struct {
	Subject  string `json:"subject"`
	BodyText string `json:"body_text"`
	BodyHTML string `json:"body_html"`
}

type templateDecl struct {
	ID        string   `json:"id"`
	LabelKey  string   `json:"label_key"`
	Kind      string   `json:"kind"`
	Subject   string   `json:"subject"`
	BodyText  string   `json:"body_text"`
	Action    string   `json:"action"`
	Variables []string `json:"variables"`
}

func (d templateDecl) kind() string {
	if d.Kind == "" {
		return "static"
	}
	return d.Kind
}

// Templates 返回对 (tenant, mailbox) 可选的模板；每个应用最多 MaxTemplatesPerApp 个，总数有上限。
func (s *Service) Templates(ctx context.Context, tenantID, mailboxID int64) ([]Template, error) {
	apps, err := s.Settings.ListWithStage(ctx, StageComposeTemplate)
	if err != nil {
		return nil, err
	}
	out := []Template{}
	for _, st := range apps {
		g, err := s.Auth.App(ctx, st.PluginID, StageComposeTemplate)
		if err != nil || s.Auth.Mailbox(ctx, g, tenantID, mailboxID) != nil {
			continue
		}
		n := 0
		for _, raw := range g.Record.Manifest.Providers.Ext[plugingo.ProviderComposeTemplate] {
			var d templateDecl
			if json.Unmarshal(raw, &d) != nil || d.ID == "" {
				continue
			}
			if n++; n > MaxTemplatesPerApp || len(out) >= MaxTemplatesListed {
				break
			}
			vars := d.Variables
			if vars == nil {
				vars = []string{}
			}
			out = append(out, Template{AppID: g.Record.ID, ID: d.ID, LabelKey: d.LabelKey, Kind: d.kind(), Variables: vars})
		}
	}
	return out, nil
}

// TemplateContext 是核心提供的内建变量来源。
type TemplateContext struct {
	MailboxEmail string
	DisplayName  string
	Date         string
}

// RenderTemplate 渲染一个模板。变量替换是纯文本单遍替换：不执行脚本，变量值清理并限长，
// HTML 输出整体转义；动态模板的结果同样按纯文本处理，且不会再次展开占位符。
func (s *Service) RenderTemplate(ctx context.Context, tenantID, mailboxID int64, tc TemplateContext, appID, id string, vars map[string]string) (Rendered, error) {
	g, err := s.Auth.App(ctx, appID, StageComposeTemplate)
	if err != nil {
		return Rendered{}, ErrNotFound
	}
	if s.Auth.Mailbox(ctx, g, tenantID, mailboxID) != nil {
		return Rendered{}, ErrNotFound
	}
	raw, ok := Declarations(g.Record.Manifest, plugingo.ProviderComposeTemplate)[id]
	if !ok {
		return Rendered{}, ErrNotFound
	}
	var d templateDecl
	if err := json.Unmarshal(raw, &d); err != nil {
		return Rendered{}, ErrNotFound
	}
	// 只接受模板声明过的变量，加上核心内建变量（内建变量不能被调用方覆盖）。
	values := map[string]string{}
	for _, name := range d.Variables {
		if v, ok := vars[name]; ok {
			values[name] = v
		}
	}
	values["mailbox_email"], values["display_name"], values["date"] = tc.MailboxEmail, tc.DisplayName, tc.Date

	var subject, body string
	switch d.kind() {
	case "dynamic":
		payload, _ := json.Marshal(plugingo.ComposeTemplateRequest{TemplateID: d.ID, Variables: values})
		data, err := s.callProvider(ctx, appID, g.Settings.TimeoutMS, plugingo.ProviderRequest{
			Contract: plugingo.ProviderUIAction, ID: d.Action, Operation: "compose_template", MailboxID: mailboxID, Payload: payload,
		})
		if err != nil {
			return Rendered{}, err
		}
		var res plugingo.ComposeTemplateResult
		if json.Unmarshal(data, &res) != nil {
			return Rendered{}, ErrInvalid
		}
		subject, body = res.Subject, res.BodyText
	default:
		var ok1, ok2 bool
		subject, ok1 = pipelinetpl.RenderText(d.Subject, values)
		body, ok2 = pipelinetpl.RenderText(d.BodyText, values)
		if !ok1 || !ok2 {
			return Rendered{}, ErrQuota
		}
	}
	subject = strings.NewReplacer("\r", " ", "\n", " ").Replace(pipelinetpl.SanitizeValue(subject))
	if len(subject) > 200 {
		subject = truncateBytes(subject, 200)
	}
	if len(body) > pipelinetpl.MaxOutputBytes {
		return Rendered{}, ErrQuota
	}
	body = pipelinetpl.SanitizeText(body, pipelinetpl.MaxOutputBytes)
	return Rendered{Subject: subject, BodyText: body, BodyHTML: pipelinetpl.ToHTML(body)}, nil
}
