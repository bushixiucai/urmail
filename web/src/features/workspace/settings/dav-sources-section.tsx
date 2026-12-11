import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Link2 } from "lucide-react";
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

type ProviderSource = {
  plugin_id: string;
  id: string;
  name: string;
  kind: DAVSourceKind;
};
function providerKey(source: ProviderSource) {
  return `provider:${source.kind}/${source.plugin_id}/${source.id}`;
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
      {sources.isPending && <p role="status">{t("workspace.dav.loading")}</p>}
      {sources.isError && <p role="alert">{t("workspace.dav.load_error")}</p>}
      {!sources.isPending && !sources.isError && boundSources.length === 0 && (
        <div
          data-testid="dav-sources-empty"
          className="rounded-xl border border-border bg-card p-5"
        >
          <EmptyState
            icon={<Link2 className="h-5 w-5" />}
            title={t("workspace.dav.title")}
            description={t("workspace.dav.description")}
          />
        </div>
      )}
      {boundSources.map((source) => (
        <div
          key={source.id}
          className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-border bg-card p-5"
        >
          <div>
            <p className="font-medium">{source.name}</p>
            <p className="text-sm text-muted-foreground">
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
                <span className="text-sm">
                  {t("workspace.dav.revoke_description")}
                </span>
                <Button
                  variant="destructive"
                  size="sm"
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
                    (safeMode && source.endpoint.startsWith("provider://"))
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
      ))}
      {manage.isError && <p role="alert">{t("workspace.dav.manage_error")}</p>}
      <form
        onSubmit={(event) => void bindSource(event)}
        className="space-y-4 rounded-xl border border-border bg-card p-5"
      >
        <div className="grid gap-4 sm:grid-cols-2">
          <label className="grid gap-2 text-sm font-medium">
            {t("workspace.dav.kind")}
            <select
              className="h-9 rounded-lg border border-input bg-background px-3 text-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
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
            <Label htmlFor="dav-source-name">{t("workspace.dav.name")}</Label>
            <Input name="name" id="dav-source-name" required maxLength={200} />
          </div>
          {!selectedProvider && (
            <>
              <div className="grid gap-2 sm:col-span-2">
                <Label htmlFor="dav-source-endpoint">
                  {t("workspace.dav.endpoint")}
                </Label>
                <Input
                  name="endpoint"
                  id="dav-source-endpoint"
                  type="url"
                  required
                  maxLength={2048}
                />
              </div>
              <div className="grid gap-2">
                <Label htmlFor="dav-source-username">
                  {t("workspace.dav.username")}
                </Label>
                <Input
                  name="username"
                  id="dav-source-username"
                  autoComplete="off"
                  maxLength={512}
                />
              </div>
              <div className="grid gap-2">
                <Label htmlFor="dav-source-password">
                  {t("workspace.dav.password")}
                </Label>
                <Input
                  name="password"
                  id="dav-source-password"
                  type="password"
                  autoComplete="new-password"
                  maxLength={4096}
                />
              </div>
            </>
          )}
        </div>
        {bindStatus === "error" && (
          <p role="alert">{t("workspace.dav.bind_error")}</p>
        )}
        <Button type="submit" disabled={bindStatus === "pending"}>
          {t("workspace.dav.bind")}
        </Button>
      </form>
    </section>
  );
}
