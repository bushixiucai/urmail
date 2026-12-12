package plugin

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func newDeclarativeFixture(t *testing.T) pgPluginFixture {
	t.Helper()
	f := newPGPluginFixture(t)
	f.svc.SetCoreVersion("2.7.0")
	return f
}

func mustDigest(t *testing.T, raw []byte) string {
	t.Helper()
	d, err := DeclarativeDigest(raw)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func importDecl(t *testing.T, f pgPluginFixture, raw []byte) DeclarativeImportResult {
	t.Helper()
	res, err := f.svc.ImportDeclarative(context.Background(), raw, mustDigest(t, raw))
	if err != nil {
		t.Fatalf("ImportDeclarative: %v", err)
	}
	return res
}

func TestDeclarativeInstallTrackPG(t *testing.T) {
	f := newDeclarativeFixture(t)
	ctx := context.Background()
	v1 := declarativeCRMManifest(nil)

	// 预览：不写数据。
	prev, err := f.svc.PreviewDeclarative(ctx, v1)
	if err != nil || !prev.Valid || prev.Action != "install" || !prev.Unsigned || !prev.Compatible {
		t.Fatalf("preview = %+v err=%v", prev, err)
	}
	if len(prev.PermissionDiff.AddedCollections) != 2 || len(prev.PermissionDiff.AddedDeclarativeOps) == 0 {
		t.Fatalf("first install must show the full request as the diff: %+v", prev.PermissionDiff)
	}
	if _, err := f.store.GetPlugin(ctx, "local.crm"); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("preview must not write: %v", err)
	}
	// 无效清单只返回问题列表。
	bad := declarativeCRMManifest(func(m map[string]any) { m["wasm"] = map[string]any{} })
	if p, err := f.svc.PreviewDeclarative(ctx, bad); err != nil || p.Valid || len(p.Issues) == 0 {
		t.Fatalf("bad preview = %+v err=%v", p, err)
	}

	// 摘要必须与预览一致。
	if _, err := f.svc.ImportDeclarative(ctx, v1, "sha256:deadbeef"); !errors.Is(err, ErrDeclarativeDigestMismatch) {
		t.Fatalf("digest mismatch err = %v", err)
	}
	res := importDecl(t, f, v1)
	if res.Staged || res.Unchanged {
		t.Fatalf("first import: %+v", res)
	}
	rec, err := f.store.GetPlugin(ctx, "local.crm")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Publisher != LocalPublisher || rec.Enabled || rec.ApprovedByOperator || rec.InstallSource != InstallSourceDeclarative {
		t.Fatalf("fresh install must be unapproved and disabled: %+v", rec)
	}
	if res.Package.Signature != "" || res.Package.Publisher != LocalPublisher {
		t.Fatalf("package must be unsigned local: %+v", res.Package)
	}
	// 重复导入同一份：无写入。
	if again := importDecl(t, f, v1); !again.Unchanged {
		t.Fatalf("identical import must be a no-op: %+v", again)
	}

	// 通用入口一律拒绝：不存在绕过摘要核对与 Step-Up 的路径。
	if _, err := f.svc.EnablePlugin(ctx, "local.crm", nil, nil); !errors.Is(err, ErrDeclarativeManaged) {
		t.Fatalf("generic enable err = %v", err)
	}
	if _, err := f.svc.RestorePlugin(ctx, "local.crm", true, nil, nil, nil); !errors.Is(err, ErrDeclarativeManaged) {
		t.Fatalf("generic restore err = %v", err)
	}
	if _, err := f.svc.ApprovePlugin(ctx, "local.crm", true); !errors.Is(err, ErrDeclarativeManaged) {
		t.Fatalf("generic approve err = %v", err)
	}
	if _, err := f.svc.RollbackPlugin(ctx, "local.crm", "1.0.0"); !errors.Is(err, ErrDeclarativeManaged) {
		t.Fatalf("generic rollback err = %v", err)
	}
	// 未批准不能直接启用。
	if _, err := f.svc.EnableDeclarative(ctx, "local.crm"); !errors.Is(err, ErrPluginNotApproved) {
		t.Fatalf("enable before approve err = %v", err)
	}

	// 批准：摘要必须对得上。
	if _, err := f.svc.ApproveDeclarative(ctx, "local.crm", "sha256:other"); !errors.Is(err, ErrDeclarativeDigestMismatch) {
		t.Fatalf("approve wrong digest err = %v", err)
	}
	appr, err := f.svc.ApproveDeclarative(ctx, "local.crm", res.Package.Digest)
	if err != nil {
		t.Fatalf("ApproveDeclarative: %v", err)
	}
	if !appr.Enabled || !appr.ApprovedByOperator || appr.Status != StatusRunning || appr.OAuthClientID != "" {
		t.Fatalf("approved: %+v", appr)
	}
	for _, want := range []string{"collections:read", "collections:write", "workspace.tasks:write"} {
		if !slices.Contains(appr.ApprovedScopes, want) {
			t.Fatalf("approved scopes %v missing %s", appr.ApprovedScopes, want)
		}
	}
	if !slices.Contains(appr.ApprovedHostCapabilities, "core:collections@1") || !slices.Contains(appr.ApprovedHostCapabilities, "core:jobs@1") {
		t.Fatalf("approved host capabilities = %v", appr.ApprovedHostCapabilities)
	}

	// 版本不可变：同版本不同内容拒绝。
	tampered := declarativeCRMManifest(func(m map[string]any) { m["description"] = "changed" })
	if _, err := f.svc.ImportDeclarative(ctx, tampered, mustDigest(t, tampered)); !errors.Is(err, ErrPackageDigestConflict) {
		t.Fatalf("same version different digest err = %v", err)
	}

	// 新摘要 = 新版本：运行中的应用继续跑旧版本，新版本暂存等待批准（即使权限没有扩大）。
	v2 := declarativeCRMManifest(func(m map[string]any) { m["version"] = "1.0.1"; m["description"] = "changed" })
	r2 := importDecl(t, f, v2)
	if !r2.Staged {
		t.Fatalf("new digest on a running app must be staged: %+v", r2)
	}
	cur, _ := f.store.GetPlugin(ctx, "local.crm")
	if cur.ActiveVersion != "1.0.0" || cur.Status != StatusPendingReapproval || !cur.Enabled || cur.Manifest.Version != "1.0.0" {
		t.Fatalf("running version must stay active: %+v", cur)
	}
	if _, err := f.svc.EnableDeclarative(ctx, "local.crm"); !errors.Is(err, ErrDeclarativeApprovalRequired) {
		t.Fatalf("enable with staged version err = %v", err)
	}
	if _, err := f.svc.ApproveDeclarative(ctx, "local.crm", res.Package.Digest); !errors.Is(err, ErrDeclarativeDigestMismatch) {
		t.Fatalf("approving the old digest must fail while v1.0.1 is pending: %v", err)
	}
	if _, err := f.svc.ApproveDeclarative(ctx, "local.crm", r2.Package.Digest); err != nil {
		t.Fatalf("approve staged: %v", err)
	}
	cur, _ = f.store.GetPlugin(ctx, "local.crm")
	if cur.ActiveVersion != "1.0.1" || cur.Status != StatusRunning || cur.ImageDigest != r2.Package.Digest {
		t.Fatalf("staged version not activated: %+v", cur)
	}

	// 版本历史与回滚（目标权限不超出已批准范围，运行中可直接回滚）。
	versions, err := f.svc.DeclarativeVersions(ctx, "local.crm")
	if err != nil || len(versions) != 2 {
		t.Fatalf("versions = %+v err=%v", versions, err)
	}
	if !versions[0].Active || versions[0].Version != "1.0.1" {
		t.Fatalf("newest must be active: %+v", versions)
	}
	rb, err := f.svc.RollbackDeclarative(ctx, "local.crm", "1.0.0")
	if err != nil || rb.ActiveVersion != "1.0.0" || !rb.Enabled {
		t.Fatalf("rollback = %+v err=%v", rb, err)
	}

	// 导出得到当前运行版本，且可再次通过校验、摘要一致。
	raw, ver, dig, err := f.svc.ExportDeclarative(ctx, "local.crm")
	if err != nil || ver != "1.0.0" || dig != res.Package.Digest {
		t.Fatalf("export ver=%s dig=%s err=%v", ver, dig, err)
	}
	if _, err := ParseDeclarativeManifest(raw); err != nil {
		t.Fatalf("exported manifest must re-validate: %v", err)
	}
	if mustDigest(t, raw) != dig {
		t.Fatal("exported digest mismatch")
	}

	// 停用 → 启用；卸载保留版本历史，重新导入后仍可见。
	if rec, err := f.svc.DisableDeclarative(ctx, "local.crm"); err != nil || rec.Enabled {
		t.Fatalf("disable = %+v err=%v", rec, err)
	}
	if rec, err := f.svc.EnableDeclarative(ctx, "local.crm"); err != nil || !rec.Enabled {
		t.Fatalf("enable = %+v err=%v", rec, err)
	}
	if err := f.svc.UninstallDeclarative(ctx, "local.crm"); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if _, err := f.store.GetPlugin(ctx, "local.crm"); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("uninstalled app must be gone: %v", err)
	}
	pkgs, err := f.store.ListPackages(ctx, "local.crm")
	if err != nil || len(pkgs) != 2 {
		t.Fatalf("uninstall must keep version history: %d err=%v", len(pkgs), err)
	}
}

func TestDeclarativeRollbackAndReplaceRequireApprovalPG(t *testing.T) {
	f := newDeclarativeFixture(t)
	ctx := context.Background()
	small := declarativeCRMManifest(func(m map[string]any) {
		m["operations"] = []any{m["operations"].([]any)[1]}
		m["forms"] = []any{m["forms"].([]any)[0]}
		delete(m, "reminders")
		delete(m, "notification_sources")
	})
	big := declarativeCRMManifest(func(m map[string]any) { m["version"] = "1.1.0" })

	r1 := importDecl(t, f, small)
	if _, err := f.svc.ApproveDeclarative(ctx, "local.crm", r1.Package.Digest); err != nil {
		t.Fatal(err)
	}
	r2 := importDecl(t, f, big)
	if !r2.Staged {
		t.Fatalf("v1.1.0 must be staged: %+v", r2)
	}
	if _, err := f.svc.ApproveDeclarative(ctx, "local.crm", r2.Package.Digest); err != nil {
		t.Fatal(err)
	}
	// 回到较小版本：权限只会收窄，运行中可直接回滚。
	if rb, err := f.svc.RollbackDeclarative(ctx, "local.crm", "1.0.0"); err != nil || rb.ActiveVersion != "1.0.0" {
		t.Fatalf("narrowing rollback = %+v err=%v", rb, err)
	}
	// 此时已批准范围是较小版本；回到较大版本会扩大权限。运行中拒绝。
	if _, err := f.svc.RollbackDeclarative(ctx, "local.crm", "1.1.0"); !errors.Is(err, ErrDeclarativeApprovalRequired) {
		t.Fatalf("expanding rollback on a running app err = %v", err)
	}
	// 停用后允许切换，但批准标记被清除，启用必须重新批准。
	if _, err := f.svc.DisableDeclarative(ctx, "local.crm"); err != nil {
		t.Fatal(err)
	}
	rb, err := f.svc.RollbackDeclarative(ctx, "local.crm", "1.1.0")
	if err != nil || rb.ApprovedByOperator || rb.Enabled {
		t.Fatalf("expanding rollback on a disabled app must clear the approval: %+v err=%v", rb, err)
	}
	if _, err := f.svc.EnableDeclarative(ctx, "local.crm"); !errors.Is(err, ErrPluginNotApproved) {
		t.Fatalf("enable after expanding rollback err = %v", err)
	}
	if _, err := f.svc.ApproveDeclarative(ctx, "local.crm", r2.Package.Digest); err != nil {
		t.Fatalf("re-approve: %v", err)
	}

	// 停用状态下用新清单整体替换：批准标记同样被清除。
	if _, err := f.svc.DisableDeclarative(ctx, "local.crm"); err != nil {
		t.Fatal(err)
	}
	v3 := declarativeCRMManifest(func(m map[string]any) { m["version"] = "1.2.0" })
	r3 := importDecl(t, f, v3)
	if r3.Staged || r3.Plugin.ApprovedByOperator || r3.Plugin.Enabled {
		t.Fatalf("replacing a disabled app must require a fresh approval: %+v", r3.Plugin)
	}
}

func TestDeclarativeConflictAndFloorPG(t *testing.T) {
	f := newPGPluginFixture(t)
	ctx := context.Background()
	raw := declarativeCRMManifest(nil)

	// 核心 2.6.0 低于声明式 2.7.0 下限：预览指出不兼容，导入被拒。
	f.svc.SetCoreVersion("2.6.0")
	prev, err := f.svc.PreviewDeclarative(ctx, raw)
	if err != nil || prev.Compatible {
		t.Fatalf("2.6.0 core must be incompatible: %+v err=%v", prev, err)
	}
	var ce *CompatibilityError
	if _, err := f.svc.ImportDeclarative(ctx, raw, mustDigest(t, raw)); !errors.As(err, &ce) {
		t.Fatalf("import on 2.6.0 err = %v", err)
	}

	// Catalog 占用的 ID：预览 blocked，导入拒绝。
	f.svc.SetCoreVersion("2.7.0")
	f.svc.SetAppIDConflictChecker(func(_ context.Context, id string) (string, error) {
		if id == "local.crm" {
			return "conflicts with a catalog app", nil
		}
		return "", nil
	})
	if p, err := f.svc.PreviewDeclarative(ctx, raw); err != nil || p.Action != "blocked" || p.Conflict == "" {
		t.Fatalf("preview = %+v err=%v", p, err)
	}
	if _, err := f.svc.ImportDeclarative(ctx, raw, mustDigest(t, raw)); !errors.Is(err, ErrDeclarativeIDConflict) {
		t.Fatalf("import conflict err = %v", err)
	}
}
