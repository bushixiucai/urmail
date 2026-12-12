package contracts

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

// M5 可写来源契约：source.calendar.sync@1 / source.contacts.sync@1（设计文档 §11、SY-04）。
// 两个契约都走开放契约注册表（描述符 + providers.ext），不改 13 个内建 Provider 契约，
// 也不改 source.calendar@1 / source.contacts@1（只读镜像契约冻结）。

// SyncMinCoreVersion 是首个理解可写来源契约的核心版本（日历与通讯录共用；发版统一为 2.7.0）。
// 声明它们的清单必须声明 compatibility.urmail_version 下限不低于该版本，旧核心的 Catalog 才会过滤掉它们。
// 契约可用 ≠ 功能开启：contacts 链路的 direction<>'pull' 另受 URMAIL_SYNC_CONTACTS_WRITABLE 约束。
const SyncMinCoreVersion = "2.7.0"

// 可写来源使用的 scope（均为高风险：清单升级新增它们会出现在权限差异里并要求重新批准）。
const (
	ScopeSourceCalendarRead  = "source.calendar:read"
	ScopeSourceCalendarWrite = plugingo.ScopeSourceCalendarWrite
	ScopeSourceContactsRead  = "source.contacts:read"
	ScopeSourceContactsWrite = plugingo.ScopeSourceContactsWrite
)

// SyncExport 是两个契约共用的 WASM 导出函数名。
const SyncExport = "on_source_sync"

const (
	// SyncMaxBatch 是声明里 max_batch 与 fetch keys 的上限。
	SyncMaxBatch = plugingo.SourceSyncMaxBatch
	// SyncMaxItemBytes 是声明里 item_max_bytes 的上限（256 KiB）。
	SyncMaxItemBytes = plugingo.SourceSyncMaxItemBytes
	// SyncMaxOpsPerMinute 是声明里 max_ops_per_minute 的硬上限（核心另有每链路 120 次/分）。
	SyncMaxOpsPerMinute = 600
)

const syncDeclSchema = `{
  "type": "object",
  "required": ["id", "source_id"],
  "additionalProperties": false,
  "properties": {
    "id": {"type": "string", "pattern": "^[a-z][a-z0-9_]{0,39}$"},
    "source_id": {"type": "string", "minLength": 1, "maxLength": 96, "pattern": "^[A-Za-z0-9._:/@-]+$"},
    "features": {"type": "array", "maxItems": 4, "items": {"type": "string", "enum": ["changes", "etag", "delete", "multiget"]}},
    "max_batch": {"type": "integer", "minimum": 1, "maximum": 50},
    "max_ops_per_minute": {"type": "integer", "minimum": 1, "maximum": 600},
    "item_max_bytes": {"type": "integer", "minimum": 1, "maximum": 262144}
  }
}`

// SyncContractIDs 是 M5 新增的两个契约 ID（声明在 providers.ext 下）。
func SyncContractIDs() []string {
	return []string{plugingo.ProviderCalendarSync, plugingo.ProviderContactsSync}
}

// IsSyncContract 报告 id 是否是 M5 可写来源契约。
func IsSyncContract(id string) bool { return slices.Contains(SyncContractIDs(), id) }

// SyncContractKind 返回可写来源契约对应的来源种类（"calendar" / "contacts"）；非该契约返回 false。
func SyncContractKind(id string) (string, bool) {
	switch id {
	case plugingo.ProviderCalendarSync:
		return "calendar", true
	case plugingo.ProviderContactsSync:
		return "contacts", true
	}
	return "", false
}

// SyncDescriptor 返回某来源种类的可写来源描述符（供调用方按种类取 scope 等）。
func SyncDescriptor(kind string) (ContractDescriptor, bool) {
	for _, d := range syncDescriptors() {
		if k, _ := SyncContractKind(d.ID); k == kind {
			return d, true
		}
	}
	return ContractDescriptor{}, false
}

// syncDescriptors 返回 M5 契约描述符：两个都是 callable，共用导出 on_source_sync，
// 每次调用上限 20 秒（引擎另有每次运行 90 秒预算）。scope 天然「声明即申请」。
func syncDescriptors() []ContractDescriptor {
	return []ContractDescriptor{
		{
			ID: plugingo.ProviderCalendarSync, Kind: ContractKindProvider, Mode: ContractModeCallable,
			Export: SyncExport, TimeoutMS: 20000, Scopes: []string{ScopeSourceCalendarWrite},
			DeclarationSchema: json.RawMessage(syncDeclSchema), Status: StateActive,
		},
		{
			ID: plugingo.ProviderContactsSync, Kind: ContractKindProvider, Mode: ContractModeCallable,
			Export: SyncExport, TimeoutMS: 20000, Scopes: []string{ScopeSourceContactsWrite},
			DeclarationSchema: json.RawMessage(syncDeclSchema), Status: StateActive,
		},
	}
}

// ErrSyncFloor 表示清单使用了可写来源契约却没有声明足够高的 urmail_version 下限。
var ErrSyncFloor = errors.New("contracts: manifest uses writable source contracts newer than its urmail_version floor")

// ValidateSyncFloor 校验使用了可写来源契约（used 非空）的清单声明了不低于 SyncMinCoreVersion 的下限。
// providers.ext 本身需要的 NewFieldsMinCoreVersion（2.7.0）更低，由 ValidateNewFieldsFloor 另行把关；两者取更严者。
// used 为空时恒通过。
func ValidateSyncFloor(urmailVersionRange string, used []string) error {
	if len(used) == 0 {
		return nil
	}
	list := strings.Join(used, ", ")
	if strings.TrimSpace(urmailVersionRange) == "" {
		return fmt.Errorf("%w: %s require compatibility.urmail_version \">=%s\" or higher", ErrSyncFloor, list, SyncMinCoreVersion)
	}
	ok, err := RangeExcludesBelow(urmailVersionRange, SyncMinCoreVersion)
	if err != nil {
		return fmt.Errorf("compatibility.urmail_version %q: %w", urmailVersionRange, err)
	}
	if !ok {
		return fmt.Errorf("%w: %s require compatibility.urmail_version to exclude cores older than %s (got %q)",
			ErrSyncFloor, list, SyncMinCoreVersion, urmailVersionRange)
	}
	return nil
}

// SyncDecls 解析 providers.ext[contract]（contract 须为 SyncContractIDs 之一）。
// 无法解析的条目被跳过（清单校验已拒绝它们）。
func (p Providers) SyncDecls(contract string) []plugingo.SourceSyncDecl {
	if !IsSyncContract(contract) {
		return nil
	}
	raws := p.Ext[contract]
	out := make([]plugingo.SourceSyncDecl, 0, len(raws))
	for _, raw := range raws {
		var d plugingo.SourceSyncDecl
		if err := json.Unmarshal(raw, &d); err != nil || d.ID == "" {
			continue
		}
		out = append(out, d)
	}
	return out
}

// UsesSync 报告应用是否声明了任何可写来源契约。
func (p Providers) UsesSync() bool {
	for _, id := range SyncContractIDs() {
		if len(p.Ext[id]) > 0 {
			return true
		}
	}
	return false
}

// 可写来源声明的权限条目（SY-04 安全绑定）：管理员批准必须绑定到「哪个来源、哪些能力」，
// 否则同一 id 的声明把 source_id 改指到另一个来源、新增 features 或提升速率上限都会绕过重新批准。
//
// 条目是集合语义（与 PermissionDiff 的 diffStrings 一致）：每个绑定 / 能力 / 额度档位各占一个条目，
// 因此扩大 = 出现新条目 = 需要重新批准；收窄 = 条目只减不增 = 不要求重新批准。
// 如果把整个声明哈希成一个条目，纯收窄也会产生新条目而被误判为权限扩大，所以不用整体哈希。
//
// 条目形态（<src> 为 url.QueryEscape(source_id)，避免 source_id 中的 ":" 造成条目歧义）：
//
//	ext:<contract>:<id>                    沿用既有的声明 id 条目（改 id 仍需重新批准）
//	sync:<contract>:<src>                  来源绑定（含该契约 scope 授予的写入 / 回写能力）
//	sync:<contract>:<src>:feature:<f>      每个 features 项（delete 即远端删除能力）
//	sync:<contract>:<src>:ops>=<step>      速率额度档位（累积）
//	sync:<contract>:<src>:batch>=<step>    max_batch 档位（累积）
//	sync:<contract>:<src>:bytes>=<step>    item_max_bytes 档位（累积）
//
// 额度按档位向上取整后累积发条目：值落入更高档位才算扩大，同档位内的微调不要求重新批准。

const (
	// 声明省略额度时取宿主默认（核心每链路 120 次/分、批 50、单条 256 KiB），省略与显式写默认值等价。
	syncDefaultOpsPerMinute = 120
	syncDefaultBatch        = SyncMaxBatch
	syncDefaultItemBytes    = SyncMaxItemBytes
)

var (
	// 核心另有每链路 120 次/分的硬上限，高于 120 的声明值在效果上与 120 同档。
	syncOpsLadder   = []int{10, 30, 60, 120}
	syncBatchLadder = []int{1, 10, 25, 50}
	syncBytesLadder = []int{4 << 10, 16 << 10, 64 << 10, 128 << 10, 256 << 10}
)

// syncAccessEntries 返回可写来源声明的权限条目；contract 不是可写来源契约或声明无法解析时 ok 为 false
// （调用方回落到通用 ext 条目，保证不被静默忽略）。
func syncAccessEntries(contract string, raw json.RawMessage) (entries []string, ok bool) {
	if !IsSyncContract(contract) {
		return nil, false
	}
	var d plugingo.SourceSyncDecl
	if json.Unmarshal(raw, &d) != nil || d.ID == "" || d.SourceID == "" {
		return nil, false
	}
	base := "sync:" + contract + ":" + url.QueryEscape(d.SourceID)
	entries = append(entries, "ext:"+contract+":"+d.ID, base)
	features := slices.Clone(d.Features)
	slices.Sort(features)
	for _, f := range slices.Compact(features) {
		entries = append(entries, base+":feature:"+f)
	}
	entries = appendLadder(entries, base+":ops>=", syncOpsLadder, d.MaxOpsPerMinute, syncDefaultOpsPerMinute)
	entries = appendLadder(entries, base+":batch>=", syncBatchLadder, d.MaxBatch, syncDefaultBatch)
	entries = appendLadder(entries, base+":bytes>=", syncBytesLadder, d.ItemMaxBytes, syncDefaultItemBytes)
	return entries, true
}

// appendLadder 追加 ladder 中不超过 value 所在档位上界的所有档位条目（累积）。value<=0 取 def。
func appendLadder(entries []string, prefix string, ladder []int, value, def int) []string {
	if value <= 0 {
		value = def
	}
	for _, step := range ladder {
		entries = append(entries, prefix+strconv.Itoa(step))
		if value <= step {
			break
		}
	}
	return entries
}
