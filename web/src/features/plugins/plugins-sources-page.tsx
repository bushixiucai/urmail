import { FormEvent, useCallback, useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Plus, RefreshCw, ShieldCheck, Trash2 } from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { InlineAlert, PageHeader } from "@/components/console";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { formatH23DateTime } from "@/lib/format-h23";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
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
import { StepUpDialog } from "@/features/openplatform/step-up-dialog";
import {
  isStepUpCancelled,
  useStepUpRetry,
} from "@/features/openplatform/use-step-up-retry";
import {
  addCatalogSource,
  addTrustedPublisher,
  deleteCatalogSource,
  invalidateConsolePluginQueries,
  listCatalogSources,
  listTrustedPublishers,
  revokeTrustedPublisher,
  syncCatalogSource,
} from "./api";
import type { CatalogSourceRecord, TrustedPublisherRecord } from "./types";
import { PluginsGovernanceTabs } from "./plugins-governance-tabs";
import {
  SuperAdminHint,
  usePluginLifecycleErrorMessage,
  usePluginSuperAdmin,
} from "./plugin-lifecycle";

type StepUpAction =
  | {
      kind: "add_trusted_publisher";
      payload: { publisher: string; public_key_b64: string };
    }
  | { kind: "revoke_trusted_publisher"; publisher: string };

export function PluginsSourcesPage() {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const errorMessage = useApiErrorMessage();
  const errorMessageRef = useRef(errorMessage);
  errorMessageRef.current = errorMessage;

  const auth = useOptionalAuth();
  const canWritePlugins = auth ? auth.hasPermission("plugins:write") : true;
  // Adding / deleting catalog sources is super-admin-only (403 FORBIDDEN).
  const isSuperAdmin = usePluginSuperAdmin();
  const lifecycleErrorMessage = usePluginLifecycleErrorMessage();
  const { withStepUp, stepUpDialog } = useStepUpRetry();

  const [sources, setSources] = useState<CatalogSourceRecord[]>([]);
  const [publishers, setPublishers] = useState<TrustedPublisherRecord[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [syncingSourceId, setSyncingSourceId] = useState<string | null>(null);
  const [stepUpAction, setStepUpAction] = useState<StepUpAction | null>(null);

  // Add source form
  const [sourceName, setSourceName] = useState("");
  const [sourceUrl, setSourceUrl] = useState("");
  const [sourcePublisher, setSourcePublisher] = useState("");
  const [sourcePublicKey, setSourcePublicKey] = useState("");

  // Add publisher form
  const [pubName, setPubName] = useState("");
  const [pubKey, setPubKey] = useState("");

  const loadAll = useCallback(async () => {
    setLoading(true);
    setLoadError(null);
    try {
      const [srcRes, pubRes] = await Promise.all([
        listCatalogSources(),
        listTrustedPublishers(),
      ]);
      setSources(srcRes);
      setPublishers(pubRes);
    } catch (err: unknown) {
      setLoadError(errorMessageRef.current(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const handleSync = async (source: CatalogSourceRecord) => {
    const sid = String(source.id);
    setSyncingSourceId(sid);
    try {
      await syncCatalogSource(sid);
      toast.success(t("page.open_platform.plugins.catalog_source_synced"));
      await Promise.all([
        loadAll(),
        invalidateConsolePluginQueries(queryClient),
      ]);
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setSyncingSourceId(null);
    }
  };

  const handleAddSource = (e: FormEvent) => {
    e.preventDefault();
    if (
      !isSuperAdmin ||
      !sourceName.trim() ||
      !sourceUrl.trim() ||
      !sourcePublisher.trim() ||
      !sourcePublicKey.trim()
    ) {
      return;
    }
    const payload = {
      name: sourceName.trim(),
      index_url: sourceUrl.trim(),
      publisher: sourcePublisher.trim(),
      public_key_b64: sourcePublicKey.trim(),
    };
    void (async () => {
      try {
        // Step-Up is only asked for when the backend answers STEP_UP_REQUIRED;
        // a non-super admin gets 403 FORBIDDEN first and is never prompted.
        await withStepUp((stepUpToken) =>
          addCatalogSource(payload, stepUpToken),
        );
        toast.success(t("page.open_platform.plugins.catalog_source_added"));
        setSourceName("");
        setSourceUrl("");
        setSourcePublisher("");
        setSourcePublicKey("");
        await Promise.all([
          loadAll(),
          invalidateConsolePluginQueries(queryClient),
        ]);
      } catch (err: unknown) {
        if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
      }
    })();
  };

  const handleDeleteSource = async (source: CatalogSourceRecord) => {
    try {
      await withStepUp((stepUpToken) =>
        deleteCatalogSource(source.id, stepUpToken),
      );
      toast.success(t("page.open_platform.plugins.catalog_source_deleted"));
      await Promise.all([
        loadAll(),
        invalidateConsolePluginQueries(queryClient),
      ]);
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
    }
  };

  const handleAddPublisher = (e: FormEvent) => {
    e.preventDefault();
    if (!pubName.trim() || !pubKey.trim()) return;
    setStepUpAction({
      kind: "add_trusted_publisher",
      payload: {
        publisher: pubName.trim(),
        public_key_b64: pubKey.trim(),
      },
    });
  };

  const handleStepUpVerified = async (stepUpToken: string) => {
    if (!stepUpAction) return;
    const action = stepUpAction;
    setStepUpAction(null);

    try {
      if (action.kind === "add_trusted_publisher") {
        await addTrustedPublisher(action.payload, stepUpToken);
        toast.success(t("page.open_platform.plugins.publisher_added"));
        setPubName("");
        setPubKey("");
        await Promise.all([
          loadAll(),
          invalidateConsolePluginQueries(queryClient),
        ]);
      } else if (action.kind === "revoke_trusted_publisher") {
        await revokeTrustedPublisher(action.publisher, stepUpToken);
        toast.success(t("page.open_platform.plugins.publisher_revoked"));
        await Promise.all([
          loadAll(),
          invalidateConsolePluginQueries(queryClient),
        ]);
      }
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    }
  };

  return (
    <div className="space-y-8">
      <PageHeader
        title={t("page.plugins.sources_title", {
          defaultValue: "Catalog Sources & Trusted Publishers",
        })}
        description={t("page.plugins.sources_desc", {
          defaultValue:
            "Manage signed index subscriptions and Ed25519 publisher trust keys shared by Plugins and Themes.",
        })}
      />

      <PluginsGovernanceTabs active="sources" />

      {loadError && (
        <InlineAlert
          variant="destructive"
          title={t("common.load_failed", { defaultValue: "Failed to load" })}
          message={loadError}
          action={
            <Button size="sm" variant="outline" onClick={() => void loadAll()}>
              <RefreshCw className="h-3.5 w-3.5 mr-1" />
              {t("action.retry", { defaultValue: "Retry" })}
            </Button>
          }
        />
      )}

      {/* Catalog Sources */}
      <section className="space-y-4">
        <div className="flex items-center justify-between">
          <h2 className="text-base font-semibold">
            {t("page.plugins.catalog_sources_heading", {
              defaultValue: "Catalog Sources",
            })}
          </h2>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            onClick={() => void loadAll()}
            disabled={loading}
          >
            <RefreshCw className="h-3.5 w-3.5 mr-1" />
            {t("action.refresh", { defaultValue: "Refresh" })}
          </Button>
        </div>

        <div className="rounded-lg border border-border bg-card overflow-hidden">
          {loading && sources.length === 0 ? (
            <div className="p-4 space-y-2">
              <Skeleton className="h-10 w-full" />
              <Skeleton className="h-10 w-full" />
            </div>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>
                    {t("page.plugins.source_name", { defaultValue: "Name" })}
                  </TableHead>
                  <TableHead>
                    {t("page.plugins.source_url", {
                      defaultValue: "Index URL",
                    })}
                  </TableHead>
                  <TableHead>
                    {t("page.plugins.publisher", { defaultValue: "Publisher" })}
                  </TableHead>
                  <TableHead>
                    {t("page.plugins.last_synced", {
                      defaultValue: "Last Synced",
                    })}
                  </TableHead>
                  <TableHead className="text-right">
                    {t("page.open_platform.plugins.actions")}
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {sources.length === 0 ? (
                  <TableRow>
                    <TableCell
                      colSpan={5}
                      className="text-center text-xs text-muted-foreground py-6"
                    >
                      {t("page.plugins.no_sources", {
                        defaultValue: "No catalog sources configured.",
                      })}
                    </TableCell>
                  </TableRow>
                ) : (
                  sources.map((src) => {
                    const sid = String(src.id);
                    return (
                      <TableRow key={sid}>
                        <TableCell className="font-medium text-xs">
                          {src.name}
                          {src.last_error && (
                            <p className="text-[11px] text-destructive mt-0.5">
                              {src.last_error}
                            </p>
                          )}
                        </TableCell>
                        <TableCell className="font-mono text-xs text-muted-foreground max-w-[260px] truncate">
                          {src.index_url}
                        </TableCell>
                        <TableCell className="text-xs">
                          {src.publisher}
                        </TableCell>
                        <TableCell className="text-xs text-muted-foreground">
                          {src.last_synced_at
                            ? formatH23DateTime(src.last_synced_at)
                            : "-"}
                        </TableCell>
                        <TableCell className="text-right">
                          <div className="inline-flex items-center gap-1.5">
                            {canWritePlugins && (
                              <>
                                <Button
                                  size="sm"
                                  variant="outline"
                                  disabled={syncingSourceId === sid}
                                  onClick={() => void handleSync(src)}
                                >
                                  <RefreshCw
                                    className={cn(
                                      "h-3.5 w-3.5 mr-1",
                                      syncingSourceId === sid && "animate-spin",
                                    )}
                                  />
                                  {t("page.plugins.sync", {
                                    defaultValue: "Sync",
                                  })}
                                </Button>
                                <SuperAdminHint allowed={isSuperAdmin}>
                                  <Button
                                    size="sm"
                                    variant="ghost"
                                    disabled={!isSuperAdmin}
                                    aria-label={t(
                                      "page.open_platform.plugins.catalog_delete_source",
                                    )}
                                    onClick={() => void handleDeleteSource(src)}
                                  >
                                    <Trash2 className="h-3.5 w-3.5 text-destructive" />
                                  </Button>
                                </SuperAdminHint>
                              </>
                            )}
                          </div>
                        </TableCell>
                      </TableRow>
                    );
                  })
                )}
              </TableBody>
            </Table>
          )}
        </div>

        {canWritePlugins && (
          <form
            onSubmit={handleAddSource}
            className="rounded-lg border border-border bg-card p-4 space-y-3"
          >
            <h3 className="text-xs font-semibold">
              {t("page.plugins.add_source_title", {
                defaultValue: "Add Catalog Source",
              })}
            </h3>
            <div className="grid gap-3 sm:grid-cols-2">
              <Input
                value={sourceName}
                onChange={(e) => setSourceName(e.target.value)}
                placeholder={t("page.plugins.source_name_placeholder", {
                  defaultValue: "Source name (e.g. Official)",
                })}
                required
              />
              <Input
                value={sourceUrl}
                onChange={(e) => setSourceUrl(e.target.value)}
                placeholder="https://registry.example.com/index.json"
                required
              />
              <Input
                value={sourcePublisher}
                onChange={(e) => setSourcePublisher(e.target.value)}
                placeholder={t("page.plugins.publisher_placeholder", {
                  defaultValue: "Publisher ID",
                })}
                required
              />
              <Input
                value={sourcePublicKey}
                onChange={(e) => setSourcePublicKey(e.target.value)}
                placeholder={t("page.plugins.public_key_placeholder", {
                  defaultValue: "Ed25519 public key (base64)",
                })}
                className="font-mono text-xs"
                required
              />
            </div>
            <div className="flex justify-end">
              <SuperAdminHint allowed={isSuperAdmin}>
                <Button type="submit" size="sm" disabled={!isSuperAdmin}>
                  <Plus className="h-3.5 w-3.5 mr-1" />
                  {t("page.plugins.add_source_btn", {
                    defaultValue: "Add Source",
                  })}
                </Button>
              </SuperAdminHint>
            </div>
          </form>
        )}
      </section>

      {/* Trusted Publishers */}
      <section className="space-y-4">
        <div className="flex items-center gap-2">
          <ShieldCheck className="h-4 w-4 text-primary" />
          <h2 className="text-base font-semibold">
            {t("page.plugins.trusted_publishers_heading", {
              defaultValue: "Trusted Publishers",
            })}
          </h2>
        </div>

        <div className="rounded-lg border border-border bg-card overflow-hidden">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>
                  {t("page.plugins.publisher", { defaultValue: "Publisher" })}
                </TableHead>
                <TableHead>
                  {t("page.plugins.public_key", { defaultValue: "Public Key" })}
                </TableHead>
                <TableHead>
                  {t("page.plugins.col_status", { defaultValue: "Status" })}
                </TableHead>
                <TableHead className="text-right">
                  {t("page.open_platform.plugins.actions")}
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {publishers.length === 0 ? (
                <TableRow>
                  <TableCell
                    colSpan={4}
                    className="text-center text-xs text-muted-foreground py-6"
                  >
                    {t("page.plugins.no_publishers", {
                      defaultValue: "No trusted publishers configured.",
                    })}
                  </TableCell>
                </TableRow>
              ) : (
                publishers.map((pub) => (
                  <TableRow key={`${pub.publisher}-${pub.public_key_b64}`}>
                    <TableCell className="text-xs font-medium">
                      {pub.publisher}
                      {pub.builtin && (
                        <Badge variant="secondary" className="ml-2 text-[10px]">
                          {t("page.plugins.builtin", {
                            defaultValue: "Built-in",
                          })}
                        </Badge>
                      )}
                    </TableCell>
                    <TableCell className="font-mono text-xs text-muted-foreground max-w-[260px] truncate">
                      {pub.public_key_b64}
                    </TableCell>
                    <TableCell>
                      {pub.revoked_at ? (
                        <Badge variant="destructive">
                          {t("page.plugins.revoked", {
                            defaultValue: "Revoked",
                          })}
                        </Badge>
                      ) : (
                        <Badge variant="success">
                          {t("page.plugins.trusted", {
                            defaultValue: "Trusted",
                          })}
                        </Badge>
                      )}
                    </TableCell>
                    <TableCell className="text-right">
                      {!pub.revoked_at && !pub.builtin && canWritePlugins && (
                        <Button
                          size="sm"
                          variant="outline"
                          onClick={() =>
                            setStepUpAction({
                              kind: "revoke_trusted_publisher",
                              publisher: pub.publisher,
                            })
                          }
                        >
                          {t("page.plugins.revoke", { defaultValue: "Revoke" })}
                        </Button>
                      )}
                    </TableCell>
                  </TableRow>
                ))
              )}
            </TableBody>
          </Table>
        </div>

        {canWritePlugins && (
          <form
            onSubmit={handleAddPublisher}
            className="rounded-lg border border-border bg-card p-4 space-y-3"
          >
            <h3 className="text-xs font-semibold">
              {t("page.plugins.add_publisher_title", {
                defaultValue: "Add Trusted Publisher",
              })}
            </h3>
            <div className="grid gap-3 sm:grid-cols-2">
              <Input
                value={pubName}
                onChange={(e) => setPubName(e.target.value)}
                placeholder={t("page.plugins.publisher_placeholder", {
                  defaultValue: "Publisher ID",
                })}
                required
              />
              <Input
                value={pubKey}
                onChange={(e) => setPubKey(e.target.value)}
                placeholder={t("page.plugins.public_key_placeholder", {
                  defaultValue: "Ed25519 public key (base64)",
                })}
                className="font-mono text-xs"
                required
              />
            </div>
            <div className="flex justify-end">
              <Button type="submit" size="sm">
                <Plus className="h-3.5 w-3.5 mr-1" />
                {t("page.plugins.add_publisher_btn", {
                  defaultValue: "Add Publisher",
                })}
              </Button>
            </div>
          </form>
        )}
      </section>

      <StepUpDialog
        open={Boolean(stepUpAction)}
        onOpenChange={(open) => {
          if (!open) setStepUpAction(null);
        }}
        onVerified={(token) => {
          void handleStepUpVerified(token);
        }}
      />
      {stepUpDialog}
    </div>
  );
}
