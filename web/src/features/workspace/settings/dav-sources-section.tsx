import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Link2, Trash2 } from "lucide-react";
import { Link, useInRouterContext } from "react-router-dom";
import { useWorkspaceTheme } from "../workspace-theme-context";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { mailboxRequest } from "@/features/webmail/mailbox-api";
import {
  davSourcesKey,
  davSourcesPath,
  useDAVSources,
  type DAVSource,
  type DAVSourceKind,
} from "../dav-sources";
import { vellumInput } from "../components/vellum";
import { SyncIssuesPanel } from "../sync/sync-issues-panel";
import { SyncLinkPanel } from "../sync/sync-link-panel";

const inputCls = vellumInput + " h-9 w-full text-sm";
const alertDanger =
  "rounded-lg border border-[var(--um-danger-border)] bg-[var(--um-danger-fill-soft)] px-3 py-2 text-xs text-[var(--um-danger-text)]";

type ProviderSource = {
  plugin_id: string;
  id: string;
  name: string;
  kind: DAVSourceKind;
};
function providerKey(source: ProviderSource) {
  return `provider:${source.kind}/${source.plugin_id}/${source.id}`;
}

/** 回收站入口（路由环境外退化为普通链接）。 */
function TrashLink() {
  const { t } = useTranslation();
  const inRouter = useInRouterContext();
  const className =
    "inline-flex items-center gap-1.5 text-xs font-medium text-[var(--um-ink-secondary)] underline-offset-4 hover:text-[var(--um-ink)] hover:underline";
  const content = (
    <>
      <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
      {t("workspace.sync.trash_link")}
    </>
  );
  return inRouter ? (
    <Link to="/workspace/trash" className={className}>
      {content}
    </Link>
  ) : (
    <a href="/workspace/trash" className={className}>
      {content}
    </a>
  );
}

export function DAVSourcesSection() {
  const { t, i18n } = useTranslation();
  const [selection, setSelection] = useState("calendar");
  const safeMode = useWorkspaceTheme()?.safeMode?.active === true;
  const providers = useQuery({
    queryKey: [...davSourcesKey(), "providers", safeMode],
    queryFn: ({ signal }) =>
      mailboxRequest<{ providers: ProviderSource[] }>(
        davSourcesPath + "/providers",
        { signal },
      ),
    enabled: Boolean(davSourcesKey()[1]) && !safeMode,
  });
  const available = safeMode ? [] : (providers.data?.providers ?? []);
  const selectedProvider = available.find(
    (item) => providerKey(item) === selection,
  );
  const kind =
    selectedProvider?.kind ??
    (selection === "contacts" ? "contacts" : "calendar");
  const [revoking, setRevoking] = useState<number | null>(null);
  const [bindStatus, setBindStatus] = useState<"idle" | "pending" | "error">(
    "idle",
  );
  const queryClient = useQueryClient();
  const sources = useDAVSources();
  const reload = () =>
    queryClient.invalidateQueries({ queryKey: davSourcesKey() });
  const manage = useMutation({
    mutationFn: ({
      id,
      action,
    }: {
      id: number;
      action: "refresh" | "revoke";
    }) =>
      action === "refresh"
        ? mailboxRequest(
            `${davSourcesPath}/${id}/refresh${safeMode ? "?safe_mode=1" : ""}`,
            { method: "POST" },
          )
        : mailboxRequest(`${davSourcesPath}/${id}`, { method: "DELETE" }),
    onSettled: reload,
    onSuccess: () => setRevoking(null),
  });

  async function bindSource(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (bindStatus === "pending") return;
    const form = event.currentTarget;
    const data = new FormData(form);
    setBindStatus("pending");
    try {
      await mailboxRequest<DAVSource>(davSourcesPath, {
        method: "POST",
        body: {
          kind,
          name: String(data.get("name") ?? ""),
          ...(selectedProvider
            ? {
                plugin_id: selectedProvider.plugin_id,
                provider_id: selectedProvider.id,
              }
            : {
                endpoint: String(data.get("endpoint") ?? ""),
                username: String(data.get("username") ?? ""),
                password: String(data.get("password") ?? ""),
              }),
        },
      });
      form.reset();
      setBindStatus("idle");
      await reload();
    } catch {
      setBindStatus("error");
    } finally {
      const input = form.elements.namedItem("password");
      if (input instanceof HTMLInputElement) input.value = "";
    }
  }

  const boundSources = sources.data?.sources ?? [];

  return (
    <section className="space-y-5">
      {sources.isPending && (
        <p role="status" className="text-xs text-[var(--um-ink-muted)]">
          {t("workspace.dav.loading")}
        </p>
      )}
      {sources.isError && (
        <p role="alert" className={alertDanger}>
          {t("workspace.dav.load_error")}
        </p>
      )}
      {!sources.isPending && !sources.isError && boundSources.length === 0 && (
        <div
          data-testid="dav-sources-empty"
          className="rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] p-5"
        >
          <EmptyState
            icon={<Link2 className="h-5 w-5" />}
            title={t("workspace.dav.title")}
            description={t("workspace.dav.description")}
          />
        </div>
      )}
      {boundSources.length > 0 && (
        <div className="divide-y divide-[var(--um-border)] overflow-hidden rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)]">
          {boundSources.map((source) => (
            <div key={source.id} className="space-y-3 px-5 py-4">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div>
                  <p className="text-[13px] font-semibold text-[var(--um-ink)]">
                    {source.name}
                  </p>
                  <p className="mt-0.5 text-xs text-[var(--um-ink-muted)]">
                    {source.kind === "calendar"
                      ? t("workspace.dav.caldav")
                      : t("workspace.dav.carddav")}
                    {source.last_synced_at &&
                      " · " +
                        new Intl.DateTimeFormat(i18n.language, {
                          dateStyle: "medium",
                          timeStyle: "short",
                        }).format(new Date(source.last_synced_at))}
                  </p>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  {revoking === source.id ? (
                    <>
                      <span className="text-xs text-[var(--um-ink-secondary)]">
                        {t("workspace.dav.revoke_description")}
                      </span>
                      <Button
                        variant="ghost"
                        size="sm"
                        className="rounded-lg border border-[var(--um-danger-border)] bg-[var(--um-danger-fill-soft)] text-[var(--um-danger-text)] hover:bg-[var(--um-danger-fill)] hover:text-[var(--um-danger-text)]"
                        disabled={manage.isPending}
                        onClick={() =>
                          manage.mutate({ id: source.id, action: "revoke" })
                        }
                      >
                        {t("workspace.dav.revoke")}
                      </Button>
                      <Button
                        variant="ghost"
                        size="sm"
                        onClick={() => setRevoking(null)}
                      >
                        {t("workspace.dav.cancel")}
                      </Button>
                    </>
                  ) : (
                    <>
                      <Button
                        variant="outline"
                        size="sm"
                        disabled={
                          manage.isPending ||
                          (safeMode &&
                            source.endpoint.startsWith("provider://"))
                        }
                        onClick={() =>
                          manage.mutate({ id: source.id, action: "refresh" })
                        }
                      >
                        {t("workspace.dav.refresh")}
                      </Button>
                      <Button
                        variant="ghost"
                        size="sm"
                        disabled={manage.isPending}
                        onClick={() => setRevoking(source.id)}
                      >
                        {t("workspace.dav.revoke")}
                      </Button>
                    </>
                  )}
                </div>
              </div>
              <SyncLinkPanel source={source} safeMode={safeMode} />
            </div>
          ))}
        </div>
      )}
      {boundSources.some(
        (source) =>
          source.sync &&
          (source.sync.direction !== "pull" ||
            Object.values(source.sync.counts ?? {}).some((n) => (n ?? 0) > 0)),
      ) && <SyncIssuesPanel sources={boundSources} />}
      <TrashLink />
      {manage.isError && (
        <p role="alert" className={alertDanger}>
          {t("workspace.dav.manage_error")}
        </p>
      )}
      <form
        onSubmit={(event) => void bindSource(event)}
        className="space-y-4 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] p-5"
      >
        <div className="grid gap-4 sm:grid-cols-2">
          <label className="grid gap-2 text-[13px] font-medium text-[var(--um-ink)]">
            {t("workspace.dav.kind")}
            <select
              className={inputCls}
              value={selectedProvider ? selection : kind}
              onChange={(event) => setSelection(event.target.value)}
            >
              <option value="calendar">{t("workspace.dav.caldav")}</option>
              <option value="contacts">{t("workspace.dav.carddav")}</option>
              {available.map((item) => (
                <option key={providerKey(item)} value={providerKey(item)}>
                  {item.name || `${item.plugin_id} · ${item.id}`} ·{" "}
                  {t(
                    item.kind === "calendar"
                      ? "workspace.dav.caldav"
                      : "workspace.dav.carddav",
                  )}
                </option>
              ))}
            </select>
          </label>
          <div className="grid gap-2">
            <Label
              htmlFor="dav-source-name"
              className="text-[13px] font-medium text-[var(--um-ink)]"
            >
              {t("workspace.dav.name")}
            </Label>
            <Input
              name="name"
              id="dav-source-name"
              required
              maxLength={200}
              className={inputCls}
            />
          </div>
          {!selectedProvider && (
            <>
              <div className="grid gap-2 sm:col-span-2">
                <Label
                  htmlFor="dav-source-endpoint"
                  className="text-[13px] font-medium text-[var(--um-ink)]"
                >
                  {t("workspace.dav.endpoint")}
                </Label>
                <Input
                  name="endpoint"
                  id="dav-source-endpoint"
                  type="url"
                  required
                  maxLength={2048}
                  className={inputCls}
                />
              </div>
              <div className="grid gap-2">
                <Label
                  htmlFor="dav-source-username"
                  className="text-[13px] font-medium text-[var(--um-ink)]"
                >
                  {t("workspace.dav.username")}
                </Label>
                <Input
                  name="username"
                  id="dav-source-username"
                  autoComplete="off"
                  maxLength={512}
                  className={inputCls}
                />
              </div>
              <div className="grid gap-2">
                <Label
                  htmlFor="dav-source-password"
                  className="text-[13px] font-medium text-[var(--um-ink)]"
                >
                  {t("workspace.dav.password")}
                </Label>
                <Input
                  name="password"
                  id="dav-source-password"
                  type="password"
                  autoComplete="new-password"
                  maxLength={4096}
                  className={inputCls}
                />
              </div>
            </>
          )}
        </div>
        {bindStatus === "error" && (
          <p role="alert" className={alertDanger}>
            {t("workspace.dav.bind_error")}
          </p>
        )}
        <Button
          type="submit"
          disabled={bindStatus === "pending"}
          className="h-9 rounded-lg px-4 text-[13px] font-semibold"
        >
          {t("workspace.dav.bind")}
        </Button>
      </form>
    </section>
  );
}
