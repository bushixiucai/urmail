import { FormEvent, useCallback, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Layers, RefreshCw, ShieldAlert } from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { InlineAlert, PageHeader } from "@/components/console";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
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
import {
  listCapabilities,
  runUpgradePreflightCheck,
  setDefaultCapability,
} from "./api";
import type {
  CapabilityProviderRecord,
  UpgradePreflightItem,
  UpgradePreflightReport,
} from "./types";
import { PluginsGovernanceTabs } from "./plugins-governance-tabs";
import { SyncPolicyPanel } from "@/features/system/sync-policy-panel";
import { TrashBackfillPanel } from "@/features/system/trash-backfill-panel";

export function PluginsGovernancePage() {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();
  const errorMessageRef = useRef(errorMessage);
  errorMessageRef.current = errorMessage;

  const auth = useOptionalAuth();
  const canWritePlugins = auth ? auth.hasPermission("plugins:write") : true;

  const [capabilities, setCapabilities] = useState<CapabilityProviderRecord[]>(
    [],
  );
  const [loadingCaps, setLoadingCaps] = useState(true);
  const [capsError, setCapsError] = useState<string | null>(null);
  const [settingDefaultKey, setSettingDefaultKey] = useState<string | null>(
    null,
  );

  const [targetVersion, setTargetVersion] = useState("");
  const [preflightLoading, setPreflightLoading] = useState(false);
  const [preflightError, setPreflightError] = useState<string | null>(null);
  const [preflightReport, setPreflightReport] =
    useState<UpgradePreflightReport | null>(null);

  const loadCaps = useCallback(async () => {
    setLoadingCaps(true);
    setCapsError(null);
    try {
      const res = await listCapabilities();
      setCapabilities(res);
    } catch (err: unknown) {
      setCapsError(errorMessageRef.current(err));
    } finally {
      setLoadingCaps(false);
    }
  }, []);

  useEffect(() => {
    void loadCaps();
  }, [loadCaps]);

  const handleSetDefault = async (cap: string, pluginId: string) => {
    const key = `${cap}:${pluginId}`;
    setSettingDefaultKey(key);
    try {
      await setDefaultCapability(cap, pluginId);
      toast.success(t("page.open_platform.plugins.capability_default_saved"));
      await loadCaps();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setSettingDefaultKey(null);
    }
  };

  const handleRunPreflight = async (e: FormEvent) => {
    e.preventDefault();
    const ver = targetVersion.trim();
    if (!ver) return;
    setPreflightLoading(true);
    setPreflightError(null);
    try {
      const report = await runUpgradePreflightCheck(ver);
      setPreflightReport(report);
    } catch (err: unknown) {
      setPreflightError(errorMessage(err));
      setPreflightReport(null);
    } finally {
      setPreflightLoading(false);
    }
  };

  return (
    <div className="space-y-8">
      <PageHeader
        title={t("page.plugins.governance_title", {
          defaultValue: "Capabilities & Upgrade Governance",
        })}
        description={t("page.plugins.governance_desc", {
          defaultValue:
            "Manage default capability providers and run core upgrade pre-flight compatibility checks across plugins and themes.",
        })}
      />

      <PluginsGovernanceTabs active="governance" />

      {/* Capability Providers */}
      <section className="space-y-4">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2">
            <Layers className="h-4 w-4 text-primary" />
            <h2 className="text-base font-semibold">
              {t("page.open_platform.plugins.capabilities_title")}
            </h2>
          </div>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            onClick={() => void loadCaps()}
            disabled={loadingCaps}
          >
            <RefreshCw className="h-3.5 w-3.5 mr-1" />
            {t("action.refresh", { defaultValue: "Refresh" })}
          </Button>
        </div>

        {capsError && (
          <InlineAlert
            variant="destructive"
            title={t("common.load_failed", { defaultValue: "Failed to load" })}
            message={capsError}
          />
        )}

        <div className="rounded-lg border border-border bg-card overflow-hidden">
          {loadingCaps && capabilities.length === 0 ? (
            <div className="p-4 space-y-2">
              <Skeleton className="h-10 w-full" />
              <Skeleton className="h-10 w-full" />
            </div>
          ) : capabilities.length === 0 ? (
            <div className="p-6 text-center text-xs text-muted-foreground">
              {t("page.open_platform.plugins.capabilities_empty")}
            </div>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>
                    {t("page.open_platform.plugins.capability_col_capability")}
                  </TableHead>
                  <TableHead>
                    {t("page.plugins.col_plugin", { defaultValue: "Plugin" })}
                  </TableHead>
                  <TableHead>
                    {t("page.plugins.version", { defaultValue: "Version" })}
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
                {capabilities.map((cap) => {
                  const key = `${cap.capability}:${cap.plugin_id}`;
                  return (
                    <TableRow key={key}>
                      <TableCell className="font-mono text-xs font-medium">
                        {cap.capability}
                      </TableCell>
                      <TableCell className="text-xs">{cap.plugin_id}</TableCell>
                      <TableCell className="font-mono text-xs text-muted-foreground">
                        v{cap.version}
                      </TableCell>
                      <TableCell>
                        <div className="flex items-center gap-1.5">
                          <Badge
                            variant={cap.enabled ? "success" : "secondary"}
                          >
                            {cap.enabled
                              ? t("page.plugins.status_running", {
                                  defaultValue: "running",
                                })
                              : t("page.plugins.status_stopped", {
                                  defaultValue: "stopped",
                                })}
                          </Badge>
                          {cap.is_default && (
                            <Badge variant="default">
                              {t("page.plugins.default_provider", {
                                defaultValue: "Default",
                              })}
                            </Badge>
                          )}
                        </div>
                      </TableCell>
                      <TableCell className="text-right">
                        {!cap.is_default && canWritePlugins && (
                          <Button
                            size="sm"
                            variant="outline"
                            disabled={settingDefaultKey === key}
                            onClick={() =>
                              void handleSetDefault(
                                cap.capability,
                                cap.plugin_id,
                              )
                            }
                          >
                            {t("page.plugins.set_default", {
                              defaultValue: "Set Default",
                            })}
                          </Button>
                        )}
                      </TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
          )}
        </div>
      </section>

      {/* Upgrade Pre-flight Check (Plugins + Themes) */}
      <section className="space-y-4">
        <div className="flex items-center gap-2">
          <ShieldAlert className="h-4 w-4 text-primary" />
          <h2 className="text-base font-semibold">
            {t("page.plugins.preflight_title", {
              defaultValue: "Upgrade Pre-flight Check",
            })}
          </h2>
        </div>

        <form
          onSubmit={handleRunPreflight}
          className="rounded-lg border border-border bg-card p-4 flex flex-wrap items-center gap-3"
        >
          <Input
            value={targetVersion}
            onChange={(e) => setTargetVersion(e.target.value)}
            placeholder={t("page.plugins.preflight_placeholder", {
              defaultValue: "Target core version (e.g. 2.1.0)",
            })}
            className="max-w-xs font-mono text-xs"
            required
          />
          <Button type="submit" size="sm" disabled={preflightLoading}>
            {preflightLoading
              ? t("page.plugins.preflight_running", {
                  defaultValue: "Checking…",
                })
              : t("page.plugins.preflight_run", {
                  defaultValue: "Run Pre-flight Check",
                })}
          </Button>
        </form>

        {preflightError && (
          <InlineAlert
            variant="destructive"
            title={t("common.load_failed", { defaultValue: "Check failed" })}
            message={preflightError}
          />
        )}

        {preflightReport && (
          <div className="space-y-4">
            <h3 className="text-sm font-semibold">
              {t("page.plugins.preflight_plugins_section", {
                defaultValue: "Plugins Compatibility",
              })}
            </h3>
            <div className="grid gap-4 md:grid-cols-3">
              <PreflightBucketCard
                title={t("page.plugins.preflight_compatible", {
                  defaultValue: "Compatible",
                })}
                items={preflightReport.compatible ?? []}
                variant="success"
              />
              <PreflightBucketCard
                title={t("page.plugins.preflight_will_disable", {
                  defaultValue: "Will Disable",
                })}
                items={preflightReport.will_disable ?? []}
                variant="destructive"
              />
              <PreflightBucketCard
                title={t("page.plugins.preflight_updates", {
                  defaultValue: "Updates Available",
                })}
                items={preflightReport.available_updates ?? []}
                variant="warning"
              />
            </div>

            <h3 className="text-sm font-semibold pt-2">
              {t("page.plugins.preflight_themes_section", {
                defaultValue: "Themes Compatibility",
              })}
            </h3>
            <div className="grid gap-4 md:grid-cols-3">
              <PreflightBucketCard
                title={t("page.plugins.preflight_compatible", {
                  defaultValue: "Compatible",
                })}
                items={preflightReport.theme_compatible ?? []}
                variant="success"
              />
              <PreflightBucketCard
                title={t("page.plugins.preflight_will_disable", {
                  defaultValue: "Will Disable",
                })}
                items={preflightReport.theme_will_disable ?? []}
                variant="destructive"
              />
              <PreflightBucketCard
                title={t("page.plugins.preflight_updates", {
                  defaultValue: "Updates Available",
                })}
                items={preflightReport.theme_available_updates ?? []}
                variant="warning"
              />
            </div>
          </div>
        )}
      </section>

      {/* M5：可写来源同步策略 / 存量墓碑清理（仅超级管理员可见） */}
      <SyncPolicyPanel />
      <TrashBackfillPanel />
    </div>
  );
}

function PreflightBucketCard({
  title,
  items,
  variant,
}: {
  title: string;
  items: UpgradePreflightItem[];
  variant: "success" | "destructive" | "warning";
}) {
  const { t } = useTranslation();
  return (
    <div className="rounded-lg border border-border bg-card p-4 space-y-2.5">
      <div className="flex items-center justify-between">
        <span className="text-xs font-semibold">{title}</span>
        <Badge variant={variant}>{items.length}</Badge>
      </div>
      {items.length === 0 ? (
        <p className="text-xs text-muted-foreground">
          {t("common.none", { defaultValue: "None" })}
        </p>
      ) : (
        <ul className="space-y-1.5 text-xs">
          {items.map((item) => (
            <li
              key={item.id}
              className="rounded border border-border/60 bg-muted/20 px-2.5 py-1.5 space-y-0.5"
            >
              <div className="font-medium flex items-center justify-between gap-2">
                <span className="truncate">{item.name ?? item.id}</span>
                {item.current_version && (
                  <span className="font-mono text-[11px] text-muted-foreground">
                    v{item.current_version}
                  </span>
                )}
              </div>
              {item.compatible_version && (
                <div className="text-[11px] text-primary">
                  → v{item.compatible_version}
                </div>
              )}
              {item.failed_contracts && item.failed_contracts.length > 0 && (
                <div className="text-[11px] text-destructive">
                  {item.failed_contracts
                    .map((fc) => `${fc.id}: ${fc.required} (${fc.actual})`)
                    .join("; ")}
                </div>
              )}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
