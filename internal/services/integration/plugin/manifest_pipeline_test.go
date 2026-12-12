package plugin

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

const pipelineFloor = ">=2.7.0 <3.0.0"

// pipeManifest 渲染一份 v5 清单；scopes / delegated 是 JSON 数组内容，hooks 是 hooks 数组内容。
func pipeManifest(floor, scopes, delegated, providers, hooks string) string {
	if floor != "" {
		floor = fmt.Sprintf(`,"urmail_version":%q`, floor)
	}
	h := ""
	if hooks != "" {
		h = fmt.Sprintf(`"hooks": [%s],`, hooks)
	}
	return fmt.Sprintf(`{
		"schema_version": 5, "id": "scanner", "version": "1.0.0",
		"compatibility": {"core_sdk": "^3.0.0", "host_abi": "^3.0.0"%s},
		"config_schema": {},
		"scopes": [%s],
		"delegated_scopes": [%s],
		%s
		"providers": {%s},
		"host_capabilities": []
	}`, floor, scopes, delegated, h, providers)
}

func TestManifestPipelineAcceptsValidDeclarations(t *testing.T) {
	cases := map[string]string{
		"after_store with snippet": pipeManifest(pipelineFloor, `"mail:read"`, `"mail:read","mail.snippet:read"`,
			`"ext": {"message.after_store@1": [{"id":"notify","include_snippet":true,"folders":["INBOX"]}]}`, ""),
		"rule condition and action with flat params": pipeManifest(pipelineFloor, `"mail.rules:extend"`, "",
			`"ext": {
				"mail.rule.condition@1": [{"id":"big","label_key":"k.big","params_schema":{"type":"object","properties":{"mb":{"type":"integer"},"mode":{"type":"string","enum":["a","b"]}}}}],
				"mail.rule.action@1": [{"id":"tag","label_key":"k.tag"}]
			}`, ""),
		"static compose template with builtin and declared vars": pipeManifest(pipelineFloor, `"compose:template"`, "",
			`"ext": {"mail.compose.template@1": [{"id":"hello","label_key":"k.hello","subject":"Hi {{name}}","body_text":"Dear {{name}}, today is {{date}}","variables":["name"]}]}`, ""),
		"attachment scanner with content": pipeManifest(pipelineFloor, `"attachment:scan","attachment:scan_content"`, "",
			`"ext": {"attachment.scan@1": [{"id":"av","modes":["inline","deferred"],"content":true,"max_bytes":1048576}]}`, ""),
		"archive export": pipeManifest(pipelineFloor, `"archive:export"`, "",
			`"ext": {"archive.export@1": [{"id":"s3","label_key":"k.s3","formats":["eml","mbox"],"include_attachments":true}]}`, ""),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseManifest([]byte(raw)); err != nil {
				t.Fatalf("ParseManifest: %v", err)
			}
		})
	}
}

func TestManifestPipelineRejectsViolations(t *testing.T) {
	cases := map[string]struct {
		raw  string
		want string
	}{
		"no urmail_version floor": {
			pipeManifest("", `"mail.rules:extend"`, "",
				`"ext": {"mail.rule.action@1": [{"id":"tag","label_key":"k.tag"}]}`, ""),
			"urmail_version",
		},
		"floor below 2.7.0": {
			pipeManifest(">=2.6.0 <3.0.0", `"mail.rules:extend"`, "",
				`"ext": {"mail.rule.action@1": [{"id":"tag","label_key":"k.tag"}]}`, ""),
			"2.7.0",
		},
		"after_store without delegated mail:read": {
			pipeManifest(pipelineFloor, `"mail:read"`, "",
				`"ext": {"message.after_store@1": [{"id":"notify"}]}`, ""),
			"delegated scope",
		},
		"snippet without delegated snippet scope": {
			pipeManifest(pipelineFloor, `"mail:read"`, `"mail:read"`,
				`"ext": {"message.after_store@1": [{"id":"notify","include_snippet":true}]}`, ""),
			"include_snippet",
		},
		"scanner content without content scope": {
			pipeManifest(pipelineFloor, `"attachment:scan"`, "",
				`"ext": {"attachment.scan@1": [{"id":"av","content":true}]}`, ""),
			"attachment:scan_content",
		},
		"nested params schema is not renderable": {
			pipeManifest(pipelineFloor, `"mail.rules:extend"`, "",
				`"ext": {"mail.rule.condition@1": [{"id":"big","label_key":"k","params_schema":{"type":"object","properties":{"o":{"type":"object"}}}}]}`, ""),
			"unsupported form type",
		},
		"too many params": {
			pipeManifest(pipelineFloor, `"mail.rules:extend"`, "",
				`"ext": {"mail.rule.condition@1": [{"id":"big","label_key":"k","params_schema":{"type":"object","properties":{`+manyProps(maxRuleParamProps+1)+`}}}]}`, ""),
			"properties",
		},
		"static template without body": {
			pipeManifest(pipelineFloor, `"compose:template"`, "",
				`"ext": {"mail.compose.template@1": [{"id":"hello","label_key":"k"}]}`, ""),
			"body_text",
		},
		"undeclared placeholder": {
			pipeManifest(pipelineFloor, `"compose:template"`, "",
				`"ext": {"mail.compose.template@1": [{"id":"hello","label_key":"k","body_text":"Hi {{secret}}"}]}`, ""),
			"not declared",
		},
		"dynamic template without ui action": {
			pipeManifest(pipelineFloor, `"compose:template"`, "",
				`"ext": {"mail.compose.template@1": [{"id":"hello","label_key":"k","kind":"dynamic","action":"gen"}]}`, ""),
			"ui_actions",
		},
		"export target without formats": {
			pipeManifest(pipelineFloor, `"archive:export"`, "",
				`"ext": {"archive.export@1": [{"id":"s3","label_key":"k"}]}`, ""),
			"formats",
		},
		"undeclared scope for rule extension": {
			pipeManifest(pipelineFloor, "", "",
				`"ext": {"mail.rule.action@1": [{"id":"tag","label_key":"k.tag"}]}`, ""),
			"scope",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseManifest([]byte(tc.raw))
			if err == nil {
				t.Fatal("expected the manifest to be rejected")
			}
			if !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("error must wrap ErrInvalidManifest: %v", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q should mention %q", err, tc.want)
			}
		})
	}
}

func TestManifestPipelineTemplateQuota(t *testing.T) {
	var decls []string
	for i := 0; i <= maxComposeTemplates; i++ {
		decls = append(decls, fmt.Sprintf(`{"id":"t%d","label_key":"k","body_text":"x"}`, i))
	}
	raw := pipeManifest(pipelineFloor, `"compose:template"`, "",
		`"ext": {"mail.compose.template@1": [`+strings.Join(decls, ",")+`]}`, "")
	if _, err := ParseManifest([]byte(raw)); err == nil || !strings.Contains(err.Error(), "max") {
		t.Fatalf("template quota must be enforced, got %v", err)
	}
}

func TestManifestPipelineAttachmentHookNeedsScopeAndFloor(t *testing.T) {
	hook := `{"stage":"attachment.scan@1","priority":10}`
	if _, err := ParseManifest([]byte(pipeManifest(pipelineFloor, "", "", "", hook))); err == nil ||
		!strings.Contains(err.Error(), "attachment:scan") {
		t.Fatalf("hook without scope must be rejected: %v", err)
	}
	if _, err := ParseManifest([]byte(pipeManifest("", `"attachment:scan"`, "", "", hook))); err == nil {
		t.Fatal("hook without floor must be rejected")
	}
}

func manyProps(n int) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = fmt.Sprintf(`"p%d":{"type":"string"}`, i)
	}
	return strings.Join(parts, ",")
}
