package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// 声明式应用的独立安装轨道（EX-30，设计 §5.12）。
//
// 与 .urplug 轨道的区别只有「来源校验」：声明式应用没有包、没有签名，管理员粘贴 / 上传一份 JSON，
// 核心严格解析并推导出权限，由超级管理员 + Step-Up 批准。落库、版本历史、权限差异（PermissionDiff）、
// 升级暂存、对账、审计都复用既有机制：本文件只补「导入 → 批准」的门闩，不另起状态机。
//
// 安全不变量（任何一条被破坏都是缺陷）：
//   - ID 恒为 local.<slug>、发布者恒为 local、无签名；与 Catalog / 内建 / 已装应用冲突一律拒绝；
//   - 同一 ID 出现新摘要即新版本，运行中的应用继续跑旧版本，新版本暂存等待批准（不论权限是否扩大）；
//   - 批准必须带上预览时展示给管理员的摘要，摘要对不上（导入之后被替换）一律拒绝；
//   - 通用的启用 / 恢复 / 回滚 / 批准入口对 local.* 一律拒绝（ErrDeclarativeManaged），
//     因此不存在绕过摘要核对与 Step-Up 的路径。

// 声明式安装轨道的错误。
var (
	// ErrDeclarativeIDConflict 表示 ID 与 Catalog、内建或已装的非声明式应用冲突。
	ErrDeclarativeIDConflict = errors.New("plugin: declarative app id conflicts with an existing application")
	// ErrDeclarativeDigestMismatch 表示批准 / 确认导入时给出的摘要与实际待批准内容不一致。
	ErrDeclarativeDigestMismatch = errors.New("plugin: declarative manifest digest does not match")
	// ErrDeclarativeApprovalRequired 表示该操作会使应用获得未批准的权限，须先批准。
	ErrDeclarativeApprovalRequired = errors.New("plugin: declarative app version requires approval")
	// ErrNotDeclarative 表示目标不是声明式应用。
	ErrNotDeclarative = errors.New("plugin: not a declarative app")
)

// AppIDConflictChecker 报告 appID 是否被 Catalog 或其他非声明式来源占用；reason 非空表示冲突。
// 由网关注入（读取 Catalog 缓存索引）；已装应用与内建应用由服务自行检查。
type AppIDConflictChecker func(ctx context.Context, appID string) (reason string, err error)

// SetAppIDConflictChecker 注册 Catalog 冲突检查。
func (s *Service) SetAppIDConflictChecker(f AppIDConflictChecker) {
	if s == nil {
		return
	}
	s.appIDConflictChecker = f
}

// DeclarativePreview 是「导入（dry-run）」的结果：不写任何数据。
type DeclarativePreview struct {
	Valid  bool               `json:"valid"`
	Issues []DeclarativeIssue `json:"issues"`
	// 以下字段仅在 Valid 时填充。
	AppID    string `json:"app_id,omitempty"`
	Name     string `json:"name,omitempty"`
	Version  string `json:"version,omitempty"`
	Digest   string `json:"digest,omitempty"`
	Unsigned bool   `json:"unsigned"`
	// Action 是确认后会发生的事：install（首次）/ new_version（已装，需批准）/ unchanged（摘要相同）/ blocked（冲突）。
	Action   string `json:"action,omitempty"`
	Conflict string `json:"conflict,omitempty"`
	// Compatible / Report 来自对当前核心版本的评估（urmail_version 下限 2.7.0）。
	Compatible bool                           `json:"compatible"`
	Report     *contracts.CompatibilityReport `json:"compatibility,omitempty"`
	// Permissions 是本版本请求的权限；PermissionDiff 是相对「已批准权限」的扩展（首次安装时即全部请求）。
	Permissions    contracts.PermissionSnapshot `json:"permissions"`
	PermissionDiff contracts.PermissionDiff     `json:"permission_diff"`
	Existing       *DeclarativeExisting         `json:"existing,omitempty"`
	Summary        DeclarativeSummary           `json:"summary"`
}

// DeclarativeExisting 描述同 ID 已安装应用的状态。
type DeclarativeExisting struct {
	ActiveVersion string `json:"active_version"`
	ActiveDigest  string `json:"active_digest"`
	StagedVersion string `json:"staged_version,omitempty"`
	Enabled       bool   `json:"enabled"`
	Approved      bool   `json:"approved"`
	Status        string `json:"status,omitempty"`
}

// DeclarativeSummary 是清单规模摘要，便于管理员一眼判断导入内容。
type DeclarativeSummary struct {
	Collections int `json:"collections"`
	Views       int `json:"views"`
	Forms       int `json:"forms"`
	Operations  int `json:"operations"`
	Reminders   int `json:"reminders"`
	Bytes       int `json:"bytes"`
}

// DeclarativeImportResult 是确认导入后的结果。
type DeclarativeImportResult struct {
	Package PackageRecord `json:"package"`
	Plugin  PluginRecord  `json:"plugin"`
	// Staged 为 true 表示运行中的旧版本继续服务，新版本等待批准。
	Staged bool `json:"staged"`
	// Unchanged 为 true 表示摘要与当前版本相同，未做任何写入。
	Unchanged bool `json:"unchanged"`
}

// DeclarativeVersion 是版本历史的一项。
type DeclarativeVersion struct {
	Version     string    `json:"version"`
	Digest      string    `json:"digest"`
	InstalledAt time.Time `json:"installed_at"`
	Active      bool      `json:"active"`
	Staged      bool      `json:"staged"`
}

func summarize(m Manifest, rawLen int) DeclarativeSummary {
	return DeclarativeSummary{
		Collections: len(m.Collections), Views: len(m.Views), Forms: len(m.Forms),
		Operations: len(m.Operations), Reminders: len(m.Reminders), Bytes: rawLen,
	}
}

// compactJSON 去掉空白；存储与摘要都基于紧凑形式，导出时由处理器按需缩进。
func compactJSON(raw []byte) ([]byte, error) {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidManifest, err)
	}
	return buf.Bytes(), nil
}

// checkDeclarativeConflict 检查 appID 是否被占用。已装的 local.* 应用是「升级」而非冲突。
func (s *Service) checkDeclarativeConflict(ctx context.Context, vs V2Store, appID string) (string, *PluginRecord, error) {
	for _, b := range BuiltinApps() {
		if b.ID == appID {
			return "conflicts with a built-in app", nil, nil
		}
	}
	if s.appIDConflictChecker != nil {
		reason, err := s.appIDConflictChecker(ctx, appID)
		if err != nil {
			return "", nil, err
		}
		if reason != "" {
			return reason, nil, nil
		}
	}
	prev, err := vs.GetPluginV2(ctx, appID)
	switch {
	case err == nil:
		if strings.TrimSpace(prev.Publisher) != LocalPublisher {
			return "conflicts with an installed app from another publisher", nil, nil
		}
		return "", &prev, nil
	case errors.Is(err, ErrPluginNotFound):
		return "", nil, nil
	default:
		return "", nil, err
	}
}

// PreviewDeclarative 校验并预览一份声明式清单，不写任何数据（导入的 dry-run）。
// 清单本身的问题以 Issues 返回（Valid=false）；只有基础设施故障才返回 error。
func (s *Service) PreviewDeclarative(ctx context.Context, raw []byte) (DeclarativePreview, error) {
	vs, err := s.v2()
	if err != nil {
		return DeclarativePreview{}, err
	}
	m, issues := ValidateDeclarativeManifest(raw)
	if len(issues) > 0 {
		return DeclarativePreview{Valid: false, Issues: issues, Unsigned: true}, nil
	}
	digest, err := DeclarativeDigest(raw)
	if err != nil {
		return DeclarativePreview{}, err
	}
	prev := DeclarativePreview{
		Valid: true, Issues: []DeclarativeIssue{}, AppID: m.ID, Name: m.Name, Version: m.Version,
		Digest: digest, Unsigned: true, Summary: summarize(m, len(raw)),
		Permissions: m.PermissionSnapshot(),
	}
	rep := evaluateManifestCompat(s.CoreContractsCtx(ctx), m)
	prev.Compatible, prev.Report = rep.Compatible, &rep

	reason, existing, err := s.checkDeclarativeConflict(ctx, vs, m.ID)
	if err != nil {
		return DeclarativePreview{}, err
	}
	if reason != "" {
		prev.Action, prev.Conflict = "blocked", reason
		prev.PermissionDiff = contracts.ComputePermissionDiff(contracts.PermissionSnapshot{}, prev.Permissions)
		return prev, nil
	}
	if existing == nil {
		prev.Action = "install"
		prev.PermissionDiff = contracts.ComputePermissionDiff(contracts.PermissionSnapshot{}, prev.Permissions)
		return prev, nil
	}
	staged := existing.stagedVersionOf()
	prev.Existing = &DeclarativeExisting{
		ActiveVersion: existing.ActiveVersion, ActiveDigest: existing.ImageDigest, StagedVersion: staged,
		Enabled: existing.Enabled, Approved: existing.ApprovedByOperator, Status: existing.Status,
	}
	// 已批准权限为空（尚未批准过）时，差异即全部请求。
	approved := contracts.PermissionSnapshot{}
	if existing.ApprovedByOperator {
		approved = ApprovedPermissionSnapshot(*existing)
	}
	prev.PermissionDiff = contracts.ComputePermissionDiff(approved, prev.Permissions)
	switch {
	case existing.ImageDigest == digest && staged == "":
		prev.Action = "unchanged"
	default:
		prev.Action = "new_version"
		// 同版本号不同内容：版本不可变，必须递增版本号。
		if pkg, perr := vs.GetPackage(ctx, m.ID, m.Version); perr == nil && pkg.Digest != digest {
			prev.Valid = false
			prev.Issues = append(prev.Issues, DeclarativeIssue{
				Path: "/version", Code: IssueDuplicate,
				Message: fmt.Sprintf("version %s already exists with different content; bump the version", m.Version),
			})
		}
	}
	return prev, nil
}

// ImportDeclarative 在管理员确认预览后落库。expectedDigest 必须等于预览返回的摘要，
// 防止「预览一份、提交另一份」。落库后应用处于未批准 / 已停用（首次），或把新版本暂存（运行中）。
func (s *Service) ImportDeclarative(ctx context.Context, raw []byte, expectedDigest string) (DeclarativeImportResult, error) {
	vs, err := s.v2()
	if err != nil {
		return DeclarativeImportResult{}, err
	}
	m, err := ParseDeclarativeManifest(raw)
	if err != nil {
		return DeclarativeImportResult{}, err
	}
	digest, err := DeclarativeDigest(raw)
	if err != nil {
		return DeclarativeImportResult{}, err
	}
	if strings.TrimSpace(expectedDigest) == "" || expectedDigest != digest {
		return DeclarativeImportResult{}, fmt.Errorf("%w: expected %q, got %q", ErrDeclarativeDigestMismatch, expectedDigest, digest)
	}
	reason, prev, err := s.checkDeclarativeConflict(ctx, vs, m.ID)
	if err != nil {
		return DeclarativeImportResult{}, err
	}
	if reason != "" {
		return DeclarativeImportResult{}, fmt.Errorf("%w: %s", ErrDeclarativeIDConflict, reason)
	}
	// 版本不可变：不依赖开发模式放宽。
	if pkg, perr := vs.GetPackage(ctx, m.ID, m.Version); perr == nil && pkg.Digest != digest {
		return DeclarativeImportResult{}, fmt.Errorf("%w: %s@%s", ErrPackageDigestConflict, m.ID, m.Version)
	}
	if prev != nil && prev.ImageDigest == digest && prev.stagedVersionOf() == "" {
		return DeclarativeImportResult{Plugin: *prev, Unchanged: true}, nil
	}
	compact, err := compactJSON(raw)
	if err != nil {
		return DeclarativeImportResult{}, err
	}
	core := s.CoreContractsCtx(ctx)
	pkgRec, err := s.persistVerifiedPackage(ctx, vs, core, verifiedPackage{
		Manifest: m, Digest: digest, Publisher: LocalPublisher, Archive: compact,
	}, InstallPackageOptions{
		AllowUnsigned: true, InstallSource: InstallSourceDeclarative, ForceReapproval: true,
	})
	if err != nil {
		return DeclarativeImportResult{}, err
	}
	rec, err := vs.GetPluginV2(ctx, m.ID)
	if err != nil {
		return DeclarativeImportResult{}, err
	}
	res := DeclarativeImportResult{Package: pkgRec, Plugin: rec, Staged: rec.stagedVersionOf() != ""}
	// 已停用的旧应用被新清单整体替换：之前的批准只针对旧内容，必须重新批准。
	if prev != nil && !res.Staged && prev.ApprovedByOperator {
		if cs, cerr := s.compat(); cerr == nil {
			no := false
			rec, err = cs.SetPluginCompatState(ctx, m.ID, CompatStateUpdate{
				Status: StatusStopped, Enabled: false, ApprovedByOperator: &no,
				CheckedCoreVersion: core.UrmailVersion,
			})
			if err != nil {
				return DeclarativeImportResult{}, err
			}
			res.Plugin = rec
		}
	}
	return res, nil
}

// pendingTarget 返回等待批准的版本与它的包：有暂存版本取暂存版本，否则取当前版本。
func (s *Service) pendingTarget(ctx context.Context, vs V2Store, p PluginRecord) (PackageRecord, error) {
	version := p.stagedVersionOf()
	if version == "" {
		version = p.Version
	}
	return vs.GetPackage(ctx, p.ID, version)
}

// getDeclarative 读取并确认目标是声明式应用。
func (s *Service) getDeclarative(ctx context.Context, vs V2Store, id string) (PluginRecord, error) {
	if !IsValidLocalAppID(id) {
		return PluginRecord{}, fmt.Errorf("%w: %q", ErrNotDeclarative, id)
	}
	p, err := vs.GetPluginV2(ctx, id)
	if err != nil {
		return PluginRecord{}, err
	}
	if strings.TrimSpace(p.Publisher) != LocalPublisher {
		return PluginRecord{}, fmt.Errorf("%w: %q", ErrNotDeclarative, id)
	}
	return p, nil
}

// ApproveDeclarative 批准并启用待批准的版本（首次安装或暂存的新版本）。
// digest 必须等于管理员在预览 / 版本列表里看到的摘要。批准不会铸造 OAuth 客户端：声明式应用不调用 API。
func (s *Service) ApproveDeclarative(ctx context.Context, id, digest string) (PluginRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return PluginRecord{}, err
	}
	p, err := s.getDeclarative(ctx, vs, id)
	if err != nil {
		return PluginRecord{}, err
	}
	pkg, err := s.pendingTarget(ctx, vs, p)
	if err != nil {
		return PluginRecord{}, err
	}
	if strings.TrimSpace(digest) == "" || pkg.Digest != digest {
		return PluginRecord{}, fmt.Errorf("%w: pending %s has %q", ErrDeclarativeDigestMismatch, pkg.Version, pkg.Digest)
	}
	// 摘要对得上还不够：存储的清单必须仍能通过严格校验，且内容的实际摘要必须等于记录的摘要
	// （防止库内字节被换成另一份同样合法、但权限更大的清单）。
	if actual, derr := DeclarativeDigest(pkg.PackageBytes); derr != nil || actual != pkg.Digest {
		return PluginRecord{}, fmt.Errorf("%w: stored manifest of %s does not match its recorded digest", ErrDeclarativeDigestMismatch, pkg.Version)
	}
	if _, perr := ParseDeclarativeManifest(pkg.PackageBytes); perr != nil {
		return PluginRecord{}, perr
	}
	// 核对的是 pkg.Version 这一版：激活时钉住它，期间若被换成另一个暂存版本则拒绝而不是批准未经核对的内容。
	return s.restorePluginPinned(ctx, id, pkg.Version, true, nil, nil, nil, s.CoreContractsCtx(ctx))
}

// EnableDeclarative 重新启用已批准且未被改动的应用；有待批准版本时拒绝（须先批准）。
func (s *Service) EnableDeclarative(ctx context.Context, id string) (PluginRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return PluginRecord{}, err
	}
	p, err := s.getDeclarative(ctx, vs, id)
	if err != nil {
		return PluginRecord{}, err
	}
	if !p.ApprovedByOperator {
		return PluginRecord{}, ErrPluginNotApproved
	}
	if p.stagedVersionOf() != "" {
		return PluginRecord{}, ErrDeclarativeApprovalRequired
	}
	return s.restorePluginWithCore(ctx, id, false, nil, nil, nil, s.CoreContractsCtx(ctx))
}

// DisableDeclarative 停用应用。数据、版本历史与批准都保留。
func (s *Service) DisableDeclarative(ctx context.Context, id string) (PluginRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return PluginRecord{}, err
	}
	if _, err := s.getDeclarative(ctx, vs, id); err != nil {
		return PluginRecord{}, err
	}
	return s.DisablePlugin(ctx, id)
}

// DeclarativeVersions 列出版本历史（新到旧），标出当前运行版本与暂存版本。
func (s *Service) DeclarativeVersions(ctx context.Context, id string) ([]DeclarativeVersion, error) {
	vs, err := s.v2()
	if err != nil {
		return nil, err
	}
	p, err := s.getDeclarative(ctx, vs, id)
	if err != nil {
		return nil, err
	}
	pkgs, err := vs.ListPackages(ctx, id)
	if err != nil {
		return nil, err
	}
	staged := p.stagedVersionOf()
	out := make([]DeclarativeVersion, 0, len(pkgs))
	for _, pkg := range pkgs {
		out = append(out, DeclarativeVersion{
			Version: pkg.Version, Digest: pkg.Digest, InstalledAt: pkg.InstalledAt,
			Active: pkg.Version == p.ActiveVersion, Staged: staged != "" && pkg.Version == staged,
		})
	}
	return out, nil
}

// RollbackDeclarative 把应用切回已存储的旧版本。
//
// 回滚目标请求的权限若超出当前已批准范围：应用运行中则拒绝（ErrDeclarativeApprovalRequired，
// 请先停用再回滚，之后重新批准）；应用已停用则切换版本并清除批准标记，启用必须重新批准。
func (s *Service) RollbackDeclarative(ctx context.Context, id, version string) (PluginRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return PluginRecord{}, err
	}
	p, err := s.getDeclarative(ctx, vs, id)
	if err != nil {
		return PluginRecord{}, err
	}
	target, err := vs.GetPackage(ctx, id, version)
	if err != nil {
		return PluginRecord{}, err
	}
	expands := true
	if p.ApprovedByOperator {
		diff := contracts.ComputePermissionDiff(ApprovedPermissionSnapshot(p), target.Manifest.PermissionSnapshot())
		expands = diff.HasExpansion()
	}
	if expands && p.Enabled {
		return PluginRecord{}, ErrDeclarativeApprovalRequired
	}
	rec, err := s.rollbackPlugin(ctx, id, version)
	if err != nil {
		return PluginRecord{}, err
	}
	if expands && p.ApprovedByOperator {
		if cs, cerr := s.compat(); cerr == nil {
			no := false
			rec, err = cs.SetPluginCompatState(ctx, id, CompatStateUpdate{
				Status: StatusStopped, Enabled: false, ApprovedByOperator: &no,
				CheckedCoreVersion: s.CoreContractsCtx(ctx).UrmailVersion,
			})
			if err != nil {
				return PluginRecord{}, err
			}
		}
	}
	return rec, nil
}

// UninstallDeclarative 卸载应用：保留集合数据、版本历史与配置（EX-22）。
// 物理删除数据只能走集合管理接口（超级管理员 + Step-Up + 确认）。
func (s *Service) UninstallDeclarative(ctx context.Context, id string) error {
	vs, err := s.v2()
	if err != nil {
		return err
	}
	if _, err := s.getDeclarative(ctx, vs, id); err != nil {
		return err
	}
	return s.UninstallPluginWithOptions(ctx, id, UninstallOptions{PurgeData: false})
}

// ExportDeclarative 导出当前运行版本的清单（紧凑 JSON）及其摘要与版本号。
func (s *Service) ExportDeclarative(ctx context.Context, id string) (raw []byte, version, digest string, err error) {
	vs, err := s.v2()
	if err != nil {
		return nil, "", "", err
	}
	p, err := s.getDeclarative(ctx, vs, id)
	if err != nil {
		return nil, "", "", err
	}
	ver := p.ActiveVersion
	if ver == "" {
		ver = p.Version
	}
	pkg, err := vs.GetPackage(ctx, id, ver)
	if err != nil {
		return nil, "", "", err
	}
	return slices.Clone(pkg.PackageBytes), pkg.Version, pkg.Digest, nil
}

// ListDeclarative 列出全部声明式应用（local.*）。
func (s *Service) ListDeclarative(ctx context.Context) ([]PluginRecord, error) {
	all, err := s.store.ListPlugins(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]PluginRecord, 0, len(all))
	for _, p := range all {
		if IsLocalAppID(p.ID) && strings.TrimSpace(p.Publisher) == LocalPublisher {
			s.attachStagedPermissionDiff(ctx, &p)
			out = append(out, p)
		}
	}
	return out, nil
}

// GetDeclarative 返回单个声明式应用（含待批准版本的权限差异）。
func (s *Service) GetDeclarative(ctx context.Context, id string) (PluginRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return PluginRecord{}, err
	}
	p, err := s.getDeclarative(ctx, vs, id)
	if err != nil {
		return PluginRecord{}, err
	}
	s.attachStagedPermissionDiff(ctx, &p)
	return p, nil
}

// PendingDeclarativeManifest 返回等待批准版本的清单与摘要（无暂存版本时是当前版本）。
func (s *Service) PendingDeclarativeManifest(ctx context.Context, id string) (Manifest, string, error) {
	vs, err := s.v2()
	if err != nil {
		return Manifest{}, "", err
	}
	p, err := s.getDeclarative(ctx, vs, id)
	if err != nil {
		return Manifest{}, "", err
	}
	pkg, err := s.pendingTarget(ctx, vs, p)
	if err != nil {
		return Manifest{}, "", err
	}
	return pkg.Manifest, pkg.Digest, nil
}
