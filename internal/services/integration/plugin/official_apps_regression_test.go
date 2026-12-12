package plugin

// M0 回归基线（实施计划 M0「回归基线」、设计 §5.14）：
// 三个官方应用（external-mail / telegram-bot / urmail-ai）必须「零改动」通过 M0。
//
// 本测试以 testdata/official_apps/<id>.manifest.json（取自官方应用仓库 plugins/<id>/manifest.json
// 的真实 v5 清单）为夹具，对每个清单运行：
//   - ParseManifest（严格解析，含 providers / routes / ticks 等全部校验）；
//   - evaluateManifestCompat → contracts.EvaluatePlugin（对当前核心版本与构建默认版本）；
//   - Provider / UI 插槽 / AI 任务 / 事件 / 宿主能力对核心注册表的引用解析；
//   - 与黄金文件 testdata/official_apps_golden.json 逐项比较（声明了哪些 providers / hooks /
//     scopes / host_capabilities 等）。
//
// 其它改动注册表或清单解析的变更若让官方应用的结果发生变化，这里会立即失败。
// 有意变更时用 `URMAIL_UPDATE_GOLDEN=1 go test ./internal/services/integration/plugin -run TestOfficialAppsGolden`
// 重新生成黄金文件，并在评审中逐项确认差异。

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

var officialAppIDs = []string{"external-mail", "telegram-bot", "urmail-ai"}

// regressionCoreVersion 固定用于黄金文件的核心版本，避免随 VERSION 变动而抖动。
const regressionCoreVersion = "2.6.0"

const goldenPath = "testdata/official_apps_golden.json"

// officialAppSnapshot 是黄金文件中每个官方应用的稳定快照。
type officialAppSnapshot struct {
	ID            string `json:"id"`
	Version       string `json:"version"`
	SchemaVersion int    `json:"schema_version"`
	Publisher     string `json:"publisher"`
	Runtime       string `json:"runtime,omitempty"`

	Compatibility *CompatibilityManifest `json:"compatibility"`
	CompatReport  compatReportSnapshot   `json:"compat_report"`

	HostCapabilities []string `json:"host_capabilities"`
	Provides         []string `json:"provides"`
	Scopes           []string `json:"scopes"`
	DelegatedScopes  []string `json:"delegated_scopes"`
	Events           []string `json:"events"`
	AllowedHosts     []string `json:"allowed_hosts"`
	Routes           []string `json:"routes"`
	Ticks            []string `json:"ticks"`
	Actions          []string `json:"actions"`

	Hooks        []contracts.HookCompatSpec  `json:"hooks"`
	BackendHooks []contracts.BackendHookSpec `json:"backend_hooks"`

	// Providers 是清单中 providers 块的原样规范化形式；CallableContracts 为需要宿主导出的契约。
	Providers         *contracts.Providers `json:"providers"`
	CallableContracts []string             `json:"callable_contracts"`
	ProviderAccess    []string             `json:"provider_access"`
}

type compatReportSnapshot struct {
	Compatible      bool                       `json:"compatible"`
	WarningUntested bool                       `json:"warning_untested"`
	FailedContracts []contracts.FailedContract `json:"failed_contracts"`
}

func officialAppFixturePath(id string) string {
	return filepath.Join("testdata", "official_apps", id+".manifest.json")
}

func loadOfficialAppManifest(t *testing.T, id string) (Manifest, []byte) {
	t.Helper()
	raw, err := os.ReadFile(officialAppFixturePath(id))
	if err != nil {
		t.Fatalf("read official app fixture %s: %v", id, err)
	}
	m, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest(%s) must keep accepting the official manifest unchanged: %v", id, err)
	}
	return m, raw
}

func nonNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

func buildOfficialAppSnapshot(t *testing.T, m Manifest) officialAppSnapshot {
	t.Helper()
	core := contracts.CurrentCoreContracts(regressionCoreVersion)
	report := evaluateManifestCompat(core, m)
	snap := m.PermissionSnapshot()

	ticks := make([]string, 0, len(m.Ticks))
	for _, tk := range m.Ticks {
		ticks = append(ticks, tk.Name+"@"+tk.Interval)
	}
	actions := make([]string, 0, len(m.Actions))
	for _, a := range m.Actions {
		actions = append(actions, a.ID)
	}

	out := officialAppSnapshot{
		ID:            m.ID,
		Version:       m.Version,
		SchemaVersion: m.SchemaVersion,
		Publisher:     m.Publisher,
		Compatibility: m.Compatibility,
		CompatReport: compatReportSnapshot{
			Compatible:      report.Compatible,
			WarningUntested: report.WarningUntested,
			FailedContracts: nonNil(report.FailedContracts),
		},
		HostCapabilities: nonNil(m.HostCapabilities),
		Provides:         nonNil(m.Provides),
		Scopes:           nonNil(m.Scopes),
		DelegatedScopes:  nonNil(m.DelegatedScopes),
		Events:           nonNil(m.DeclaredEvents()),
		AllowedHosts:     nonNil(m.AllowedHosts),
		Routes:           nonNil(snap.Routes),
		Ticks:            ticks,
		Actions:          actions,
		Hooks:            nonNil(snap.Hooks),
		BackendHooks:     nonNil(snap.BackendHooks),
		Providers:        m.Providers,
		ProviderAccess:   nonNil(snap.ProviderAccess),
	}
	if m.Providers != nil {
		out.CallableContracts = nonNil(m.Providers.CallableContracts())
	} else {
		out.CallableContracts = []string{}
	}
	return out
}

func marshalGolden(t *testing.T, snaps map[string]officialAppSnapshot) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(snaps); err != nil {
		t.Fatalf("marshal golden: %v", err)
	}
	return buf.Bytes()
}

// TestOfficialAppsGolden 将三个官方清单的解析与兼容性评估结果与黄金文件逐字节比较。
func TestOfficialAppsGolden(t *testing.T) {
	snaps := make(map[string]officialAppSnapshot, len(officialAppIDs))
	for _, id := range officialAppIDs {
		m, _ := loadOfficialAppManifest(t, id)
		snaps[id] = buildOfficialAppSnapshot(t, m)
	}
	got := marshalGolden(t, snaps)

	if os.Getenv("URMAIL_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(goldenPath, got, 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
		t.Logf("golden file %s regenerated", goldenPath)
		return
	}
	want, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden (generate with URMAIL_UPDATE_GOLDEN=1): %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("official app snapshot drifted from %s.\n"+
			"If the change is intentional, review the diff and regenerate with URMAIL_UPDATE_GOLDEN=1.\n--- got ---\n%s", goldenPath, got)
	}
}

// TestOfficialAppsPassCurrentCore 以断言形式表达「官方应用零改动通过」，
// 不依赖黄金文件，因此即便黄金文件被误更新也能兜底。
func TestOfficialAppsPassCurrentCore(t *testing.T) {
	cores := map[string]contracts.CoreContracts{
		"pinned " + regressionCoreVersion: contracts.CurrentCoreContracts(regressionCoreVersion),
	}
	// 仓库当前 VERSION 文件对应的核心：升级版本号后官方应用仍须通过（包含 2.x 内的后续小版本）。
	if raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "VERSION")); err == nil {
		if v := strings.TrimSpace(string(raw)); v != "" {
			cores["VERSION file "+v] = contracts.CurrentCoreContracts(v)
		}
	}
	for _, id := range officialAppIDs {
		m, _ := loadOfficialAppManifest(t, id)
		if m.SchemaVersion != contracts.AppPlatformManifestVersion {
			t.Errorf("%s: schema_version = %d, want %d", id, m.SchemaVersion, contracts.AppPlatformManifestVersion)
		}
		if m.Publisher != OfficialPublisher {
			t.Errorf("%s: publisher = %q, want %q", id, m.Publisher, OfficialPublisher)
		}
		for name, core := range cores {
			report := evaluateManifestCompat(core, m)
			if !report.Compatible {
				t.Errorf("%s on core %s: incompatible: %+v", id, name, report.FailedContracts)
			}
			if report.WarningUntested {
				t.Logf("%s on core %s: tested_up_to warning (informational)", id, name)
			}
			resolveManifestAgainstRegistry(t, id, m, core)
		}
	}
}

// resolveManifestAgainstRegistry 检查清单声明的 provider 契约 / UI 插槽 / AI 任务是否存在于核心注册表且未移除。
func resolveManifestAgainstRegistry(t *testing.T, id string, m Manifest, core contracts.CoreContracts) {
	t.Helper()
	if m.Providers == nil {
		return
	}
	for _, c := range m.Providers.CallableContracts() {
		if e, ok := core.Providers[c]; !ok || e.State == contracts.StateRemoved {
			t.Errorf("%s: provider contract %q missing/removed in core registry (state=%q)", id, c, e.State)
		}
	}
	for _, a := range m.Providers.UIActions {
		if e, ok := core.UIActions[a.Point]; !ok || e.State == contracts.StateRemoved {
			t.Errorf("%s: ui action point %q missing/removed in core registry", id, a.Point)
		}
	}
	for _, task := range m.Providers.AITasks {
		if e, ok := core.AITasks[task.TaskType]; !ok || e.State == contracts.StateRemoved {
			t.Errorf("%s: ai task %q missing/removed in core registry", id, task.TaskType)
		}
	}
}

// TestOfficialAppsDeclaredSurfaces 钉住三个应用的关键声明面，
// 便于在黄金文件之外获得更直观的失败信息。
func TestOfficialAppsDeclaredSurfaces(t *testing.T) {
	for _, id := range officialAppIDs {
		m, _ := loadOfficialAppManifest(t, id)
		if len(m.HostCapabilities) == 0 {
			t.Errorf("%s: official app must declare host_capabilities", id)
		}
		if m.Providers == nil {
			t.Errorf("%s: official v5 app must declare providers", id)
		}
		// 官方应用不使用已退役的 v4 机制。
		if len(m.BackendHooks) != 0 {
			t.Errorf("%s: backend_hooks are retired in v5 but declared: %+v", id, m.BackendHooks)
		}
		if m.Frontend != nil {
			t.Errorf("%s: legacy frontend block must not be declared by v5 official apps", id)
		}
	}

	// 个案断言：三个应用各自的核心承诺。
	ai, _ := loadOfficialAppManifest(t, "urmail-ai")
	if ai.Providers == nil || len(ai.Providers.AITasks) == 0 {
		t.Error("urmail-ai must keep declaring ai_tasks providers")
	}
	tg, _ := loadOfficialAppManifest(t, "telegram-bot")
	if tg.Providers == nil || len(tg.Providers.NotificationChannels) == 0 || len(tg.Providers.EventSubscriptions) == 0 {
		t.Error("telegram-bot must keep declaring notification_channels and event_subscriptions")
	}
	if len(tg.Routes) == 0 {
		t.Error("telegram-bot must keep declaring its webhook routes")
	}
	em, _ := loadOfficialAppManifest(t, "external-mail")
	if em.Providers == nil || len(em.Providers.Sources) == 0 || len(em.Providers.Navigation) == 0 {
		t.Error("external-mail must keep declaring sources and nav providers")
	}
}

// TestOfficialAppsPermissionDiffAgainstPreviousGeneration 以 testdata/official_upgrade 中上一代（v4, prev）
// 清单为已安装版本、当前 v5 清单为目标，确认权限差异计算仍可运行并记录扩权结论。
// 扩权的策略性断言由 official_upgrade_test 覆盖；这里只作为注册表 / 快照规则变动时的运行安全网。
func TestOfficialAppsPermissionDiffAgainstPreviousGeneration(t *testing.T) {
	for _, id := range officialAppIDs {
		prev := loadOfficialPrev(t, id)
		next, _ := loadOfficialAppManifest(t, id)
		diff := contracts.ComputePermissionDiff(prev.PermissionSnapshot(), next.PermissionSnapshot())
		t.Logf("%s: v4(prev)->v5(current) permission expansion=%v", id, diff.HasExpansion())
	}
}

// TestOfficialAppsFixtureMatchesSiblingWorkspace：若同级官方应用仓库在位，
// 对 dist/*.urplug 内真实打包的清单同样做解析 + 兼容性断言；夹具与 plugins/<id> 的漂移与
// 签名状态仅作信息性提示（dist 可能是旧构建 / 开发签名），不使测试失败。
func TestOfficialAppsFixtureMatchesSiblingWorkspace(t *testing.T) {
	root := filepath.Join("..", "..", "..", "..", "..", "plugins")
	if _, err := os.Stat(root); err != nil {
		t.Skip("sibling plugins workspace not present")
	}
	for _, id := range officialAppIDs {
		fixture, err := os.ReadFile(officialAppFixturePath(id))
		if err != nil {
			t.Fatal(err)
		}
		live, err := os.ReadFile(filepath.Join(root, id, "manifest.json"))
		if err != nil {
			t.Logf("%s: no sibling manifest: %v", id, err)
			continue
		}
		if !jsonEqual(fixture, live) {
			t.Logf("NOTICE %s: fixture differs from ../plugins/%s/manifest.json; refresh the fixture and golden if the official app changed", id, id)
		}
		archive, err := os.ReadFile(filepath.Join(root, id, "dist", id+".urplug"))
		if err != nil {
			continue
		}
		pkg, err := UnpackArchive(archive)
		if err != nil {
			t.Logf("%s: dist archive not readable: %v", id, err)
			continue
		}
		// 已打包清单（可能是较旧的构建）也必须仍被严格解析且兼容当前核心。
		packed, err := ParseManifest(pkg.ManifestRaw)
		if err != nil {
			t.Errorf("%s: manifest inside dist/%s.urplug no longer parses: %v", id, id, err)
		} else if report := evaluateManifestCompat(contracts.CurrentCoreContracts(regressionCoreVersion), packed); !report.Compatible {
			t.Errorf("%s: packed manifest %s incompatible with core %s: %+v", id, packed.Version, regressionCoreVersion, report.FailedContracts)
		}
		if !jsonEqual(fixture, pkg.ManifestRaw) {
			t.Logf("NOTICE %s: fixture differs from the manifest inside dist/%s.urplug", id, id)
		}
		if err := VerifyArchiveSignature(pkg, OfficialPublicKeyB64); err != nil {
			t.Logf("%s: dist archive is not signed by the official key (dev build?): %v", id, err)
		}
	}
}

func jsonEqual(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}
