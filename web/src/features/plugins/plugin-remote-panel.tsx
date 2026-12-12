import { useCallback, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Activity,
  KeyRound,
  Pencil,
  Plus,
  RefreshCw,
  RotateCw,
  Server,
  Trash2,
} from "lucide-react";
import { InlineAlert } from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { toast } from "@/components/ui/toast";
import {
  isStepUpCancelled,
  useStepUpRetry,
} from "@/features/openplatform/use-step-up-retry";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import {
  AllowDialog,
  ConfirmDialog,
  CredentialDialog,
  EndpointDialog,
  fmtTime,
  SecretDialog,
  SensitiveBadge,
  useAllowKindLabel,
  useBreakerLabel,
  useKeyStateLabel,
  useStatusLabel,
} from "./plugin-remote-parts";
import {
  usePluginLifecycleErrorMessage,
  usePluginSuperAdmin,
  SuperAdminHint,
} from "./plugin-lifecycle";
import {
  addRemoteAllow,
  createRemoteCredential,
  declaresRemote,
  deleteRemoteAllow,
  getRemoteOverview,
  listRemoteCredentials,
  putRemoteEnabled,
  putRemoteEndpoint,
  revokeAllRemoteCredentials,
  revokeRemoteCredential,
  revokeRemoteKey,
  rotateRemoteKey,
  testRemoteService,
  type RemoteCredential,
  type RemoteIssuedCredential,
  type RemoteOverview,
  type RemoteService,
  type RemoteTestResult,
} from "./remote-api";
import { getPluginId, type ExtendedPluginRecord } from "./types";

type Runner = <T>(
  fn: (stepUpToken?: string) => Promise<T>,
  successMessage?: string,
) => Promise<T | undefined>;

/**
 * 应用「远程服务」面板（M3）：端点配置、出站白名单、签名密钥轮换、回调凭据、连通性测试、
 * 近 24 小时统计与熔断状态。
 *
 * 权限：读取与「收紧类」操作（停用 / 删除白名单 / 撤销凭据 / 测试）需要 plugins:write；
 * 「放宽类」操作（改端点、启用、加白名单、轮换 / 撤销密钥、创建凭据）仅超级管理员 + Step-Up，
 * 面板用醒目的标记标出，后端是最终权威。清单没有声明远程服务 / MCP 工具时整块不显示。
 */
export function PluginRemotePanel({
  plugin,
}: {
  plugin: ExtendedPluginRecord;
}) {
  const { t } = useTranslation();
  const isSuperAdmin = usePluginSuperAdmin();
  const errorMessage = useApiErrorMessage();
  const lifecycleErrorMessage = usePluginLifecycleErrorMessage();
  const errorRef = useRef(errorMessage);
  errorRef.current = errorMessage;
  const { withStepUp, stepUpDialog } = useStepUpRetry();

  const pid = getPluginId(plugin);
  const declared = declaresRemote(plugin.manifest);
  const [loading, setLoading] = useState(declared);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [overview, setOverview] = useState<RemoteOverview | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setLoadError(null);
    try {
      setOverview(await getRemoteOverview(pid));
    } catch (err: unknown) {
      setLoadError(errorRef.current(err));
    } finally {
      setLoading(false);
    }
  }, [pid]);

  useEffect(() => {
    if (declared) void load();
  }, [declared, load]);

  const run: Runner = useCallback(
    async (fn, successMessage) => {
      try {
        const result = await withStepUp(fn);
        if (successMessage) toast.success(successMessage);
        return result;
      } catch (err: unknown) {
        if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
        return undefined;
      }
    },
    [withStepUp, lifecycleErrorMessage],
  );

  if (!declared) return null;

  return (
    <section
      className="space-y-4 rounded-lg border border-border bg-card p-5"
      data-testid="remote-panel"
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="space-y-1">
          <h3 className="flex items-center gap-2 text-sm font-semibold">
            <Server className="h-4 w-4 text-muted-foreground" />
            {t("page.plugins.remote.title")}
          </h3>
          <p className="max-w-2xl text-xs text-muted-foreground">
            {t("page.plugins.remote.desc")}
          </p>
        </div>
        <Button
          type="button"
          size="sm"
          variant="outline"
          disabled={loading}
          onClick={() => void load()}
          data-testid="remote-refresh"
        >
          <RefreshCw className="mr-1.5 h-3.5 w-3.5" />
          {t("action.refresh")}
        </Button>
      </div>

      {loading && !overview ? (
        <div className="space-y-2" data-testid="remote-loading">
          <Skeleton className="h-8 w-full" />
          <Skeleton className="h-8 w-2/3" />
        </div>
      ) : loadError ? (
        <InlineAlert
          variant="destructive"
          title={t("page.plugins.remote.load_error")}
          message={loadError}
          action={
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => void load()}
            >
              {t("action.retry")}
            </Button>
          }
        />
      ) : overview ? (
        <>
          {!overview.official && (
            <InlineAlert
              variant="warning"
              message={t("page.plugins.remote.not_official")}
            />
          )}
          {overview.services.length === 0 && (
            <p
              className="text-xs text-muted-foreground"
              data-testid="remote-no-services"
            >
              {t("page.plugins.remote.no_services")}
            </p>
          )}
          {overview.services.map((s) => (
            <ServiceCard
              key={s.service_id}
              pluginId={pid}
              service={s}
              approvedScopes={plugin.approved_scopes ?? []}
              isSuperAdmin={isSuperAdmin}
              run={run}
              onChanged={load}
            />
          ))}
          {overview.services.length > 0 && (
            <>
              <KeysSection
                pluginId={pid}
                overview={overview}
                isSuperAdmin={isSuperAdmin}
                run={run}
                onChanged={load}
              />
              <AllowSection
                pluginId={pid}
                overview={overview}
                isSuperAdmin={isSuperAdmin}
                run={run}
                onChanged={load}
              />
            </>
          )}
        </>
      ) : null}

      {stepUpDialog}
    </section>
  );
}

function ServiceCard({
  pluginId,
  service,
  approvedScopes,
  isSuperAdmin,
  run,
  onChanged,
}: {
  pluginId: string;
  service: RemoteService;
  approvedScopes: string[];
  isSuperAdmin: boolean;
  run: Runner;
  onChanged: () => Promise<void>;
}) {
  const { t } = useTranslation();
  const statusLabel = useStatusLabel();
  const breakerLabel = useBreakerLabel();
  const sid = service.service_id;
  const stats = service.stats_24h;

  const [busy, setBusy] = useState(false);
  const [editEndpoint, setEditEndpoint] = useState(false);
  const [testResult, setTestResult] = useState<RemoteTestResult | null>(null);
  const [creds, setCreds] = useState<RemoteCredential[]>([]);
  const [credDialog, setCredDialog] = useState(false);
  const [issued, setIssued] = useState<RemoteIssuedCredential | null>(null);
  const [revokeId, setRevokeId] = useState<string | null>(null);
  const [revokeAll, setRevokeAll] = useState(false);

  const loadCreds = useCallback(async () => {
    try {
      setCreds(await listRemoteCredentials(pluginId, sid));
    } catch {
      setCreds([]);
    }
  }, [pluginId, sid]);

  useEffect(() => {
    void loadCreds();
  }, [loadCreds]);

  const guard = async (fn: () => Promise<void>) => {
    setBusy(true);
    try {
      await fn();
    } finally {
      setBusy(false);
    }
  };

  const toggleEnabled = () =>
    guard(async () => {
      const next = !service.enabled;
      const ok = await run(
        (token) => putRemoteEnabled(pluginId, sid, next, token),
        next
          ? t("page.plugins.remote.enabled_toast")
          : t("page.plugins.remote.disabled_toast"),
      );
      if (ok) await onChanged();
    });

  const saveEndpoint = (endpoint: string) =>
    guard(async () => {
      setEditEndpoint(false);
      const ok = await run(
        (token) => putRemoteEndpoint(pluginId, sid, endpoint, token),
        t("page.plugins.remote.saved"),
      );
      if (ok) await onChanged();
    });

  const test = () =>
    guard(async () => {
      setTestResult(null);
      const res = await run((_token) => testRemoteService(pluginId, sid));
      if (res) {
        setTestResult(res);
        await onChanged();
      }
    });

  const createCred = (body: Parameters<typeof createRemoteCredential>[2]) =>
    guard(async () => {
      setCredDialog(false);
      const res = await run((token) =>
        createRemoteCredential(pluginId, sid, body, token),
      );
      if (res) {
        setIssued(res);
        await loadCreds();
      }
    });

  const doRevoke = (credId: string) =>
    guard(async () => {
      setRevokeId(null);
      const ok = await run(
        (_token) => revokeRemoteCredential(pluginId, credId).then(() => true),
        t("page.plugins.remote.cred_revoked"),
      );
      if (ok) await loadCreds();
    });

  const doRevokeAll = () =>
    guard(async () => {
      setRevokeAll(false);
      const n = await run(
        (_token) => revokeAllRemoteCredentials(pluginId, sid),
        t("page.plugins.remote.cred_revoked_all"),
      );
      if (n !== undefined) {
        await loadCreds();
        await onChanged();
      }
    });

  const statusVariant =
    service.status === "enabled"
      ? "success"
      : service.status === "unsupported"
        ? "destructive"
        : "secondary";

  return (
    <div
      className="space-y-3 rounded-md border border-border p-4"
      data-testid={`remote-service-${sid}`}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <span className="font-mono text-sm font-medium">{sid}</span>
          <Badge variant={statusVariant} data-testid={`remote-status-${sid}`}>
            {statusLabel(service.status)}
          </Badge>
          <Badge
            variant={service.breaker === "closed" ? "secondary" : "warning"}
            data-testid={`remote-breaker-${sid}`}
          >
            <Activity className="h-3 w-3" />
            {breakerLabel(service.breaker)}
          </Badge>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={busy}
            onClick={() => void test()}
            data-testid={`remote-test-${sid}`}
          >
            {t("page.plugins.remote.test")}
          </Button>
          <span className="inline-flex items-center gap-1.5">
            {!service.enabled && <SensitiveBadge />}
            <SuperAdminHint allowed={isSuperAdmin || service.enabled}>
              <Button
                type="button"
                size="sm"
                variant={service.enabled ? "outline" : "default"}
                disabled={
                  busy ||
                  !service.protocol_supported ||
                  (!service.enabled && !isSuperAdmin)
                }
                onClick={() => void toggleEnabled()}
                data-testid={`remote-toggle-${sid}`}
              >
                {service.enabled
                  ? t("page.plugins.remote.disable")
                  : t("page.plugins.remote.enable")}
              </Button>
            </SuperAdminHint>
          </span>
        </div>
      </div>

      {!service.protocol_supported && (
        <InlineAlert
          variant="warning"
          message={t("page.plugins.remote.unsupported_desc", {
            protocol: service.protocol,
          })}
        />
      )}

      <dl className="grid gap-x-6 gap-y-2 text-xs sm:grid-cols-2">
        <div className="space-y-0.5 sm:col-span-2">
          <dt className="text-muted-foreground">
            {t("page.plugins.remote.endpoint")}
          </dt>
          <dd className="flex flex-wrap items-center gap-2">
            <code
              className="break-all font-mono"
              data-testid={`remote-endpoint-${sid}`}
            >
              {service.endpoint || t("page.plugins.remote.endpoint_none")}
            </code>
            {service.endpoint_overridden && (
              <Badge variant="outline">
                {t("page.plugins.remote.endpoint_overridden")}
              </Badge>
            )}
            <SensitiveBadge />
            <SuperAdminHint allowed={isSuperAdmin}>
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={busy || !isSuperAdmin}
                onClick={() => setEditEndpoint(true)}
                data-testid={`remote-endpoint-edit-${sid}`}
              >
                <Pencil className="mr-1.5 h-3.5 w-3.5" />
                {t("page.plugins.remote.endpoint_edit")}
              </Button>
            </SuperAdminHint>
          </dd>
        </div>
        <div className="space-y-0.5">
          <dt className="text-muted-foreground">
            {t("page.plugins.remote.contracts")}
          </dt>
          <dd className="flex flex-wrap gap-1">
            {service.contracts.length === 0
              ? "—"
              : service.contracts.map((c) => (
                  <Badge key={c} variant="secondary" className="font-mono">
                    {c}
                  </Badge>
                ))}
          </dd>
        </div>
        <div className="space-y-0.5">
          <dt className="text-muted-foreground">
            {t("page.plugins.remote.tools")}
          </dt>
          <dd className="flex flex-wrap gap-1">
            {service.tools.length === 0
              ? "—"
              : service.tools.map((c) => (
                  <Badge key={c} variant="secondary" className="font-mono">
                    {c}
                  </Badge>
                ))}
          </dd>
        </div>
      </dl>

      {testResult && (
        <InlineAlert
          variant={testResult.ok ? "success" : "destructive"}
          message={
            testResult.ok
              ? t("page.plugins.remote.test_ok", { ms: testResult.ms })
              : t("page.plugins.remote.test_failed", {
                  status: testResult.status,
                  ms: testResult.ms,
                })
          }
        />
      )}
      {!testResult && service.last_test && (
        <p className="text-xs text-muted-foreground">
          {t("page.plugins.remote.last_test", {
            at: fmtTime(service.last_test.at),
            result: service.last_test.ok ? "OK" : service.last_test.status,
          })}
        </p>
      )}

      <div data-testid={`remote-stats-${sid}`}>
        <h4 className="mb-1.5 text-xs font-semibold">
          {t("page.plugins.remote.stats_title")}
        </h4>
        <div className="grid grid-cols-3 gap-2 text-xs sm:grid-cols-6">
          {[
            [t("page.plugins.remote.stat_calls"), stats.calls],
            [t("page.plugins.remote.stat_ok"), stats.ok],
            [t("page.plugins.remote.stat_errors"), stats.errors],
            [t("page.plugins.remote.stat_blocked"), stats.blocked],
            [t("page.plugins.remote.stat_timeouts"), stats.timeouts],
            [t("page.plugins.remote.stat_breaker"), stats.breaker_rejects],
          ].map(([label, value]) => (
            <div
              key={String(label)}
              className="rounded-md border border-border px-2 py-1.5"
            >
              <div className="text-muted-foreground">{label}</div>
              <div className="text-sm font-semibold tabular-nums">{value}</div>
            </div>
          ))}
        </div>
        <p className="mt-1.5 text-xs text-muted-foreground">
          {t("page.plugins.remote.stat_latency", {
            avg: stats.avg_ms,
            max: stats.max_ms,
          })}
          {stats.last_error
            ? ` · ${t("page.plugins.remote.stat_last_error", { code: stats.last_error })}`
            : ""}
        </p>
      </div>

      <div className="space-y-2" data-testid={`remote-creds-${sid}`}>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h4 className="text-xs font-semibold">
            {t("page.plugins.remote.credentials_title")}
          </h4>
          <div className="flex flex-wrap items-center gap-2">
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={busy || creds.every((c) => c.revoked_at)}
              onClick={() => setRevokeAll(true)}
              data-testid={`remote-revoke-all-${sid}`}
            >
              <Trash2 className="mr-1.5 h-3.5 w-3.5" />
              {t("page.plugins.remote.cred_revoke_all")}
            </Button>
            <SensitiveBadge />
            <SuperAdminHint allowed={isSuperAdmin}>
              <Button
                type="button"
                size="sm"
                disabled={busy || !isSuperAdmin}
                onClick={() => setCredDialog(true)}
                data-testid={`remote-cred-create-${sid}`}
              >
                <Plus className="mr-1.5 h-3.5 w-3.5" />
                {t("page.plugins.remote.cred_create")}
              </Button>
            </SuperAdminHint>
          </div>
        </div>
        <p className="text-xs text-muted-foreground">
          {t("page.plugins.remote.credentials_desc")}
        </p>
        {creds.length === 0 ? (
          <p className="text-xs text-muted-foreground">
            {t("page.plugins.remote.credentials_empty")}
          </p>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t("page.plugins.remote.col_cred_id")}</TableHead>
                <TableHead>{t("page.plugins.remote.cred_label")}</TableHead>
                <TableHead>{t("page.plugins.remote.cred_scopes")}</TableHead>
                <TableHead>{t("page.plugins.remote.col_expires")}</TableHead>
                <TableHead>{t("page.plugins.remote.col_last_used")}</TableHead>
                <TableHead />
              </TableRow>
            </TableHeader>
            <TableBody>
              {creds.map((c) => (
                <TableRow key={c.cred_id}>
                  <TableCell className="font-mono text-xs">
                    {c.cred_id}
                  </TableCell>
                  <TableCell className="text-xs">{c.label || "—"}</TableCell>
                  <TableCell className="text-xs">
                    {c.scopes.length === 0
                      ? t("page.plugins.remote.cred_scopes_all")
                      : c.scopes.join(", ")}
                  </TableCell>
                  <TableCell className="text-xs">
                    {c.revoked_at ? (
                      <Badge variant="destructive">
                        {t("page.plugins.remote.cred_state_revoked")}
                      </Badge>
                    ) : (
                      fmtTime(c.expires_at)
                    )}
                  </TableCell>
                  <TableCell className="text-xs">
                    {fmtTime(c.last_used_at)}
                  </TableCell>
                  <TableCell className="text-right">
                    {!c.revoked_at && (
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        disabled={busy}
                        onClick={() => setRevokeId(c.cred_id)}
                        data-testid={`remote-cred-revoke-${c.cred_id}`}
                      >
                        {t("page.plugins.remote.cred_revoke")}
                      </Button>
                    )}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </div>

      {editEndpoint && (
        <EndpointDialog
          open
          initial={service.endpoint_overridden ? service.endpoint : ""}
          defaultEndpoint={service.default_endpoint}
          busy={busy}
          onCancel={() => setEditEndpoint(false)}
          onSubmit={(v) => void saveEndpoint(v)}
        />
      )}
      {credDialog && (
        <CredentialDialog
          open
          approvedScopes={approvedScopes}
          busy={busy}
          onCancel={() => setCredDialog(false)}
          onSubmit={(b) => void createCred(b)}
        />
      )}
      {issued && (
        <SecretDialog
          credId={issued.cred_id}
          secret={issued.secret}
          onClose={() => setIssued(null)}
        />
      )}
      <ConfirmDialog
        open={revokeId !== null}
        title={t("page.plugins.remote.cred_revoke_title")}
        description={t("page.plugins.remote.cred_revoke_desc")}
        confirmLabel={t("page.plugins.remote.cred_revoke")}
        destructive
        testId="remote-cred-revoke-confirm"
        onCancel={() => setRevokeId(null)}
        onConfirm={() => revokeId && void doRevoke(revokeId)}
      />
      <ConfirmDialog
        open={revokeAll}
        title={t("page.plugins.remote.cred_revoke_all_title")}
        description={t("page.plugins.remote.cred_revoke_all_desc")}
        confirmLabel={t("page.plugins.remote.cred_revoke_all")}
        destructive
        testId="remote-revoke-all-confirm"
        onCancel={() => setRevokeAll(false)}
        onConfirm={() => void doRevokeAll()}
      />
    </div>
  );
}

function KeysSection({
  pluginId,
  overview,
  isSuperAdmin,
  run,
  onChanged,
}: {
  pluginId: string;
  overview: RemoteOverview;
  isSuperAdmin: boolean;
  run: Runner;
  onChanged: () => Promise<void>;
}) {
  const { t } = useTranslation();
  const keyState = useKeyStateLabel();
  const [busy, setBusy] = useState(false);
  const [rotateOpen, setRotateOpen] = useState(false);
  const [revokeKey, setRevokeKey] = useState<string | null>(null);
  const [copied, setCopied] = useState<string | null>(null);

  const guard = async (fn: () => Promise<void>) => {
    setBusy(true);
    try {
      await fn();
    } finally {
      setBusy(false);
    }
  };

  const rotate = () =>
    guard(async () => {
      setRotateOpen(false);
      const ok = await run(
        (token) => rotateRemoteKey(pluginId, 24, token),
        t("page.plugins.remote.key_rotated"),
      );
      if (ok) await onChanged();
    });

  const revoke = (keyId: string) =>
    guard(async () => {
      setRevokeKey(null);
      const ok = await run(
        (token) => revokeRemoteKey(pluginId, keyId, token).then(() => true),
        t("page.plugins.remote.key_revoked"),
      );
      if (ok) await onChanged();
    });

  const copy = async (keyId: string, publicKey: string) => {
    try {
      await navigator.clipboard.writeText(publicKey);
      setCopied(keyId);
    } catch {
      setCopied(null);
    }
  };

  return (
    <div className="space-y-2" data-testid="remote-keys">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h4 className="flex items-center gap-2 text-xs font-semibold">
          <KeyRound className="h-3.5 w-3.5 text-muted-foreground" />
          {t("page.plugins.remote.keys_title")}
        </h4>
        <div className="flex items-center gap-2">
          <SensitiveBadge />
          <SuperAdminHint allowed={isSuperAdmin}>
            <Button
              type="button"
              size="sm"
              disabled={busy || !isSuperAdmin}
              onClick={() => setRotateOpen(true)}
              data-testid="remote-key-rotate"
            >
              <RotateCw className="mr-1.5 h-3.5 w-3.5" />
              {t("page.plugins.remote.key_rotate")}
            </Button>
          </SuperAdminHint>
        </div>
      </div>
      <p className="text-xs text-muted-foreground">
        {t("page.plugins.remote.keys_desc")}
      </p>
      {overview.keys.length === 0 ? (
        <p className="text-xs text-muted-foreground">
          {t("page.plugins.remote.keys_empty")}
        </p>
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{t("page.plugins.remote.col_key_id")}</TableHead>
              <TableHead>{t("page.plugins.remote.col_state")}</TableHead>
              <TableHead>{t("page.plugins.remote.key_public")}</TableHead>
              <TableHead>{t("page.plugins.remote.col_created")}</TableHead>
              <TableHead />
            </TableRow>
          </TableHeader>
          <TableBody>
            {overview.keys.map((k) => (
              <TableRow key={k.key_id} data-testid={`remote-key-${k.key_id}`}>
                <TableCell className="font-mono text-xs">{k.key_id}</TableCell>
                <TableCell>
                  <Badge
                    variant={
                      k.state === "active"
                        ? "success"
                        : k.state === "retiring"
                          ? "warning"
                          : "destructive"
                    }
                  >
                    {keyState(k.state)}
                  </Badge>
                  {k.retire_at && k.state === "retiring" && (
                    <span className="ml-2 text-xs text-muted-foreground">
                      {t("page.plugins.remote.key_retire_at", {
                        at: fmtTime(k.retire_at),
                      })}
                    </span>
                  )}
                </TableCell>
                <TableCell className="max-w-[16rem]">
                  <code className="block truncate font-mono text-xs">
                    {k.public_key}
                  </code>
                  <button
                    type="button"
                    className="text-xs text-primary underline-offset-2 hover:underline"
                    onClick={() => void copy(k.key_id, k.public_key)}
                  >
                    {copied === k.key_id
                      ? t("page.plugins.remote.copied")
                      : t("page.plugins.remote.key_copy")}
                  </button>
                </TableCell>
                <TableCell className="text-xs">
                  {fmtTime(k.created_at)}
                </TableCell>
                <TableCell className="text-right">
                  {k.state !== "revoked" && (
                    <span className="inline-flex items-center gap-1.5">
                      <SensitiveBadge />
                      <SuperAdminHint allowed={isSuperAdmin}>
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          disabled={busy || !isSuperAdmin}
                          onClick={() => setRevokeKey(k.key_id)}
                          data-testid={`remote-key-revoke-${k.key_id}`}
                        >
                          {t("page.plugins.remote.key_revoke")}
                        </Button>
                      </SuperAdminHint>
                    </span>
                  )}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      <ConfirmDialog
        open={rotateOpen}
        title={t("page.plugins.remote.key_rotate_title")}
        description={t("page.plugins.remote.key_rotate_desc")}
        confirmLabel={t("page.plugins.remote.key_rotate")}
        testId="remote-key-rotate-confirm"
        onCancel={() => setRotateOpen(false)}
        onConfirm={() => void rotate()}
      />
      <ConfirmDialog
        open={revokeKey !== null}
        title={t("page.plugins.remote.key_revoke_title")}
        description={t("page.plugins.remote.key_revoke_desc")}
        confirmLabel={t("page.plugins.remote.key_revoke")}
        destructive
        testId="remote-key-revoke-confirm"
        onCancel={() => setRevokeKey(null)}
        onConfirm={() => revokeKey && void revoke(revokeKey)}
      />
    </div>
  );
}

function AllowSection({
  pluginId,
  overview,
  isSuperAdmin,
  run,
  onChanged,
}: {
  pluginId: string;
  overview: RemoteOverview;
  isSuperAdmin: boolean;
  run: Runner;
  onChanged: () => Promise<void>;
}) {
  const { t } = useTranslation();
  const kindLabel = useAllowKindLabel();
  const [busy, setBusy] = useState(false);
  const [addOpen, setAddOpen] = useState(false);

  const add = async (body: Parameters<typeof addRemoteAllow>[1]) => {
    setBusy(true);
    setAddOpen(false);
    try {
      const ok = await run(
        (token) => addRemoteAllow(pluginId, body, token),
        t("page.plugins.remote.allow_added"),
      );
      if (ok) await onChanged();
    } finally {
      setBusy(false);
    }
  };

  const remove = async (id: number) => {
    setBusy(true);
    try {
      const ok = await run(
        (_token) => deleteRemoteAllow(pluginId, id).then(() => true),
        t("page.plugins.remote.allow_deleted"),
      );
      if (ok) await onChanged();
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="space-y-2" data-testid="remote-allowlist">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h4 className="text-xs font-semibold">
          {t("page.plugins.remote.allow_title")}
        </h4>
        <div className="flex items-center gap-2">
          <SensitiveBadge />
          <SuperAdminHint allowed={isSuperAdmin}>
            <Button
              type="button"
              size="sm"
              disabled={busy || !isSuperAdmin}
              onClick={() => setAddOpen(true)}
              data-testid="remote-allow-add"
            >
              <Plus className="mr-1.5 h-3.5 w-3.5" />
              {t("page.plugins.remote.allow_add")}
            </Button>
          </SuperAdminHint>
        </div>
      </div>
      <p className="text-xs text-muted-foreground">
        {t("page.plugins.remote.allow_desc")}
      </p>
      {overview.allowlist.length === 0 ? (
        <p className="text-xs text-muted-foreground">
          {t("page.plugins.remote.allow_empty")}
        </p>
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{t("page.plugins.remote.allow_kind")}</TableHead>
              <TableHead>{t("page.plugins.remote.allow_value")}</TableHead>
              <TableHead>{t("page.plugins.remote.allow_ports")}</TableHead>
              <TableHead>{t("page.plugins.remote.allow_note")}</TableHead>
              <TableHead />
            </TableRow>
          </TableHeader>
          <TableBody>
            {overview.allowlist.map((r) => (
              <TableRow key={r.id} data-testid={`remote-allow-${r.id}`}>
                <TableCell className="text-xs">{kindLabel(r.kind)}</TableCell>
                <TableCell className="font-mono text-xs">{r.value}</TableCell>
                <TableCell className="font-mono text-xs">
                  {r.ports.join(", ") || "443"}
                </TableCell>
                <TableCell className="text-xs">{r.note || "—"}</TableCell>
                <TableCell className="text-right">
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    disabled={busy}
                    onClick={() => void remove(r.id)}
                    data-testid={`remote-allow-delete-${r.id}`}
                  >
                    {t("action.delete")}
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      {addOpen && (
        <AllowDialog
          open
          busy={busy}
          onCancel={() => setAddOpen(false)}
          onSubmit={(b) => void add(b)}
        />
      )}
    </div>
  );
}
