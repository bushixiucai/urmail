package plugin

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/domain/pipelinetpl"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// M4 邮件管线对清单的静态约束。通用部分（契约已注册、scope 已声明、声明符合 declaration_schema）
// 由 validateProviderExt 完成；这里补充描述符 schema 表达不了的跨字段规则，以及 urmail_version 下限。

// maxRuleParamProps 限制规则扩展参数表单的字段数，避免控制台渲染被撑爆。
const maxRuleParamProps = 16

var ruleParamNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// pipelineUsed 返回清单使用了的邮件管线契约 / 阶段（用于下限校验与报错）。
func pipelineUsed(m *Manifest) []string {
	var used []string
	if m.Providers != nil {
		for _, id := range contracts.PipelineContractIDs() {
			if len(m.Providers.Ext[id]) > 0 {
				used = append(used, "providers.ext "+id)
			}
		}
	}
	for _, h := range m.Hooks {
		if h.Stage == contracts.HookStageAttachmentScan {
			used = append(used, "hooks "+h.Stage)
			break
		}
	}
	return used
}

// validatePipelineManifest 校验管线声明；与上下文无关，可被离线工具复用。
func validatePipelineManifest(m *Manifest) error {
	if err := contracts.ValidatePipelineFloor(m.Compatibility.UrmailVersion, pipelineUsed(m)); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidManifest, err)
	}
	for _, h := range m.Hooks {
		if h.Stage == contracts.HookStageAttachmentScan && !manifestHasScope(m, contracts.ScopeAttachmentScan) {
			return fmt.Errorf("%w: hooks stage %q requires scope %q", ErrInvalidManifest, h.Stage, contracts.ScopeAttachmentScan)
		}
	}
	if m.Providers == nil {
		return nil
	}
	ext := m.Providers.Ext
	if err := validateAfterStoreDecls(m, ext[plugingo.ProviderAfterStore]); err != nil {
		return err
	}
	for _, key := range []string{plugingo.ProviderRuleCondition, plugingo.ProviderRuleAction} {
		if err := validateRuleExtDecls(key, ext[key]); err != nil {
			return err
		}
	}
	if err := validateComposeTemplateDecls(m, ext[plugingo.ProviderComposeTemplate]); err != nil {
		return err
	}
	return validateAttachmentScanDecls(m, ext[plugingo.ProviderAttachmentScan])
}

func manifestHasScope(m *Manifest, scope string) bool {
	return slices.Contains(m.Scopes, scope) || slices.Contains(m.DelegatedScopes, scope)
}

func decodeDecl(raw json.RawMessage, into any) error {
	return json.Unmarshal(raw, into)
}

func validateAfterStoreDecls(m *Manifest, decls []json.RawMessage) error {
	for i, raw := range decls {
		var d struct {
			IncludeSnippet bool `json:"include_snippet"`
		}
		if err := decodeDecl(raw, &d); err != nil {
			return fmt.Errorf("%w: providers.ext[%q][%d]: %w", ErrInvalidManifest, plugingo.ProviderAfterStore, i, err)
		}
		// 摘要片段属于邮件内容，必须由成员委托授权（delegated_scopes），不能只靠管理员批准的 scopes。
		if d.IncludeSnippet && !slices.Contains(m.DelegatedScopes, contracts.ScopePipelineSnippet) {
			return fmt.Errorf("%w: providers.ext[%q][%d]: include_snippet requires delegated scope %q",
				ErrInvalidManifest, plugingo.ProviderAfterStore, i, contracts.ScopePipelineSnippet)
		}
	}
	// after_store 的载荷含成员邮件元数据：mail:read 必须出现在 delegated_scopes（成员同意），而不仅是 scopes。
	if len(decls) > 0 && !slices.Contains(m.DelegatedScopes, contracts.ScopePipelineMailRead) {
		return fmt.Errorf("%w: providers.ext[%q] requires delegated scope %q (member consent)",
			ErrInvalidManifest, plugingo.ProviderAfterStore, contracts.ScopePipelineMailRead)
	}
	return nil
}

// validateRuleExtDecls 校验规则条件/动作声明：params_schema 必须是受限 JSON Schema 子集，
// 且只能是控制台能渲染成表单的扁平对象（string / integer / number / boolean / enum）。
func validateRuleExtDecls(contract string, decls []json.RawMessage) error {
	for i, raw := range decls {
		var d struct {
			ID           string          `json:"id"`
			ParamsSchema json.RawMessage `json:"params_schema"`
		}
		if err := decodeDecl(raw, &d); err != nil {
			return fmt.Errorf("%w: providers.ext[%q][%d]: %w", ErrInvalidManifest, contract, i, err)
		}
		if len(d.ParamsSchema) == 0 {
			continue
		}
		if err := contracts.ValidateSchemaDocument(d.ParamsSchema); err != nil {
			return fmt.Errorf("%w: providers.ext[%q][%d] (%s) params_schema: %w", ErrInvalidManifest, contract, i, d.ID, err)
		}
		if err := ValidateRuleParamsForm(d.ParamsSchema); err != nil {
			return fmt.Errorf("%w: providers.ext[%q][%d] (%s) params_schema: %w", ErrInvalidManifest, contract, i, d.ID, err)
		}
	}
	return nil
}

// ValidateRuleParamsForm 检查 params_schema 能被规则编辑器渲染成表单：顶层 type=object，
// 属性是标量（可带 enum），数量有限，不允许嵌套对象/数组。
func ValidateRuleParamsForm(schema json.RawMessage) error {
	var doc struct {
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(schema, &doc); err != nil {
		return err
	}
	if doc.Type != "object" {
		return fmt.Errorf("must have type \"object\"")
	}
	if len(doc.Properties) > maxRuleParamProps {
		return fmt.Errorf("declares %d properties, max %d", len(doc.Properties), maxRuleParamProps)
	}
	for name, rawProp := range doc.Properties {
		if !ruleParamNamePattern.MatchString(name) {
			return fmt.Errorf("property name %q is invalid", name)
		}
		var prop struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(rawProp, &prop); err != nil {
			return fmt.Errorf("property %q: %w", name, err)
		}
		switch prop.Type {
		case "string", "integer", "number", "boolean":
		default:
			return fmt.Errorf("property %q has unsupported form type %q (use string, integer, number or boolean)", name, prop.Type)
		}
	}
	return nil
}

// maxComposeTemplates 是单个应用可声明的写信模板数上限（配额）。
const maxComposeTemplates = 24

func validateComposeTemplateDecls(m *Manifest, decls []json.RawMessage) error {
	if len(decls) > maxComposeTemplates {
		return fmt.Errorf("%w: providers.ext[%q] declares %d templates, max %d", ErrInvalidManifest, plugingo.ProviderComposeTemplate, len(decls), maxComposeTemplates)
	}
	uiActions := make(map[string]struct{})
	if m.Providers != nil {
		for _, a := range m.Providers.UIActions {
			uiActions[a.ID] = struct{}{}
		}
	}
	for i, raw := range decls {
		var d struct {
			ID        string   `json:"id"`
			Kind      string   `json:"kind"`
			Subject   string   `json:"subject"`
			BodyText  string   `json:"body_text"`
			Action    string   `json:"action"`
			Variables []string `json:"variables"`
		}
		if err := decodeDecl(raw, &d); err != nil {
			return fmt.Errorf("%w: providers.ext[%q][%d]: %w", ErrInvalidManifest, plugingo.ProviderComposeTemplate, i, err)
		}
		prefix := fmt.Sprintf("providers.ext[%q][%d] (%s)", plugingo.ProviderComposeTemplate, i, d.ID)
		switch d.Kind {
		case "", "static":
			if strings.TrimSpace(d.BodyText) == "" {
				return fmt.Errorf("%w: %s: a static template requires body_text", ErrInvalidManifest, prefix)
			}
			if d.Action != "" {
				return fmt.Errorf("%w: %s: a static template must not set action", ErrInvalidManifest, prefix)
			}
		case "dynamic":
			if d.Action == "" {
				return fmt.Errorf("%w: %s: a dynamic template requires action (a providers.ui_actions id)", ErrInvalidManifest, prefix)
			}
			if _, ok := uiActions[d.Action]; !ok {
				return fmt.Errorf("%w: %s: action %q is not a declared providers.ui_actions id", ErrInvalidManifest, prefix, d.Action)
			}
		}
		for _, name := range pipelinetpl.PlaceholderNames(d.Subject + "\n" + d.BodyText) {
			if !slices.Contains(d.Variables, name) && !pipelinetpl.IsBuiltinVariable(name) {
				return fmt.Errorf("%w: %s: placeholder {{%s}} is not declared in variables", ErrInvalidManifest, prefix, name)
			}
		}
	}
	return nil
}

func validateAttachmentScanDecls(m *Manifest, decls []json.RawMessage) error {
	for i, raw := range decls {
		var d struct {
			Content bool `json:"content"`
		}
		if err := decodeDecl(raw, &d); err != nil {
			return fmt.Errorf("%w: providers.ext[%q][%d]: %w", ErrInvalidManifest, plugingo.ProviderAttachmentScan, i, err)
		}
		// 声明要读取附件内容的扫描器必须显式申请内容 scope；管理员批准 scope 之外还要单独授予内容访问。
		if d.Content && !manifestHasScope(m, contracts.ScopeAttachmentContent) {
			return fmt.Errorf("%w: providers.ext[%q][%d]: content requires scope %q",
				ErrInvalidManifest, plugingo.ProviderAttachmentScan, i, contracts.ScopeAttachmentContent)
		}
	}
	return nil
}
