package plugin

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/bushixiucai/urmail/internal/domain/collections"
	"github.com/bushixiucai/urmail/internal/domain/dsl"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// 纯声明式应用（runtime:"declarative"，EX-08 / EX-30，设计 §5.12）的清单。
//
// 声明式应用没有任何可执行内容：没有 wasm、没有 HTTP / 沙箱路由、没有 allowed_hosts、
// 没有远程传输、没有 iframe 页面。它只是一份 JSON，由核心渲染（DSL）与执行（集合 CRUD、
// 白名单操作、提醒）。因此它走独立的安装轨：应用 ID 恒为 local.<slug>，发布者恒为 local，
// 不要求 plugin.wasm 与签名，但仍复用 digest、PermissionDiff、reconciler 与审计。
//
// 校验与上下文无关（不读数据库），安装期与运行期口径一致；所有问题以 DeclarativeIssue 列表返回，
// 便于控制台在「导入（dry-run）」时一次展示全部错误。

// 声明式应用的固定取值。
const (
	// RuntimeDeclarative 是清单 runtime 字段的唯一合法取值。
	RuntimeDeclarative = "declarative"
	// LocalPublisher 是自建（未签名）应用的保留发布者。官方 / 受信发布者不得使用，声明式应用只能使用它。
	LocalPublisher = "local"
	// LocalAppIDPrefix 是自建应用 ID 的保留命名空间前缀。
	LocalAppIDPrefix = "local."
	// InstallSourceDeclarative 是 integration.plugins.install_source 中自建应用的来源标记。
	InstallSourceDeclarative = "declarative_import"
)

// 声明式清单的数量 / 体积上限（超出即拒绝，不做截断）。
const (
	MaxDeclarativeManifestBytes    = 256 << 10
	MaxDeclarativeViews            = 32
	MaxDeclarativeForms            = 32
	MaxDeclarativeFormFields       = 32
	MaxDeclarativeNav              = 16
	MaxDeclarativeWidgets          = 8
	MaxDeclarativeOperations       = 64
	MaxDeclarativeReminders        = 8
	MaxDeclarativeNotificationSrcs = 8
	MaxDeclarativeDSLBytesPerView  = 64 << 10
	MaxDeclarativeDSLNodesPerView  = 500
	MaxDeclarativeDSLNodes         = 3000
	maxDeclarativeLabelRunes       = 80
	maxDeclarativeTemplateRunes    = 200
	maxDeclarativeReminderLead     = 30 * 24 * 60 // 分钟
)

// 白名单操作的种类。
const (
	OpCollectionInsert     = "collection.insert"
	OpCollectionUpdate     = "collection.update"
	OpCollectionDelete     = "collection.delete"
	OpWorkspaceTaskCreate  = "workspace.task.create"
	OpWorkspaceTaskUpdate  = "workspace.task.update"
	OpWorkspaceNoteCreate  = "workspace.note.create"
	OpWorkspaceNoteUpdate  = "workspace.note.update"
	OpWorkspaceEventCreate = "workspace.event.create"
	OpWorkspaceEventUpdate = "workspace.event.update"
	OpNotify               = "notify"
	OpNavigate             = "navigate"
	OpOpenComposer         = "open_composer"
)

// 提醒的通知对象。
const (
	ReminderNotifyOwner  = "owner"
	ReminderNotifyScoped = "scoped"
)

// DeclarativeWorkspaceOp 描述一个 core:workspace@1 白名单操作到 pluginapi 的映射。
type DeclarativeWorkspaceOp struct {
	// APIOp 是 pluginapi 的操作名。
	APIOp string
	// Scope 是成员委托 scope。
	Scope string
	// Fields 是允许客户端 / 固定值写入的载荷键（其余一律拒绝；owner、目标邮箱等永不可写）。
	Fields []string
	// NeedsID 表示更新类操作必须带记录 id（不受 fields 限制，由 pluginapi 校验归属）。
	NeedsID bool
}

var declarativeWorkspaceOps = map[string]DeclarativeWorkspaceOp{
	OpWorkspaceTaskCreate:  {APIOp: "tasks.create", Scope: "workspace.tasks:write", Fields: []string{"title", "description", "priority", "due_at"}},
	OpWorkspaceTaskUpdate:  {APIOp: "tasks.update", Scope: "workspace.tasks:write", Fields: []string{"title", "description", "priority", "due_at", "status"}, NeedsID: true},
	OpWorkspaceNoteCreate:  {APIOp: "notes.create", Scope: "workspace.notes:write", Fields: []string{"title", "content_md", "space_id"}},
	OpWorkspaceNoteUpdate:  {APIOp: "notes.update", Scope: "workspace.notes:write", Fields: []string{"title", "content_md"}, NeedsID: true},
	OpWorkspaceEventCreate: {APIOp: "calendar.events.create", Scope: "workspace.calendar:write", Fields: []string{"summary", "description", "location", "starts_at", "ends_at", "all_day", "timezone", "reminders"}},
	OpWorkspaceEventUpdate: {APIOp: "calendar.events.update", Scope: "workspace.calendar:write", Fields: []string{"summary", "description", "location", "starts_at", "ends_at", "all_day", "timezone", "reminders"}, NeedsID: true},
}

// DeclarativeWorkspaceOpFor 返回工作台白名单操作的映射；非工作台操作返回 false。
func DeclarativeWorkspaceOpFor(kind string) (DeclarativeWorkspaceOp, bool) {
	op, ok := declarativeWorkspaceOps[kind]
	if ok {
		op.Fields = slices.Clone(op.Fields)
	}
	return op, ok
}

// composerFields 是 open_composer 允许预填的字段（只预填草稿，永不发送）。
var composerFields = []string{"to", "cc", "subject", "body"}

// DeclarativeView 是一个 DSL 视图。
type DeclarativeView struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	// DSL 是 DSL v1 文档（internal/domain/dsl）。数据源（data）、过滤、排序、聚合与动作都写在文档里，
	// 服务端按已批准的文档逐项核对客户端请求，绝不信任客户端自述的集合或过滤字段。
	DSL json.RawMessage `json:"dsl"`
}

// DeclarativeFormField 是表单字段（落到操作允许写入的字段）。
type DeclarativeFormField struct {
	Name     string `json:"name"`
	Label    string `json:"label,omitempty"`
	Type     string `json:"type,omitempty"`
	Required bool   `json:"required,omitempty"`
}

// DeclarativeForm 是一个表单，提交即执行 operation。
type DeclarativeForm struct {
	ID        string                 `json:"id"`
	Title     string                 `json:"title"`
	Operation string                 `json:"operation"`
	Fields    []DeclarativeFormField `json:"fields"`
}

// DeclarativeNavItem 是应用导航项（挂载整页视图）。
type DeclarativeNavItem struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Icon  string `json:"icon,omitempty"`
	View  string `json:"view"`
	Order int    `json:"order,omitempty"`
}

// DeclarativeWidget 是工作台首页小组件（挂载视图）。
type DeclarativeWidget struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	View  string `json:"view"`
	Size  string `json:"size,omitempty"`
}

// DeclarativeSearch 声明哪些集合参与统一搜索（匹配其 searchable 字段）。
type DeclarativeSearch struct {
	Collections []string `json:"collections"`
}

// DeclarativeNotificationSource 声明应用的通知类型。
type DeclarativeNotificationSource struct {
	Type            string   `json:"type"`
	Label           string   `json:"label,omitempty"`
	DefaultChannels []string `json:"default_channels,omitempty"`
}

// DeclarativeReminder 是声明式提醒（EX-27）：按记录的日期字段提前生成站内通知。
// 不含条件与动作链，无法触发写入或外发。
type DeclarativeReminder struct {
	ID         string `json:"id"`
	Collection string `json:"collection"`
	DateField  string `json:"date_field"`
	// Lead 是提前量：<n>m / <n>h / <n>d。
	Lead string `json:"lead"`
	// TitleTemplate 是受限插值：只允许 {字段名}（集合 schema 顶层标量字段），值由核心转义。
	TitleTemplate string `json:"title_template"`
	// Notify 是 owner（记录所有者）或 scoped（记录可见范围内、已启用并授权的成员）。
	Notify string `json:"notify"`
	// NotificationType 是 notification_sources 中声明的类型；缺省为 reminder.<id>。
	NotificationType string `json:"notification_type,omitempty"`
}

// DeclarativeOperation 是白名单操作。
type DeclarativeOperation struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Collection 用于集合操作。
	Collection string `json:"collection,omitempty"`
	// Fields 是允许客户端提供的字段；Fixed 是服务端强制写入的值（不可被客户端覆盖）。
	Fields []string                   `json:"fields,omitempty"`
	Fixed  map[string]json.RawMessage `json:"fixed,omitempty"`
	// Visibility 是 collection.insert 新记录的可见性（owner 或 app，缺省取集合允许的最保守模式）。
	Visibility string `json:"visibility,omitempty"`
	// NotificationType / Title 用于 notify（只通知操作者本人）。
	NotificationType string `json:"notification_type,omitempty"`
	Title            string `json:"title,omitempty"`
	// Target 用于 navigate（视图 ID）。
	Target string `json:"target,omitempty"`
}

// IsDeclarative 报告清单是否为纯声明式应用。
func (m Manifest) IsDeclarative() bool { return m.Runtime == RuntimeDeclarative }

// IsLocalAppID 报告 ID 是否落在自建应用保留命名空间。
func IsLocalAppID(id string) bool { return strings.HasPrefix(id, LocalAppIDPrefix) }

var (
	localAppIDPattern   = regexp.MustCompile(`^local\.[a-z0-9][a-z0-9-]{0,40}$`)
	declarativeIDToken  = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)
	reminderLeadPattern = regexp.MustCompile(`^([1-9][0-9]{0,4})([mhd])$`)
	templateFieldRef    = regexp.MustCompile(`\{([^{}]*)\}`)
	notificationTypeTok = regexp.MustCompile(`^[a-z][a-z0-9_.]{0,47}$`)
)

// IsValidAppID 报告 id 是否是合法应用 ID：标准 slug，或自建应用的 local.<slug>。
// 服务层（读取 / 启停 / 回滚 / AppAccess）用它代替 pluginIDPattern；.urplug 清单解析仍只接受标准 slug，
// 所以官方 / Catalog 包永远无法声明 local. 命名空间。
func IsValidAppID(id string) bool {
	return pluginIDPattern.MatchString(id) || localAppIDPattern.MatchString(id)
}

// IsValidLocalAppID 报告 id 是否是合法的 local.<slug>。
func IsValidLocalAppID(id string) bool { return localAppIDPattern.MatchString(id) }

// DeclarativeIssue 是一条校验问题（路径 + 机器码 + 说明）。DSL 校验的 Issue 同样映射为它。
type DeclarativeIssue struct {
	Path    string `json:"path"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// DeclarativeValidationError 携带完整的问题列表；errors.Is(err, ErrInvalidManifest) 为真。
type DeclarativeValidationError struct{ Issues []DeclarativeIssue }

// Error implements error。
func (e *DeclarativeValidationError) Error() string {
	if e == nil || len(e.Issues) == 0 {
		return ErrInvalidManifest.Error()
	}
	parts := make([]string, 0, len(e.Issues))
	for i, is := range e.Issues {
		if i == 5 {
			parts = append(parts, fmt.Sprintf("… and %d more", len(e.Issues)-5))
			break
		}
		if is.Path != "" {
			parts = append(parts, is.Path+": "+is.Message)
		} else {
			parts = append(parts, is.Message)
		}
	}
	return ErrInvalidManifest.Error() + ": " + strings.Join(parts, "; ")
}

// Unwrap implements errors.Is / As 链。
func (e *DeclarativeValidationError) Unwrap() error { return ErrInvalidManifest }

// DeclarativeIssues 从错误中提取问题列表；非校验错误返回 nil。
func DeclarativeIssues(err error) []DeclarativeIssue {
	var ve *DeclarativeValidationError
	if errors.As(err, &ve) {
		return ve.Issues
	}
	return nil
}

// 问题机器码。
const (
	IssueInvalidJSON     = "invalid_json"
	IssueUnknownField    = "unknown_field"
	IssueForbiddenField  = "forbidden_field"
	IssueExecutable      = "executable_content"
	IssueInvalidID       = "invalid_id"
	IssueInvalidValue    = "invalid_value"
	IssueLimitExceeded   = "limit_exceeded"
	IssueInvalidRef      = "invalid_reference"
	IssueFloor           = "version_floor"
	IssueUnsupportedSche = "unsupported_schema"
	IssueDuplicate       = "duplicate"
	IssueDSL             = "dsl_invalid"
)

// declarativeForbiddenKeys 是声明式清单顶层禁止出现的键及原因（执行能力一律拒绝）。
var declarativeForbiddenKeys = map[string]string{
	"wasm":                   "declarative apps cannot ship WebAssembly code",
	"routes":                 "declarative apps cannot declare http, static or sandbox routes",
	"allowed_hosts":          "declarative apps cannot make outbound network calls",
	"ticks":                  "declarative apps cannot declare ticks; use reminders",
	"hooks":                  "declarative apps cannot register pipeline hooks",
	"backend_hooks":          "declarative apps cannot register backend hooks",
	"providers":              "declarative apps cannot declare Provider contracts, remote transports or iframe pages",
	"frontend":               "declarative apps cannot ship a frontend",
	"console_menus":          "declarative apps cannot add console menus",
	"actions":                "use operations[] for whitelisted operations",
	"events":                 "declarative apps cannot subscribe to events",
	"provides":               "declarative apps cannot provide capabilities",
	"requires":               "declarative apps cannot call capabilities",
	"account_linking":        "declarative apps cannot link external accounts",
	"config_schema":          "declarative apps have no plugin configuration",
	"user_settings_schema":   "declarative apps have no user settings schema",
	"platform_config_schema": "declarative apps have no platform configuration",
	"scopes":                 "scopes are derived by the core from the declared operations",
	"delegated_scopes":       "delegated scopes are derived by the core from the declared operations",
	"host_capabilities":      "host capabilities are derived by the core from the declared features",
	"i18n":                   "declarative apps use literal labels",
}

// declarativeOnlyKeys 是只属于声明式清单的顶层键；ParseManifest（.urplug）遇到即拒绝。
var declarativeOnlyKeys = []string{
	"runtime", "views", "forms", "nav", "dashboard_widgets", "search", "notification_sources", "reminders", "operations",
}

// rejectDeclarativeOnlyKeys 让 wasm 清单路径拒绝声明式字段（严格解码会因为 Manifest 结构体
// 已含这些字段而放过它们）。runtime 已由 removedManifestKeys 单独报错，这里补全其余键。
func rejectDeclarativeOnlyKeys(raw []byte) error {
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil {
		return nil // 由严格解码报告
	}
	for _, k := range declarativeOnlyKeys {
		if k == "runtime" {
			continue
		}
		if _, ok := top[k]; ok {
			return fmt.Errorf("%w: field %q is only valid in declarative apps (runtime \"declarative\", imported by an administrator)", ErrInvalidManifest, k)
		}
	}
	return nil
}

// DeclarativeDigest 返回声明式清单的规范摘要 "sha256:<hex>"：对紧凑化（去空白）后的原始 JSON 取 SHA-256。
// 同一份内容的不同缩进得到同一摘要；键序 / 取值不同则摘要不同。
func DeclarativeDigest(raw []byte) (string, error) {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidManifest, err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// ParseDeclarativeManifest 解析并校验声明式清单；失败时返回 *DeclarativeValidationError。
// 不含 DSL 视图的文档级校验以外的上下文依赖（唯一性 / 冲突由安装服务检查）。
func ParseDeclarativeManifest(raw []byte) (Manifest, error) {
	m, issues := ValidateDeclarativeManifest(raw)
	if len(issues) > 0 {
		return Manifest{}, &DeclarativeValidationError{Issues: issues}
	}
	return m, nil
}

// declarativeValidator 累积问题。
type declarativeValidator struct {
	issues []DeclarativeIssue
}

func (v *declarativeValidator) add(path, code, format string, args ...any) {
	v.issues = append(v.issues, DeclarativeIssue{Path: path, Code: code, Message: fmt.Sprintf(format, args...)})
}

// ValidateDeclarativeManifest 校验声明式清单并返回规范化后的 Manifest 与问题列表（无问题时列表为空）。
// 返回的 Manifest 已推导 scopes / delegated_scopes / host_capabilities / compatibility.core_sdk。
func ValidateDeclarativeManifest(raw []byte) (Manifest, []DeclarativeIssue) {
	v := &declarativeValidator{}
	if len(bytes.TrimSpace(raw)) == 0 {
		v.add("", IssueInvalidJSON, "empty manifest")
		return Manifest{}, v.issues
	}
	if len(raw) > MaxDeclarativeManifestBytes {
		v.add("", IssueLimitExceeded, "manifest is %d bytes, max %d", len(raw), MaxDeclarativeManifestBytes)
		return Manifest{}, v.issues
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		v.add("", IssueInvalidJSON, "manifest is not a JSON object: %v", err)
		return Manifest{}, v.issues
	}
	keys := make([]string, 0, len(declarativeForbiddenKeys))
	for k := range declarativeForbiddenKeys {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, ok := top[k]; ok {
			v.add(k, IssueForbiddenField, "field %q is not allowed: %s", k, declarativeForbiddenKeys[k])
		}
	}
	var whole any
	if err := json.Unmarshal(raw, &whole); err == nil {
		v.scanExecutable("", whole)
	}
	if len(v.issues) > 0 {
		// 含执行能力 / 可执行内容的文档不再继续校验其余部分：先拒绝，避免对不可信结构做更多解释。
		return Manifest{}, v.issues
	}

	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode((*manifestFields)(&m)); err != nil {
		code := IssueInvalidJSON
		if strings.Contains(err.Error(), "unknown field") {
			code = IssueUnknownField
		}
		v.add("", code, "decode: %v", err)
		return Manifest{}, v.issues
	}
	if dec.More() {
		v.add("", IssueInvalidJSON, "trailing JSON data")
		return Manifest{}, v.issues
	}

	v.validateIdentity(&m)
	cols := v.validateCollections(&m)
	v.validateCompatibility(&m)
	ops := v.validateOperations(&m, cols)
	v.validateViews(&m, cols)
	v.validateForms(&m, ops)
	v.validateNavAndWidgets(&m)
	v.validateNotificationSources(&m)
	v.validateReminders(&m, cols)
	v.validateSearch(&m, cols)
	v.validateEvents(&m)
	v.validateOperationRefs(&m)
	if len(v.issues) > 0 {
		return Manifest{}, v.issues
	}
	deriveDeclarativeCapabilities(&m)
	if err := validateWorkspaceScopes(m.Scopes, m.DelegatedScopes); err != nil {
		v.add("", IssueInvalidValue, "%v", err)
	}
	if err := validateExtensionDeclarations(&m); err != nil {
		v.add("", IssueInvalidValue, "%v", err)
	}
	if len(v.issues) > 0 {
		return Manifest{}, v.issues
	}
	return m, nil
}

// executableKeyPattern 匹配事件处理器类键名（onclick / onload …，不含 on_submit 之类带下划线的合法名）。
var executableKeyPattern = regexp.MustCompile(`^on[a-z]+$`)

var executableKeys = map[string]struct{}{
	"html": {}, "innerhtml": {}, "outerhtml": {}, "script": {}, "scripts": {}, "js": {}, "javascript": {},
	"eval": {}, "function": {}, "iframe": {}, "srcdoc": {},
}

var executableValueFragments = []string{
	"<script", "</script", "javascript:", "vbscript:", "data:text/html", "<iframe", "<object", "<embed",
	"srcdoc=", "onerror=", "onload=", "onclick=", "<svg", "<style",
}

// scanExecutable 递归扫描整份文档：任何形似脚本、HTML、iframe、事件处理器的键或值一律拒绝
// （DSL 的 text / badge 本就不解析 HTML，这里是纵深防御，避免被渲染器误解释）。
func (v *declarativeValidator) scanExecutable(path string, node any) {
	switch t := node.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			p := joinPath(path, k)
			lk := strings.ToLower(k)
			if _, bad := executableKeys[lk]; bad || executableKeyPattern.MatchString(lk) {
				v.add(p, IssueExecutable, "key %q suggests executable or HTML content, which declarative apps cannot contain", k)
				continue
			}
			v.scanExecutable(p, t[k])
		}
	case []any:
		for i, c := range t {
			v.scanExecutable(fmt.Sprintf("%s[%d]", path, i), c)
		}
	case string:
		low := strings.ToLower(t)
		for _, frag := range executableValueFragments {
			if strings.Contains(low, frag) {
				v.add(path, IssueExecutable, "value contains %q, which declarative apps cannot contain", frag)
				return
			}
		}
	}
}

func joinPath(base, key string) string {
	if base == "" {
		return key
	}
	return base + "." + key
}

func (v *declarativeValidator) validateIdentity(m *Manifest) {
	if m.SchemaVersion != contracts.AppPlatformManifestVersion {
		v.add("schema_version", IssueUnsupportedSche, "schema_version must be %d", contracts.AppPlatformManifestVersion)
	}
	if m.Kind != "plugin" {
		v.add("kind", IssueInvalidValue, `kind must be "plugin"`)
	}
	if m.Runtime != RuntimeDeclarative {
		v.add("runtime", IssueInvalidValue, `runtime must be "declarative"`)
	}
	if !localAppIDPattern.MatchString(m.ID) {
		v.add("id", IssueInvalidID, "id %q must be local.<slug> (lowercase letters, digits and hyphens, 1-41 chars after local.)", m.ID)
	}
	if m.Publisher != LocalPublisher {
		v.add("publisher", IssueInvalidValue, `publisher must be "local" for declarative apps`)
	}
	if !versionPattern.MatchString(m.Version) {
		v.add("version", IssueInvalidValue, "invalid version %q", m.Version)
	} else if _, err := contracts.ParseSemVer(m.Version); err != nil {
		v.add("version", IssueInvalidValue, "version %q must be a semantic version", m.Version)
	}
	if strings.TrimSpace(m.Name) == "" || utf8.RuneCountInString(m.Name) > maxDeclarativeLabelRunes {
		v.add("name", IssueInvalidValue, "name is required (at most %d characters)", maxDeclarativeLabelRunes)
	}
	if utf8.RuneCountInString(m.Description) > 500 {
		v.add("description", IssueLimitExceeded, "description is at most 500 characters")
	}
	if m.Icon != "" && !iconTokenPattern.MatchString(m.Icon) {
		v.add("icon", IssueInvalidValue, "invalid icon token %q", m.Icon)
	}
	if len(m.Author) > 100 || len(m.License) > 64 {
		v.add("author", IssueLimitExceeded, "author / license are too long")
	}
}

func (v *declarativeValidator) validateCompatibility(m *Manifest) {
	c := m.Compatibility
	if c == nil {
		v.add("compatibility", IssueInvalidValue, "compatibility block with urmail_version is required")
		return
	}
	if c.HostABI != "" || c.HostAPI != "" {
		v.add("compatibility", IssueForbiddenField, "host_abi / host_api apply to WebAssembly plugins and cannot be declared")
	}
	if err := contracts.ValidateDeclarativeFloor(c.UrmailVersion); err != nil {
		v.add("compatibility.urmail_version", IssueFloor, "%v", err)
	} else if err := contracts.ValidateRange(c.UrmailVersion); err != nil {
		v.add("compatibility.urmail_version", IssueInvalidValue, "%v", err)
	}
	if strings.TrimSpace(c.CoreSDK) == "" {
		// 声明式应用不关心 SDK 版本：推导为当前 SDK 的 minor 下限，供兼容评估使用。
		sdk, err := contracts.ParseSemVer(contracts.CurrentCoreSDK)
		if err == nil {
			c.CoreSDK = fmt.Sprintf(">=%d.%d.0", sdk.Major, sdk.Minor)
		}
	} else if err := contracts.ValidateRange(c.CoreSDK); err != nil {
		v.add("compatibility.core_sdk", IssueInvalidValue, "%v", err)
	}
	if err := contracts.ValidateUIContract(c.UIContract); err != nil {
		v.add("compatibility.ui_contract", IssueInvalidValue, "%v", err)
	}
	if c.TestedUpTo != "" {
		if _, err := contracts.ParseSemVer(c.TestedUpTo); err != nil {
			v.add("compatibility.tested_up_to", IssueInvalidValue, "%v", err)
		}
	}
	needsDSL := len(m.Views) > 0 || len(m.Forms) > 0 || len(m.DashboardWidgets) > 0 || len(m.Nav) > 0
	if needsDSL && strings.TrimSpace(c.DSL) == "" {
		v.add("compatibility.dsl", IssueInvalidValue, `compatibility.dsl (for example ">=1.0.0") is required when views, forms, nav or dashboard_widgets are declared`)
	}
	if c.DSL != "" {
		if err := contracts.ValidateRange(c.DSL); err != nil {
			v.add("compatibility.dsl", IssueInvalidValue, "%v", err)
		}
	}
}

// validateCollections 校验 collections[]，返回按名索引的解析结果（用于后续引用校验）。
func (v *declarativeValidator) validateCollections(m *Manifest) map[string]*collections.Collection {
	out := make(map[string]*collections.Collection)
	if len(m.Collections) == 0 {
		return out
	}
	if len(m.Collections) > collections.MaxCollectionsPerApp {
		v.add("collections", IssueLimitExceeded, "%d collections declared, max %d", len(m.Collections), collections.MaxCollectionsPerApp)
		return out
	}
	parsed, err := collections.ParseDeclarations(m.Collections)
	if err != nil {
		v.add("collections", IssueInvalidValue, "%v", err)
		return out
	}
	for _, c := range parsed {
		out[c.Name] = c
	}
	return out
}

func (v *declarativeValidator) checkLabel(path, value string, required bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		if required {
			v.add(path, IssueInvalidValue, "%s is required", path)
		}
		return
	}
	if utf8.RuneCountInString(value) > maxDeclarativeLabelRunes || !utf8.ValidString(value) || strings.ContainsAny(value, "\x00\r\n") {
		v.add(path, IssueInvalidValue, "%s must be 1-%d printable characters on one line", path, maxDeclarativeLabelRunes)
	}
}

func (v *declarativeValidator) validateOperations(m *Manifest, cols map[string]*collections.Collection) map[string]DeclarativeOperation {
	ops := make(map[string]DeclarativeOperation, len(m.Operations))
	if len(m.Operations) > MaxDeclarativeOperations {
		v.add("operations", IssueLimitExceeded, "%d operations declared, max %d", len(m.Operations), MaxDeclarativeOperations)
		return ops
	}
	for i := range m.Operations {
		op := &m.Operations[i]
		path := fmt.Sprintf("operations[%d]", i)
		if !declarativeIDToken.MatchString(op.ID) {
			v.add(path+".id", IssueInvalidID, "id %q must match %s", op.ID, declarativeIDToken)
			continue
		}
		if _, dup := ops[op.ID]; dup {
			v.add(path+".id", IssueDuplicate, "duplicate operation id %q", op.ID)
			continue
		}
		ops[op.ID] = *op
		switch op.Kind {
		case OpCollectionInsert, OpCollectionUpdate, OpCollectionDelete:
			c := cols[op.Collection]
			if c == nil {
				v.add(path+".collection", IssueInvalidRef, "collection %q is not declared in collections[]", op.Collection)
				continue
			}
			v.checkWritableFields(path, op, schemaFields(c), op.Kind != OpCollectionDelete)
			if op.Kind == OpCollectionInsert {
				switch op.Visibility {
				case "":
					op.Visibility = string(collections.VisibilityOwner)
					if !slices.Contains(c.Visibility, collections.VisibilityOwner) {
						op.Visibility = string(c.Visibility[0])
					}
				case string(collections.VisibilityOwner), string(collections.VisibilityApp):
				default:
					v.add(path+".visibility", IssueInvalidValue, "visibility must be owner or app")
				}
				if op.Visibility == string(collections.VisibilityScoped) {
					v.add(path+".visibility", IssueInvalidValue, "scoped records cannot be created by a declarative operation")
				} else if !slices.Contains(c.Visibility, collections.Visibility(op.Visibility)) {
					v.add(path+".visibility", IssueInvalidValue, "collection %q does not allow %q visibility", c.Name, op.Visibility)
				}
			} else if op.Visibility != "" {
				v.add(path+".visibility", IssueInvalidValue, "visibility is only valid for collection.insert")
			}
		case OpWorkspaceTaskCreate, OpWorkspaceTaskUpdate, OpWorkspaceNoteCreate, OpWorkspaceNoteUpdate, OpWorkspaceEventCreate, OpWorkspaceEventUpdate:
			spec := declarativeWorkspaceOps[op.Kind]
			if op.Collection != "" {
				v.add(path+".collection", IssueInvalidValue, "collection is not valid for %s", op.Kind)
			}
			v.checkWritableFields(path, op, spec.Fields, true)
		case OpNotify:
			v.checkLabel(path+".title", op.Title, true)
			if op.NotificationType == "" {
				v.add(path+".notification_type", IssueInvalidRef, "notification_type is required for notify")
			}
		case OpNavigate:
			if op.Target == "" {
				v.add(path+".target", IssueInvalidRef, "target view id is required for navigate")
			}
		case OpOpenComposer:
			v.checkWritableFields(path, op, composerFields, false)
		default:
			v.add(path+".kind", IssueInvalidValue, "unsupported operation kind %q", op.Kind)
		}
		if op.Kind != OpNotify && (op.NotificationType != "" || op.Title != "") {
			v.add(path, IssueInvalidValue, "notification_type / title are only valid for notify")
		}
		if op.Kind != OpNavigate && op.Target != "" {
			v.add(path+".target", IssueInvalidValue, "target is only valid for navigate")
		}
		ops[op.ID] = *op
	}
	return ops
}

// schemaFields 返回集合 schema 的顶层字段名。
func schemaFields(c *collections.Collection) []string {
	names := make([]string, 0, len(c.Schema.Root.Props))
	for name := range c.Schema.Root.Props {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// checkWritableFields 校验 fields / fixed 都在允许集合内，且二者不重叠。
func (v *declarativeValidator) checkWritableFields(path string, op *DeclarativeOperation, allowed []string, needFields bool) {
	if needFields && len(op.Fields) == 0 && len(op.Fixed) == 0 {
		v.add(path+".fields", IssueInvalidValue, "fields (or fixed) must list the fields this operation may write")
	}
	seen := map[string]bool{}
	for j, f := range op.Fields {
		if !slices.Contains(allowed, f) {
			v.add(fmt.Sprintf("%s.fields[%d]", path, j), IssueInvalidRef, "field %q is not writable by %s", f, op.Kind)
		}
		if seen[f] {
			v.add(fmt.Sprintf("%s.fields[%d]", path, j), IssueDuplicate, "duplicate field %q", f)
		}
		seen[f] = true
	}
	for f, val := range op.Fixed {
		if !slices.Contains(allowed, f) {
			v.add(path+".fixed."+f, IssueInvalidRef, "field %q is not writable by %s", f, op.Kind)
		}
		if seen[f] {
			v.add(path+".fixed."+f, IssueDuplicate, "field %q is both client-writable and fixed", f)
		}
		if !json.Valid(val) {
			v.add(path+".fixed."+f, IssueInvalidValue, "fixed value must be valid JSON")
		}
	}
}

// declarativeDSLOptions 构造 DSL 校验上下文：引用类校验严格，只认本清单声明的集合；
// invoke(ui_action) 只能指向 operations[]；没有 Provider / 导出 / 插槽 / 内置资源。
func declarativeDSLOptions(m *Manifest, cols map[string]*collections.Collection) dsl.ValidateOptions {
	known := make(map[string]dsl.CollectionInfo, len(cols))
	for name, c := range cols {
		known[name] = dsl.CollectionInfoFrom(c)
	}
	uiActions := make(map[string]bool, len(m.Operations))
	for _, op := range m.Operations {
		uiActions[op.ID] = true
	}
	return dsl.ValidateOptions{
		KnownCollections: known,
		KnownUIActions:   uiActions,
		AllowedSlots:     DeclarativeSlotPoints(),
		MaxNodes:         MaxDeclarativeDSLNodesPerView,
		MaxBytes:         MaxDeclarativeDSLBytesPerView,
	}
}

func (v *declarativeValidator) validateViews(m *Manifest, cols map[string]*collections.Collection) {
	if len(m.Views) > MaxDeclarativeViews {
		v.add("views", IssueLimitExceeded, "%d views declared, max %d", len(m.Views), MaxDeclarativeViews)
		return
	}
	seen := map[string]bool{}
	totalNodes := 0
	for i := range m.Views {
		view := &m.Views[i]
		path := fmt.Sprintf("views[%d]", i)
		if !declarativeIDToken.MatchString(view.ID) {
			v.add(path+".id", IssueInvalidID, "id %q must match %s", view.ID, declarativeIDToken)
			continue
		}
		if seen[view.ID] {
			v.add(path+".id", IssueDuplicate, "duplicate view id %q", view.ID)
			continue
		}
		seen[view.ID] = true
		v.checkLabel(path+".title", view.Title, true)
		if utf8.RuneCountInString(view.Description) > 300 {
			v.add(path+".description", IssueLimitExceeded, "description is at most 300 characters")
		}
		doc := bytes.TrimSpace(view.DSL)
		switch {
		case len(doc) == 0 || doc[0] != '{':
			v.add(path+".dsl", IssueInvalidValue, "dsl must be a JSON object (a DSL v1 document)")
		case len(doc) > MaxDeclarativeDSLBytesPerView:
			v.add(path+".dsl", IssueLimitExceeded, "dsl is %d bytes, max %d per view", len(doc), MaxDeclarativeDSLBytesPerView)
		default:
			nodes := countJSONObjects(doc)
			totalNodes += nodes
			if nodes > MaxDeclarativeDSLNodesPerView {
				v.add(path+".dsl", IssueLimitExceeded, "dsl has %d nodes, max %d per view", nodes, MaxDeclarativeDSLNodesPerView)
			}
			dslIssues := dsl.ValidateDocument(view.DSL, declarativeDSLOptions(m, cols))
			for _, is := range dslIssues {
				p := path + ".dsl" + is.Path
				code := is.Code
				if code == "" {
					code = IssueDSL
				}
				v.add(p, code, "%s", is.Message)
			}
			if len(dslIssues) == 0 {
				// DSL 允许 workspace 数据源，但声明式应用没有为之派生读取 scope：明确拒绝而不是静默放行。
				for _, name := range DSLForbiddenSources(view.DSL) {
					v.add(path+".dsl/data/"+name, IssueForbiddenField, "data source %q: declarative apps can only read their own collections", name)
				}
			}
		}
	}
	if totalNodes > MaxDeclarativeDSLNodes {
		v.add("views", IssueLimitExceeded, "views declare %d DSL nodes in total, max %d", totalNodes, MaxDeclarativeDSLNodes)
	}
}

// declarativeSlotPoints 是声明式视图可挂载的核心插槽（视图文档的顶层 `slot`）。
// 这些插槽由核心前端直接渲染 DSL 视图（面板或对话框），不经过任何应用代码；
// 上下文字段取自 sdk/ui-contract.json 的 uiSlots[].context（缺失字段为 null）。
// 不含 mail.message.row.badge（徽标需要 on_ui_action 批量协议）与 command.actions / settings.tabs。
var declarativeSlotPoints = []string{
	"mail.reading.sidebar", "mail.message.toolbar", "mail.message.banner",
	"contacts.card", "contacts.actions", "directory.person.card",
	"calendar.event.detail", "tasks.item.detail", "notes.note.sidebar", "home.widgets",
}

// DeclarativeSlotPoints 返回声明式视图允许挂载的插槽名（拷贝）。
func DeclarativeSlotPoints() []string { return slices.Clone(declarativeSlotPoints) }

// DeclarativeSlotView 是一个挂载到核心插槽的声明式视图。
type DeclarativeSlotView struct {
	ViewID string
	Title  string
	Slot   string
}

// DeclarativeSlotViews 返回清单里声明了 `slot` 的视图（按视图声明顺序）。仅声明式清单有意义。
func (m Manifest) DeclarativeSlotViews() []DeclarativeSlotView {
	if !m.IsDeclarative() {
		return nil
	}
	var out []DeclarativeSlotView
	for _, v := range m.Views {
		var head struct {
			Slot string `json:"slot"`
		}
		if json.Unmarshal(v.DSL, &head) != nil || head.Slot == "" || !slices.Contains(declarativeSlotPoints, head.Slot) {
			continue
		}
		out = append(out, DeclarativeSlotView{ViewID: v.ID, Title: v.Title, Slot: head.Slot})
	}
	return out
}

// DSLRange 返回 compatibility.dsl（nil 安全）。
func (c *CompatibilityManifest) DSLRange() string {
	if c == nil {
		return ""
	}
	return c.DSL
}

// countJSONObjects 统计文档里的 JSON 对象个数（DSL 节点数的保守上界）。
func countJSONObjects(doc []byte) int {
	var node any
	if json.Unmarshal(doc, &node) != nil {
		return 0
	}
	var walk func(any) int
	walk = func(n any) int {
		switch t := n.(type) {
		case map[string]any:
			c := 1
			for _, ch := range t {
				c += walk(ch)
			}
			return c
		case []any:
			c := 0
			for _, ch := range t {
				c += walk(ch)
			}
			return c
		}
		return 0
	}
	return walk(node)
}

func (v *declarativeValidator) validateForms(m *Manifest, ops map[string]DeclarativeOperation) {
	if len(m.Forms) > MaxDeclarativeForms {
		v.add("forms", IssueLimitExceeded, "%d forms declared, max %d", len(m.Forms), MaxDeclarativeForms)
		return
	}
	seen := map[string]bool{}
	for i, f := range m.Forms {
		path := fmt.Sprintf("forms[%d]", i)
		if !declarativeIDToken.MatchString(f.ID) || seen[f.ID] {
			v.add(path+".id", IssueInvalidID, "form id %q must be unique and match %s", f.ID, declarativeIDToken)
			continue
		}
		seen[f.ID] = true
		v.checkLabel(path+".title", f.Title, true)
		op, ok := ops[f.Operation]
		if !ok {
			v.add(path+".operation", IssueInvalidRef, "operation %q is not declared in operations[]", f.Operation)
			continue
		}
		if op.Kind == OpNotify || op.Kind == OpNavigate || op.Kind == OpCollectionDelete {
			v.add(path+".operation", IssueInvalidValue, "a form cannot submit %s", op.Kind)
			continue
		}
		if len(f.Fields) == 0 || len(f.Fields) > MaxDeclarativeFormFields {
			v.add(path+".fields", IssueLimitExceeded, "a form needs 1-%d fields", MaxDeclarativeFormFields)
		}
		for j, ff := range f.Fields {
			fp := fmt.Sprintf("%s.fields[%d]", path, j)
			if !slices.Contains(op.Fields, ff.Name) {
				v.add(fp+".name", IssueInvalidRef, "field %q is not writable by operation %q", ff.Name, op.ID)
			}
			v.checkLabel(fp+".label", ff.Label, false)
			if ff.Type != "" && !slices.Contains(formFieldTypes, ff.Type) {
				v.add(fp+".type", IssueInvalidValue, "unsupported form field type %q", ff.Type)
			}
		}
	}
}

var formFieldTypes = []string{"text", "textarea", "number", "select", "multiselect", "date", "datetime", "checkbox", "member", "contact", "mail_ref", "markdown"}

func (v *declarativeValidator) validateNavAndWidgets(m *Manifest) {
	views := map[string]bool{}
	for _, view := range m.Views {
		views[view.ID] = true
	}
	if len(m.Nav) > MaxDeclarativeNav {
		v.add("nav", IssueLimitExceeded, "%d nav items declared, max %d", len(m.Nav), MaxDeclarativeNav)
	} else {
		seen := map[string]bool{}
		for i, n := range m.Nav {
			path := fmt.Sprintf("nav[%d]", i)
			if !declarativeIDToken.MatchString(n.ID) || seen[n.ID] {
				v.add(path+".id", IssueInvalidID, "nav id %q must be unique and match %s", n.ID, declarativeIDToken)
				continue
			}
			seen[n.ID] = true
			v.checkLabel(path+".label", n.Label, true)
			if n.Icon != "" && !iconTokenPattern.MatchString(n.Icon) {
				v.add(path+".icon", IssueInvalidValue, "invalid icon token %q", n.Icon)
			}
			if !views[n.View] {
				v.add(path+".view", IssueInvalidRef, "view %q is not declared in views[]", n.View)
			}
		}
	}
	if len(m.DashboardWidgets) > MaxDeclarativeWidgets {
		v.add("dashboard_widgets", IssueLimitExceeded, "%d widgets declared, max %d", len(m.DashboardWidgets), MaxDeclarativeWidgets)
		return
	}
	seen := map[string]bool{}
	for i, w := range m.DashboardWidgets {
		path := fmt.Sprintf("dashboard_widgets[%d]", i)
		if !declarativeIDToken.MatchString(w.ID) || seen[w.ID] {
			v.add(path+".id", IssueInvalidID, "widget id %q must be unique and match %s", w.ID, declarativeIDToken)
			continue
		}
		seen[w.ID] = true
		v.checkLabel(path+".title", w.Title, true)
		if !views[w.View] {
			v.add(path+".view", IssueInvalidRef, "view %q is not declared in views[]", w.View)
		}
		switch w.Size {
		case "", "1x1", "2x1", "small", "medium", "large":
			// 1x1 / 2x1 是工作台首页的真实尺寸；small / medium / large 为早期写法，渲染时按 2x1 处理。
		default:
			v.add(path+".size", IssueInvalidValue, "size must be 1x1 or 2x1")
		}
	}
}

func (v *declarativeValidator) validateNotificationSources(m *Manifest) {
	if len(m.NotificationSources) > MaxDeclarativeNotificationSrcs {
		v.add("notification_sources", IssueLimitExceeded, "%d notification sources declared, max %d", len(m.NotificationSources), MaxDeclarativeNotificationSrcs)
		return
	}
	seen := map[string]bool{}
	for i := range m.NotificationSources {
		ns := &m.NotificationSources[i]
		path := fmt.Sprintf("notification_sources[%d]", i)
		if !notificationTypeTok.MatchString(ns.Type) || seen[ns.Type] {
			v.add(path+".type", IssueInvalidID, "type %q must be unique and match %s", ns.Type, notificationTypeTok)
			continue
		}
		seen[ns.Type] = true
		v.checkLabel(path+".label", ns.Label, false)
		for _, ch := range ns.DefaultChannels {
			if ch != "inapp" {
				v.add(path+".default_channels", IssueInvalidValue, "only the inapp channel is available to declarative apps")
			}
		}
	}
}

// ReminderNotificationType 返回提醒使用的通知类型（缺省 reminder.<id>）。
func ReminderNotificationType(r DeclarativeReminder) string {
	if r.NotificationType != "" {
		return r.NotificationType
	}
	return "reminder." + r.ID
}

// ParseReminderLead 把 1d / 2h / 30m 解析为分钟数。
func ParseReminderLead(lead string) (int, bool) {
	mm := reminderLeadPattern.FindStringSubmatch(lead)
	if mm == nil {
		return 0, false
	}
	n := 0
	for _, ch := range mm[1] {
		n = n*10 + int(ch-'0')
	}
	switch mm[2] {
	case "h":
		n *= 60
	case "d":
		n *= 24 * 60
	}
	if n < 1 || n > maxDeclarativeReminderLead {
		return 0, false
	}
	return n, true
}

// TemplateFields 返回 title_template 引用的字段名（按出现顺序）。
func TemplateFields(tpl string) []string {
	matches := templateFieldRef.FindAllStringSubmatch(tpl, -1)
	out := make([]string, 0, len(matches))
	for _, mm := range matches {
		out = append(out, mm[1])
	}
	return out
}

func (v *declarativeValidator) validateReminders(m *Manifest, cols map[string]*collections.Collection) {
	if len(m.Reminders) > MaxDeclarativeReminders {
		v.add("reminders", IssueLimitExceeded, "%d reminders declared, max %d", len(m.Reminders), MaxDeclarativeReminders)
		return
	}
	srcTypes := map[string]bool{}
	for _, ns := range m.NotificationSources {
		srcTypes[ns.Type] = true
	}
	seen := map[string]bool{}
	for i := range m.Reminders {
		r := &m.Reminders[i]
		path := fmt.Sprintf("reminders[%d]", i)
		if !declarativeIDToken.MatchString(r.ID) || seen[r.ID] {
			v.add(path+".id", IssueInvalidID, "reminder id %q must be unique and match %s", r.ID, declarativeIDToken)
			continue
		}
		seen[r.ID] = true
		c := cols[r.Collection]
		if c == nil {
			v.add(path+".collection", IssueInvalidRef, "collection %q is not declared in collections[]", r.Collection)
			continue
		}
		node := c.Schema.Root.Props[r.DateField]
		switch {
		case node == nil:
			v.add(path+".date_field", IssueInvalidRef, "field %q is not declared in the collection schema", r.DateField)
		case node.Kind != collections.KindString || (node.Format != collections.FormatDate && node.Format != collections.FormatDateTime):
			v.add(path+".date_field", IssueInvalidValue, "field %q must be a string with format date or date-time", r.DateField)
		case !slices.Contains(c.IndexedFields, r.DateField):
			v.add(path+".date_field", IssueInvalidValue, "field %q must be listed in an indexes[] entry so due reminders can be found", r.DateField)
		}
		if _, ok := ParseReminderLead(r.Lead); !ok {
			v.add(path+".lead", IssueInvalidValue, "lead must look like 30m, 2h or 1d (at most 30 days)")
		}
		tpl := strings.TrimSpace(r.TitleTemplate)
		if tpl == "" || utf8.RuneCountInString(tpl) > maxDeclarativeTemplateRunes || strings.ContainsAny(tpl, "\x00\r\n") {
			v.add(path+".title_template", IssueInvalidValue, "title_template is required (1-%d characters on one line)", maxDeclarativeTemplateRunes)
		} else {
			stripped := templateFieldRef.ReplaceAllString(tpl, "")
			if strings.ContainsAny(stripped, "{}") {
				v.add(path+".title_template", IssueInvalidValue, "only {field} placeholders are allowed (no nested or unbalanced braces)")
			}
			for _, f := range TemplateFields(tpl) {
				fnode := c.Schema.Root.Props[f]
				if fnode == nil || (fnode.Kind != collections.KindString && fnode.Kind != collections.KindNumber &&
					fnode.Kind != collections.KindInteger && fnode.Kind != collections.KindBoolean) {
					v.add(path+".title_template", IssueInvalidRef, "placeholder {%s} must name a top-level scalar field of collection %q", f, c.Name)
				}
			}
		}
		switch r.Notify {
		case ReminderNotifyOwner:
		case ReminderNotifyScoped:
			if !slices.Contains(c.Visibility, collections.VisibilityApp) && !slices.Contains(c.Visibility, collections.VisibilityScoped) {
				v.add(path+".notify", IssueInvalidValue, "notify \"scoped\" needs a collection that allows app or scoped visibility")
			}
		default:
			v.add(path+".notify", IssueInvalidValue, "notify must be owner or scoped")
		}
		if r.NotificationType != "" && !srcTypes[r.NotificationType] {
			v.add(path+".notification_type", IssueInvalidRef, "notification type %q is not declared in notification_sources[]", r.NotificationType)
		}
	}
}

func (v *declarativeValidator) validateSearch(m *Manifest, cols map[string]*collections.Collection) {
	if m.Search == nil {
		return
	}
	if len(m.Search.Collections) == 0 || len(m.Search.Collections) > collections.MaxCollectionsPerApp {
		v.add("search.collections", IssueInvalidValue, "search.collections must list 1-%d collections", collections.MaxCollectionsPerApp)
	}
	for i, name := range m.Search.Collections {
		c := cols[name]
		if c == nil {
			v.add(fmt.Sprintf("search.collections[%d]", i), IssueInvalidRef, "collection %q is not declared in collections[]", name)
			continue
		}
		if len(c.Searchable) == 0 {
			v.add(fmt.Sprintf("search.collections[%d]", i), IssueInvalidValue, "collection %q has no searchable fields", name)
		}
	}
}

func (v *declarativeValidator) validateEvents(m *Manifest) {
	if _, err := publishedEventIDs(m); err != nil {
		v.add("events_published", IssueInvalidValue, "%v", err)
	}
}

// validateOperationRefs 校验操作对视图 / 通知类型的引用（需要 views 与 notification_sources 已就位）。
func (v *declarativeValidator) validateOperationRefs(m *Manifest) {
	views := map[string]bool{}
	for _, view := range m.Views {
		views[view.ID] = true
	}
	srcTypes := map[string]bool{}
	for _, ns := range m.NotificationSources {
		srcTypes[ns.Type] = true
	}
	for i, op := range m.Operations {
		path := fmt.Sprintf("operations[%d]", i)
		switch op.Kind {
		case OpNavigate:
			if op.Target != "" && !views[op.Target] {
				v.add(path+".target", IssueInvalidRef, "view %q is not declared in views[]", op.Target)
			}
		case OpNotify:
			if op.NotificationType != "" && !srcTypes[op.NotificationType] {
				v.add(path+".notification_type", IssueInvalidRef, "notification type %q is not declared in notification_sources[]", op.NotificationType)
			}
		}
	}
}

// deriveDeclarativeCapabilities 由已校验的声明推导宿主能力与 scope：作者不能自行声明，
// 因此批准内容（PermissionSnapshot）恰好等于「这份文档实际要做的事」。
func deriveDeclarativeCapabilities(m *Manifest) {
	var caps, scopes []string
	add := func(list *[]string, s string) {
		if !slices.Contains(*list, s) {
			*list = append(*list, s)
		}
	}
	if len(m.Collections) > 0 {
		add(&caps, contracts.HostCapabilityCollections)
		add(&scopes, collectionsScopeRead)
	}
	writesCollections := false
	for _, op := range m.Operations {
		switch op.Kind {
		case OpCollectionInsert, OpCollectionUpdate, OpCollectionDelete:
			writesCollections = true
		case OpNotify:
			// 通知由核心创建，创建前要求收件人已授予读取 scope（见 workspace.CreateFromDeclarativeApp）。
			add(&caps, contracts.HostCapabilityCollections)
			add(&scopes, collectionsScopeRead)
		default:
			if spec, ok := declarativeWorkspaceOps[op.Kind]; ok {
				add(&caps, contracts.HostCapabilityWorkspace)
				add(&scopes, spec.Scope)
			}
		}
	}
	for _, view := range m.Views {
		if len(DSLCollectionWrites(view.DSL)) > 0 {
			writesCollections = true
			add(&caps, contracts.HostCapabilityCollections)
		}
	}
	if writesCollections {
		add(&scopes, collectionsScopeWrite)
	}
	if len(m.Reminders) > 0 {
		add(&caps, contracts.HostCapabilityJobs)
		add(&scopes, collectionsScopeRead)
		add(&caps, contracts.HostCapabilityCollections)
	}
	sort.Strings(caps)
	sort.Strings(scopes)
	m.HostCapabilities = caps
	m.Scopes = slices.Clone(scopes)
	if m.Scopes == nil {
		m.Scopes = []string{}
	}
	m.DelegatedScopes = scopes
}

// DSLWrite 是 DSL 文档里一个 submit_form(collection) 动作：对某集合的 create / update / delete。
type DSLWrite struct {
	Collection string
	Mode       string
}

// DSLCollectionWrites 扫描一份已通过校验的 DSL 文档里全部集合写入动作（去重、有序）。
// 它是批准内容的一部分：视图里的「保存」按钮同样需要管理员批准其写入范围。
func DSLCollectionWrites(doc json.RawMessage) []DSLWrite {
	var root any
	if json.Unmarshal(doc, &root) != nil {
		return nil
	}
	seen := map[DSLWrite]bool{}
	var walk func(n any, depth int)
	walk = func(n any, depth int) {
		if depth > 64 {
			return
		}
		switch x := n.(type) {
		case map[string]any:
			if t, _ := x["type"].(string); t == "submit_form" {
				if tgt, ok := x["target"].(map[string]any); ok {
					if kind, _ := tgt["kind"].(string); kind == "collection" {
						col, _ := tgt["collection"].(string)
						mode, _ := tgt["mode"].(string)
						if col != "" && mode != "" {
							seen[DSLWrite{Collection: col, Mode: mode}] = true
						}
					}
				}
			}
			for _, child := range x {
				walk(child, depth+1)
			}
		case []any:
			for _, child := range x {
				walk(child, depth+1)
			}
		}
	}
	walk(root, 0)
	out := make([]DSLWrite, 0, len(seen))
	for w := range seen {
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Collection != out[j].Collection {
			return out[i].Collection < out[j].Collection
		}
		return out[i].Mode < out[j].Mode
	})
	return out
}

// DSLForbiddenSources 返回声明式应用不可用的数据源名（kind 为 workspace / provider）。
func DSLForbiddenSources(doc json.RawMessage) []string {
	var root struct {
		Data map[string]struct {
			Kind string `json:"kind"`
		} `json:"data"`
	}
	if json.Unmarshal(doc, &root) != nil {
		return nil
	}
	var out []string
	for name, src := range root.Data {
		if src.Kind == "workspace" || src.Kind == "provider" {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// DeclarativeSnapshotEntries 返回声明式应用的集合与操作清单，作为 PermissionSnapshot 的条目。
func declarativeSnapshotEntries(m Manifest) (colls, ops []string) {
	for _, c := range m.Collections {
		colls = append(colls, c.Name)
	}
	for _, op := range m.Operations {
		entry := "op:" + op.ID + ":" + op.Kind
		if op.Collection != "" {
			entry += ":" + op.Collection
		}
		ops = append(ops, entry)
	}
	for _, r := range m.Reminders {
		ops = append(ops, "reminder:"+r.ID+":"+r.Collection+"."+r.DateField)
	}
	for _, view := range m.Views {
		for _, w := range DSLCollectionWrites(view.DSL) {
			ops = append(ops, "view:"+view.ID+":"+w.Collection+":"+w.Mode)
		}
	}
	sort.Strings(colls)
	sort.Strings(ops)
	return colls, ops
}

// FindView 返回视图声明。
func (m Manifest) FindView(id string) (DeclarativeView, bool) {
	for _, v := range m.Views {
		if v.ID == id {
			return v, true
		}
	}
	return DeclarativeView{}, false
}

// FindOperation 返回白名单操作声明。
func (m Manifest) FindOperation(id string) (DeclarativeOperation, bool) {
	for _, op := range m.Operations {
		if op.ID == id {
			return op, true
		}
	}
	return DeclarativeOperation{}, false
}

// FindReminder 返回提醒声明。
func (m Manifest) FindReminder(id string) (DeclarativeReminder, bool) {
	for _, r := range m.Reminders {
		if r.ID == id {
			return r, true
		}
	}
	return DeclarativeReminder{}, false
}

// FindNotificationSource 返回通知类型声明。
func (m Manifest) FindNotificationSource(typ string) (DeclarativeNotificationSource, bool) {
	for _, ns := range m.NotificationSources {
		if ns.Type == typ {
			return ns, true
		}
	}
	return DeclarativeNotificationSource{}, false
}

// DeclarativeNotificationTypes 返回应用可发出的全部通知类型：声明的 notification_sources，
// 加上未显式指定类型的提醒隐含的 reminder.<id>（站内默认开启）。
func (m Manifest) DeclarativeNotificationTypes() []DeclarativeNotificationSource {
	out := slices.Clone(m.NotificationSources)
	have := map[string]bool{}
	for _, ns := range out {
		have[ns.Type] = true
	}
	for _, r := range m.Reminders {
		typ := ReminderNotificationType(r)
		if !have[typ] {
			have[typ] = true
			out = append(out, DeclarativeNotificationSource{Type: typ, DefaultChannels: []string{"inapp"}})
		}
	}
	return out
}

// DeclarativeNotificationSourceFor 报告通知类型 typ 是否由应用声明（含提醒隐含类型）及站内默认是否开启。
func (m Manifest) DeclarativeNotificationSourceFor(typ string) (defaultInApp, declared bool) {
	for _, ns := range m.DeclarativeNotificationTypes() {
		if ns.Type == typ {
			return len(ns.DefaultChannels) == 0 || slices.Contains(ns.DefaultChannels, "inapp"), true
		}
	}
	return true, false
}
