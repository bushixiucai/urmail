package telemetry

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/goccy/go-yaml"
)

type prometheusRuleFile struct {
	Groups []struct {
		Name  string `yaml:"name"`
		Rules []struct {
			Alert       string            `yaml:"alert"`
			Expr        string            `yaml:"expr"`
			For         string            `yaml:"for"`
			Labels      map[string]string `yaml:"labels"`
			Annotations map[string]string `yaml:"annotations"`
		} `yaml:"rules"`
	} `yaml:"groups"`
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

func TestPrometheusRulesAndDashboardLinks(t *testing.T) {
	root := repoRoot(t)

	// Load provisioned Grafana dashboard UIDs.
	dashboardFiles, err := filepath.Glob(filepath.Join(root, "compose/grafana/provisioning/dashboards-json/*.json"))
	if err != nil {
		t.Fatal(err)
	}
	validDashboards := make(map[string]bool, len(dashboardFiles))
	for _, f := range dashboardFiles {
		raw, readErr := os.ReadFile(f)
		if readErr != nil {
			t.Fatal(readErr)
		}
		var doc struct {
			UID string `json:"uid"`
		}
		if err = json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if doc.UID != "" {
			validDashboards["/d/"+doc.UID] = true
		}
	}
	if len(validDashboards) == 0 {
		t.Fatal("expected at least one Grafana dashboard UID")
	}

	seenAlerts := make(map[string]string)
	ruleFiles := []string{
		"compose/prometheus/rules/urmail-minimal.yml",
		"compose/prometheus/rules/urmail-core.yml",
	}
	for _, rel := range ruleFiles {
		raw, readErr := os.ReadFile(filepath.Join(root, rel))
		if readErr != nil {
			t.Fatal(readErr)
		}
		var parsed prometheusRuleFile
		if err = yaml.Unmarshal(raw, &parsed); err != nil {
			t.Fatalf("%s: yaml unmarshal: %v", rel, err)
		}
		if len(parsed.Groups) == 0 {
			t.Fatalf("%s: expected at least one rule group", rel)
		}
		for _, g := range parsed.Groups {
			for _, r := range g.Rules {
				if r.Alert == "" {
					t.Fatalf("%s: rule missing alert name", rel)
				}
				if prev, dup := seenAlerts[r.Alert]; dup {
					t.Fatalf("duplicate alert %q in %s and %s", r.Alert, prev, rel)
				}
				seenAlerts[r.Alert] = rel

				if strings.TrimSpace(r.Annotations["summary"]) == "" {
					t.Fatalf("%s: %s missing summary annotation", rel, r.Alert)
				}
				if strings.TrimSpace(r.Annotations["description"]) == "" {
					t.Fatalf("%s: %s missing description annotation", rel, r.Alert)
				}
				dashPath := r.Annotations["dashboard_path"]
				if !validDashboards[dashPath] {
					t.Fatalf("%s: %s dashboard_path %q does not match any provisioned Grafana dashboard", rel, r.Alert, dashPath)
				}
				if r.Alert == "UrmailActiveAlert" {
					if _, hasSev := r.Labels["severity"]; hasSev {
						t.Fatalf("%s: UrmailActiveAlert must not override metric severity label", rel)
					}
				}
			}
		}
	}
}

func TestAlertmanagerTelegramTemplateRendering(t *testing.T) {
	root := repoRoot(t)
	tmplBytes, err := os.ReadFile(filepath.Join(root, "compose/alertmanager/telegram.tmpl"))
	if err != nil {
		t.Fatal(err)
	}

	tmpl, err := template.New("root").Parse(`{{ define "urmail.dashboard_base" }}https://mail.example.com/dashboard{{ end }}` + "\n" + string(tmplBytes))
	if err != nil {
		t.Fatalf("parse telegram.tmpl: %v", err)
	}

	type alertItem struct {
		Status      string
		Labels      map[string]string
		Annotations map[string]string
		StartsAt    time.Time
		EndsAt      time.Time
	}
	type templateData struct {
		Status       string
		CommonLabels map[string]string
		Alerts       []alertItem
	}

	now := time.Date(2026, 12, 6, 14, 42, 38, 0, time.FixedZone("CST", 8*3600))

	cases := []struct {
		name           string
		data           templateData
		wantSubstrings []string
		banSubstrings  []string
	}{
		{
			name: "firing_critical_with_html_escaping",
			data: templateData{
				Status:       "firing",
				CommonLabels: map[string]string{"alertname": "UrmailReconcileNotReady", "severity": "critical"},
				Alerts: []alertItem{{
					Status: "firing",
					Labels: map[string]string{"alertname": "UrmailReconcileNotReady", "severity": "critical", "kind": "telemetry_config_unready"},
					Annotations: map[string]string{
						"summary":        "邮件配置同步未就绪",
						"description":    "urmaild 配置收敛失败 <err & check>",
						"action":         "执行 urmailctl status",
						"dashboard_path": "/d/urmail-overview",
					},
					StartsAt: now,
				}},
			},
			wantSubstrings: []string{
				"🔴 <b>[严重告警] 邮件配置同步未就绪</b>",
				"&lt;err &amp; check&gt;",
				"<b>排查：</b>执行 urmailctl status",
				"https://mail.example.com/dashboard/d/urmail-overview",
				"https://mail.example.com/dashboard/alerting/list",
				"<code>UrmailReconcileNotReady · telemetry_config_unready</code>",
			},
			banSubstrings: []string{"/dashboard/graph", "instance="},
		},
		{
			name: "resolved_warning",
			data: templateData{
				Status:       "resolved",
				CommonLabels: map[string]string{"alertname": "UrmailBackupFailed", "severity": "warning"},
				Alerts: []alertItem{{
					Status: "resolved",
					Labels: map[string]string{"alertname": "UrmailBackupFailed", "severity": "warning", "category": "backup"},
					Annotations: map[string]string{
						"summary":        "最近一次自动备份失败",
						"description":    "urmaild 报告最近一次自动备份任务执行失败。",
						"action":         "前往控制台备份页面确认原因。",
						"dashboard_path": "/d/urmail-backup",
					},
					StartsAt: now.Add(-2 * time.Hour),
					EndsAt:   now,
				}},
			},
			wantSubstrings: []string{
				"🟢 <b>[已恢复] 最近一次自动备份失败</b>",
				"<b>恢复：</b>" + now.Local().Format("2006-01-02 15:04:05"),
				"https://mail.example.com/dashboard/d/urmail-backup",
				"<code>UrmailBackupFailed</code>",
			},
			banSubstrings: []string{"<b>排查：</b>", "/dashboard/graph", "instance="},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err = tmpl.ExecuteTemplate(&buf, "urmail.telegram.message", tc.data); err != nil {
				t.Fatalf("execute template: %v", err)
			}
			out := buf.String()
			for _, want := range tc.wantSubstrings {
				if !strings.Contains(out, want) {
					t.Fatalf("rendered output missing %q:\n%s", want, out)
				}
			}
			for _, ban := range tc.banSubstrings {
				if strings.Contains(out, ban) {
					t.Fatalf("rendered output must not contain %q:\n%s", ban, out)
				}
			}
		})
	}
}
