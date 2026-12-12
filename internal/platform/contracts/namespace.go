package contracts

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// 事件 / 能力的开放注册命名空间规则（EX-28、§5.1.0、§5.5，M0）。
//
// 校验口径 =「内建表 ∪ 命名空间规则」：
//   - 自定义事件 ID 形如 plugin.<app_id>.<name>.v<N>，只能由 <app_id> 对应的应用在
//     清单可选字段 events_published[] 中声明；
//   - 自定义能力 ID 形如 cap:<app_id>.<name>@N，只能由 <app_id> 对应的应用在 provides[] 中声明；
//   - 应用不能发布内建（核心）事件、不能占用内建名，也不能使用他人的命名空间。
//
// 订阅他人的自定义事件时，安装期不要求发布方已安装（见 evaluateEventRefs 的保守策略）：
// 语法合法即「允许声明」，在注册表快照中无法确认发布方时记为 pending（休眠，不投递，
// 也不阻止安装），发布方已安装却未声明该事件则直接判定不兼容。

// 事件主体（EX-14 events_published[].subject）。
const (
	// EventSubjectMailbox 表示事件主体是某个邮箱（投递前按该邮箱复核应用启用范围）。
	EventSubjectMailbox = "mailbox"
	// EventSubjectAdmin 表示事件面向管理员（投递给具备权限的管理员）。
	EventSubjectAdmin = "admin"
)

const (
	extensionEventPrefix = "plugin."
	extensionCapPrefix   = "cap:"
	// MaxExtensionEventIDLen 限制自定义事件 ID 的总长度，与清单 Provider 声明的 ID 上限一致。
	MaxExtensionEventIDLen = 96
	maxEventNameLen        = 48
	maxEventNameSegments   = 4
	maxEventVersion        = 999
)

var (
	eventNameSegment   = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	eventVersionSuffix = regexp.MustCompile(`\.v([1-9][0-9]{0,5})$`)
	namespaceOwnerSeg  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	capVersionSuffix   = regexp.MustCompile(`@([1-9][0-9]{0,5})$`)

	// ErrInvalidNamespace 表示事件 / 能力的命名空间违规（伪造他人命名空间、占用内建名等）。
	ErrInvalidNamespace = errors.New("contracts: invalid extension namespace")

	// reservedEventOwners 是保留的应用 ID：以这些 ID 为命名空间的事件视为核心保留，
	// 既不能发布也不能订阅（防止伪装成核心事件）。
	reservedEventOwners = map[string]struct{}{"core": {}, "system": {}}
)

// PublishedEvent 是清单可选字段 events_published[] 的一项（EX-14、EX-28）。
type PublishedEvent struct {
	// Name 是事件名（不含 plugin.<app_id>. 前缀与 .v<N> 后缀），如 deal.won。
	// 也接受完整形式 plugin.<自己的 app_id>.<name>.v<N>，此时前缀必须是自己的命名空间。
	Name string `json:"name"`
	// Version 是事件版本 N（默认 1）。
	Version int `json:"version,omitempty"`
	// Subject 为 EventSubjectMailbox 或 EventSubjectAdmin。
	Subject string `json:"subject"`
	// Schema 是可选的载荷 JSON Schema（M0 子集，见 schema.go）。
	Schema json.RawMessage `json:"schema,omitempty"`
}

// ExtensionEventID 拼出自定义事件的完整 ID。
func ExtensionEventID(appID, name string, version int) string {
	if version <= 0 {
		version = 1
	}
	return extensionEventPrefix + appID + "." + name + ".v" + strconv.Itoa(version)
}

// ResolvePublishedEventID 校验 events_published 的一项并返回其完整事件 ID。
//
// 拒绝：占用内建事件名、他人命名空间、保留应用 ID、非法名称 / 版本 / 主体 / schema。
func ResolvePublishedEventID(appID string, e PublishedEvent) (string, error) {
	if _, reserved := reservedEventOwners[appID]; reserved || appID == "" {
		return "", fmt.Errorf("%w: application %q may not publish events", ErrInvalidNamespace, appID)
	}
	switch e.Subject {
	case EventSubjectMailbox, EventSubjectAdmin:
	default:
		return "", fmt.Errorf("events_published %q: subject must be %q or %q", e.Name, EventSubjectMailbox, EventSubjectAdmin)
	}
	if e.Version < 0 || e.Version > maxEventVersion {
		return "", fmt.Errorf("events_published %q: version must be in [1, %d]", e.Name, maxEventVersion)
	}
	name := strings.TrimSpace(e.Name)
	if name == "" {
		return "", errors.New("events_published requires a name")
	}
	if isBuiltinEventID(name) {
		return "", fmt.Errorf("%w: %q is a built-in core event and cannot be published by an application", ErrInvalidNamespace, name)
	}
	version := e.Version
	if strings.HasPrefix(name, extensionEventPrefix) {
		// 完整形式：必须恰好落在自己的命名空间内。
		ownPrefix := extensionEventPrefix + appID + "."
		if !strings.HasPrefix(name, ownPrefix) {
			return "", fmt.Errorf("%w: event %q is outside this application's namespace %q", ErrInvalidNamespace, name, ownPrefix+"*")
		}
		m := eventVersionSuffix.FindStringSubmatch(name)
		if m == nil {
			return "", fmt.Errorf("events_published %q: a fully qualified id must end with .v<N>", name)
		}
		fullVersion, _ := strconv.Atoi(m[1])
		if version != 0 && version != fullVersion {
			return "", fmt.Errorf("events_published %q: version %d conflicts with the id suffix .v%d", name, version, fullVersion)
		}
		version = fullVersion
		name = strings.TrimSuffix(strings.TrimPrefix(name, ownPrefix), m[0])
	}
	if err := validateEventName(name); err != nil {
		return "", fmt.Errorf("events_published %q: %w", e.Name, err)
	}
	id := ExtensionEventID(appID, name, version)
	if len(id) > MaxExtensionEventIDLen {
		return "", fmt.Errorf("events_published %q: event id %q exceeds %d characters", e.Name, id, MaxExtensionEventIDLen)
	}
	if isBuiltinEventID(id) {
		return "", fmt.Errorf("%w: %q collides with a built-in core event", ErrInvalidNamespace, id)
	}
	if len(strings.TrimSpace(string(e.Schema))) > 0 {
		if err := ValidateSchemaDocument(e.Schema); err != nil {
			return "", fmt.Errorf("events_published %q schema: %w", e.Name, err)
		}
	}
	return id, nil
}

func validateEventName(name string) error {
	if len(name) > maxEventNameLen {
		return fmt.Errorf("event name exceeds %d characters", maxEventNameLen)
	}
	if eventVersionSuffix.MatchString(name) {
		return errors.New("event name must not end with a version suffix; use the version field")
	}
	segments := strings.Split(name, ".")
	if len(segments) > maxEventNameSegments {
		return fmt.Errorf("event name has more than %d segments", maxEventNameSegments)
	}
	for _, seg := range segments {
		if !eventNameSegment.MatchString(seg) {
			return fmt.Errorf("event name segment %q must match [a-z][a-z0-9_]*", seg)
		}
	}
	if segments[0] == "core" {
		return fmt.Errorf("%w: event names may not start with the reserved segment \"core\"", ErrInvalidNamespace)
	}
	return nil
}

// isBuiltinEventID 判断 id 是否为核心内建事件 ID。
func isBuiltinEventID(id string) bool {
	_, ok := builtinEventIDSet[id]
	return ok
}

// IsExtensionEventID 判断 id 在语法上是否为自定义事件 ID（plugin.<app_id>.<name>.v<N>），
// 不检查发布方是否存在。保留应用 ID（core、system）的命名空间不算自定义事件。
func IsExtensionEventID(id string) bool {
	_, ok := splitExtensionEventID(id)
	return ok
}

// splitExtensionEventID 返回 "<app_id>.<name>"（owner 与 name 之间的歧义由调用方用已知应用 ID 消解）。
func splitExtensionEventID(id string) (string, bool) {
	if len(id) > MaxExtensionEventIDLen || !strings.HasPrefix(id, extensionEventPrefix) {
		return "", false
	}
	m := eventVersionSuffix.FindStringSubmatch(id)
	if m == nil {
		return "", false
	}
	body := strings.TrimSuffix(strings.TrimPrefix(id, extensionEventPrefix), m[0])
	segments := strings.Split(body, ".")
	if len(segments) < 2 {
		return "", false
	}
	if _, reserved := reservedEventOwners[segments[0]]; reserved {
		return "", false
	}
	for _, seg := range segments {
		if !namespaceOwnerSeg.MatchString(seg) {
			return "", false
		}
	}
	return body, true
}

// HasEventNamespace 判断自定义事件 id 是否属于应用 appID 的命名空间。
func HasEventNamespace(id, appID string) bool {
	body, ok := splitExtensionEventID(id)
	if !ok || appID == "" {
		return false
	}
	rest, found := strings.CutPrefix(body, appID+".")
	if !found || rest == "" {
		return false
	}
	return validateEventName(rest) == nil
}

// IsExtensionCapabilityID 判断 id 在语法上是否为自定义能力 ID（cap:<app_id>.<name>@N）。
func IsExtensionCapabilityID(id string) bool {
	body, ok := strings.CutPrefix(id, extensionCapPrefix)
	if !ok {
		return false
	}
	m := capVersionSuffix.FindStringSubmatch(body)
	if m == nil {
		return false
	}
	segments := strings.Split(strings.TrimSuffix(body, m[0]), ".")
	if len(segments) < 2 {
		return false
	}
	for _, seg := range segments {
		if !namespaceOwnerSeg.MatchString(seg) {
			return false
		}
	}
	return true
}

// HasCapabilityNamespace 判断自定义能力 id 是否属于应用 appID 的命名空间。
func HasCapabilityNamespace(id, appID string) bool {
	if appID == "" || !IsExtensionCapabilityID(id) {
		return false
	}
	body := strings.TrimPrefix(id, extensionCapPrefix)
	rest, found := strings.CutPrefix(body, appID+".")
	if !found {
		return false
	}
	m := capVersionSuffix.FindStringSubmatch(rest)
	if m == nil {
		return false
	}
	for _, seg := range strings.Split(strings.TrimSuffix(rest, m[0]), ".") {
		if !eventNameSegment.MatchString(seg) {
			return false
		}
	}
	return true
}

// ValidateProvidedCapability 校验 provides[] 中的一项能力 ID：
// 内建能力原样放行（是否存在由 EvaluatePlugin 判断），以 cap: 开头的必须属于 appID 的命名空间。
func ValidateProvidedCapability(appID, id string) error {
	if !strings.HasPrefix(id, extensionCapPrefix) {
		return nil
	}
	if !IsExtensionCapabilityID(id) {
		return fmt.Errorf("%w: capability %q must look like cap:<app_id>.<name>@N", ErrInvalidNamespace, id)
	}
	if !HasCapabilityNamespace(id, appID) {
		return fmt.Errorf("%w: capability %q is outside this application's namespace cap:%s.*", ErrInvalidNamespace, id, appID)
	}
	return nil
}
