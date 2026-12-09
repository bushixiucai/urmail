import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  CheckCircle2,
  FileArchive,
  Loader2,
  Settings2,
  ShieldAlert,
  ShieldCheck,
  Upload,
} from "lucide-react";
import { InlineAlert } from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { toast } from "@/components/ui/toast";
import { StepUpDialog } from "@/features/openplatform/step-up-dialog";
import { ApiRequestError } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { cn } from "@/lib/utils";
import {
  inspectPluginPackage,
  installFromCatalog,
  uploadPluginPackage,
} from "./api";
import {
  encodeArrayBufferToBase64,
  getCatalogPluginVersion,
  getHighRiskScopes,
  type CatalogPluginEntry,
  type FailedContract,
  type PluginInspectResult,
} from "./types";

export interface ExtensionInstallDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  mode: "upload" | "catalog";
  catalogEntry?: CatalogPluginEntry | null;
  isUpgrade?: boolean;
  installedVersion?: string;
  onSuccess?: (result: {
    pluginId: string;
    enabled: boolean;
  }) => void | Promise<void>;
}

interface CompletedState {
  pluginId: string;
  displayName: string;
  version: string;
  enabled: boolean;
  isUpgrade: boolean;
}

export function ExtensionInstallDialog({
  open,
  onOpenChange,
  mode,
  catalogEntry = null,
  isUpgrade = false,
  installedVersion,
  onSuccess,
}: ExtensionInstallDialogProps) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const errorMessage = useApiErrorMessage();
  const fileInputRef = useRef<HTMLInputElement | null>(null);

  const [dragActive, setDragActive] = useState(false);
  const [selectedFile, setSelectedFile] = useState<File | null>(null);
  const [packageB64, setPackageB64] = useState<string | null>(null);
  const [inspecting, setInspecting] = useState(false);
  const [inspectResult, setInspectResult] =
    useState<PluginInspectResult | null>(null);
  const [inspectError, setInspectError] = useState<string | null>(null);

  const [autoEnable, setAutoEnable] = useState(true);
  const [installing, setInstalling] = useState(false);
  const [stepUpOpen, setStepUpOpen] = useState(false);
  const [incompatibleError, setIncompatibleError] = useState<{
    message: string;
    failedContracts: FailedContract[];
  } | null>(null);
  const [completed, setCompleted] = useState<CompletedState | null>(null);

  const resetState = useCallback(() => {
    setDragActive(false);
    setSelectedFile(null);
    setPackageB64(null);
    setInspecting(false);
    setInspectResult(null);
    setInspectError(null);
    setAutoEnable(true);
    setInstalling(false);
    setStepUpOpen(false);
    setIncompatibleError(null);
    setCompleted(null);
  }, []);

  useEffect(() => {
    if (!open) {
      resetState();
    } else if (mode === "catalog" && catalogEntry) {
      setAutoEnable(catalogEntry.compatible !== false);
      setIncompatibleError(null);
      setCompleted(null);
    }
  }, [open, mode, catalogEntry, resetState]);

  const handleFileSelected = async (file: File | null) => {
    if (!file) return;
    setSelectedFile(file);
    setPackageB64(null);
    setInspectResult(null);
    setInspectError(null);
    setIncompatibleError(null);
    setInspecting(true);
    try {
      const b64 = encodeArrayBufferToBase64(await file.arrayBuffer());
      setPackageB64(b64);
      const result = await inspectPluginPackage(b64);
      setInspectResult(result);
      const isCompatible = result.compatible !== false;
      const isTrusted =
        result.trusted !== false && result.signature_valid !== false;
      setAutoEnable(isCompatible && isTrusted);
    } catch (err: unknown) {
      setInspectError(errorMessage(err));
      setAutoEnable(false);
    } finally {
      setInspecting(false);
    }
  };

  const previewData = useMemo(() => {
    if (mode === "upload") {
      if (!inspectResult) return null;
      const m = inspectResult.manifest;
      const scopes = m?.scopes ?? [];
      const delegatedScopes = m?.delegated_scopes ?? [];
      const allowedHosts = m?.allowed_hosts ?? [];
      const hostCapabilities = m?.host_capabilities ?? [];
      const highRisk = getHighRiskScopes(
        scopes,
        delegatedScopes,
        inspectResult.high_risk_scopes,
      );
      const compatible = inspectResult.compatible !== false;
      const signatureValid = inspectResult.signature_valid !== false;
      const trusted = inspectResult.trusted !== false;
      const signed = inspectResult.signed !== false;
      return {
        id: m?.id ?? "",
        name: m?.name || m?.id || selectedFile?.name || "",
        version: m?.version ?? "-",
        publisher: inspectResult.publisher ?? m?.publisher ?? "",
        description: m?.description ?? "",
        scopes,
        delegatedScopes,
        allowedHosts,
        hostCapabilities,
        highRisk,
        compatible,
        compatibilityReason: inspectResult.compatibility_reason,
        failedContracts: inspectResult.failed_contracts ?? [],
        signed,
        signatureValid,
        trusted,
        trustReason: inspectResult.trust_reason,
        warningUntested: false,
        alreadyInstalled: Boolean(inspectResult.already_installed),
        installedVersion: inspectResult.installed_version,
      };
    }

    if (!catalogEntry) return null;
    const scopes = catalogEntry.scopes ?? catalogEntry.release?.scopes ?? [];
    const delegatedScopes =
      catalogEntry.delegated_scopes ??
      catalogEntry.release?.delegated_scopes ??
      [];
    const allowedHosts =
      catalogEntry.allowed_hosts ?? catalogEntry.release?.allowed_hosts ?? [];
    const hostCapabilities =
      catalogEntry.host_capabilities ??
      catalogEntry.release?.host_capabilities ??
      [];
    const highRisk = getHighRiskScopes(scopes, delegatedScopes);
    return {
      id: catalogEntry.id,
      name: catalogEntry.name || catalogEntry.id,
      version: getCatalogPluginVersion(catalogEntry),
      publisher: catalogEntry.publisher ?? "",
      description: catalogEntry.description ?? "",
      scopes,
      delegatedScopes,
      allowedHosts,
      hostCapabilities,
      highRisk,
      compatible: catalogEntry.compatible !== false,
      compatibilityReason: catalogEntry.compatibility_reason,
      failedContracts: [] as FailedContract[],
      signed: true,
      signatureValid: true,
      trusted: true,
      trustReason: undefined as string | undefined,
      warningUntested: Boolean(catalogEntry.warning_untested),
      alreadyInstalled: isUpgrade,
      installedVersion,
    };
  }, [
    mode,
    inspectResult,
    selectedFile,
    catalogEntry,
    isUpgrade,
    installedVersion,
  ]);

  const canInstall =
    mode === "upload"
      ? Boolean(
          packageB64 && inspectResult && !inspecting && previewData?.compatible,
        )
      : Boolean(catalogEntry && previewData?.compatible);

  const handleStepUpVerified = async (stepUpToken: string) => {
    setStepUpOpen(false);
    setInstalling(true);
    setIncompatibleError(null);
    try {
      if (mode === "upload") {
        if (!packageB64 || !previewData) return;
        const res = await uploadPluginPackage(packageB64, stepUpToken, {
          auto_enable: autoEnable,
        });
        const pluginId =
          res?.plugin?.plugin_id ??
          res?.plugin?.manifest?.id ??
          res?.package?.plugin_id ??
          previewData.id;
        const enabled = res?.plugin?.enabled ?? autoEnable;
        setCompleted({
          pluginId,
          displayName: previewData.name || pluginId,
          version: res?.package?.version ?? previewData.version,
          enabled,
          isUpgrade: previewData.alreadyInstalled,
        });
        toast.success(
          enabled
            ? t("page.plugins.install_and_enable_succeeded", {
                defaultValue: "Plugin {{name}} installed and enabled",
                name: previewData.name || pluginId,
              })
            : t("page.open_platform.plugins.upload_succeeded"),
        );
        await onSuccess?.({ pluginId, enabled });
      } else if (catalogEntry && previewData) {
        const targetVersion = getCatalogPluginVersion(catalogEntry);
        const res = await installFromCatalog({
          id: catalogEntry.id,
          ...(targetVersion !== "-" ? { version: targetVersion } : {}),
          ...(catalogEntry.source_id !== undefined
            ? { source_id: catalogEntry.source_id }
            : {}),
          auto_enable: autoEnable,
          stepUpToken,
        });
        const pluginId =
          res?.plugin?.plugin_id ??
          res?.plugin?.manifest?.id ??
          catalogEntry.id;
        const enabled = res?.plugin?.enabled ?? autoEnable;
        setCompleted({
          pluginId,
          displayName: previewData.name || pluginId,
          version: targetVersion,
          enabled,
          isUpgrade,
        });
        toast.success(
          isUpgrade
            ? t("page.open_platform.plugins.upgrade_succeeded")
            : enabled
              ? t("page.plugins.install_and_enable_succeeded", {
                  defaultValue: "Plugin {{name}} installed and enabled",
                  name: previewData.name || pluginId,
                })
              : t("page.open_platform.plugins.catalog_install_succeeded", {
                  defaultValue: "Plugin {{name}} installed",
                  name: previewData.name || pluginId,
                }),
        );
        await onSuccess?.({ pluginId, enabled });
      }
    } catch (err: unknown) {
      if (
        err instanceof ApiRequestError &&
        (err.status === 422 || err.code === "PLUGIN_INCOMPATIBLE")
      ) {
        const paramsObj = err.params as
          | {
              failed_contracts?: FailedContract[];
              report?: { failed_contracts?: FailedContract[] };
            }
          | undefined;
        const failedContracts = Array.isArray(paramsObj?.failed_contracts)
          ? paramsObj.failed_contracts
          : Array.isArray(paramsObj?.report?.failed_contracts)
            ? paramsObj.report.failed_contracts
            : [];
        const msg = errorMessage(err);
        setIncompatibleError({ message: msg, failedContracts });
        toast.error(msg);
      } else {
        toast.error(errorMessage(err));
      }
    } finally {
      setInstalling(false);
    }
  };

  const primaryLabel = useMemo(() => {
    if (installing) {
      return t("page.plugins.installing", { defaultValue: "Installing…" });
    }
    if (isUpgrade || previewData?.alreadyInstalled) {
      return autoEnable
        ? t("page.plugins.wizard_upgrade_and_enable", {
            defaultValue: "Upgrade & Enable",
          })
        : t("page.plugins.upgrade", { defaultValue: "Upgrade" });
    }
    return autoEnable
      ? t("page.plugins.wizard_install_and_enable", {
          defaultValue: "Install & Enable",
        })
      : t("page.plugins.wizard_install_only", {
          defaultValue: "Install Only",
        });
  }, [installing, isUpgrade, previewData?.alreadyInstalled, autoEnable, t]);

  return (
    <>
      <Dialog open={open} onOpenChange={onOpenChange}>
        <DialogContent className="max-w-lg">
          {completed ? (
            <>
              <DialogHeader>
                <DialogTitle className="flex items-center gap-2">
                  <CheckCircle2 className="h-5 w-5 text-emerald-600" />
                  {completed.isUpgrade
                    ? t("page.plugins.wizard_upgrade_complete_title", {
                        defaultValue: "Upgrade Complete",
                      })
                    : t("page.plugins.wizard_install_complete_title", {
                        defaultValue: "Installation Complete",
                      })}
                </DialogTitle>
                <DialogDescription>
                  {completed.enabled
                    ? t("page.plugins.wizard_complete_enabled_desc", {
                        defaultValue:
                          "{{name}} (v{{version}}) has been installed and enabled.",
                        name: completed.displayName,
                        version: completed.version.replace(/^v/i, ""),
                      })
                    : t("page.plugins.wizard_complete_disabled_desc", {
                        defaultValue:
                          "{{name}} (v{{version}}) has been installed. You can enable it after configuring.",
                        name: completed.displayName,
                        version: completed.version.replace(/^v/i, ""),
                      })}
                </DialogDescription>
              </DialogHeader>
              <DialogFooter className="pt-2">
                <Button
                  type="button"
                  variant="outline"
                  onClick={() => onOpenChange(false)}
                >
                  {t("action.close", { defaultValue: "Close" })}
                </Button>
                <Button
                  type="button"
                  onClick={() => {
                    const target = `/console/plugins/${encodeURIComponent(completed.pluginId)}?tab=settings`;
                    onOpenChange(false);
                    navigate(target);
                  }}
                >
                  <Settings2 className="h-4 w-4 mr-1.5" />
                  {t("page.plugins.go_to_configure", {
                    defaultValue: "Go to Configure",
                  })}
                </Button>
              </DialogFooter>
            </>
          ) : (
            <>
              <DialogHeader>
                <DialogTitle>
                  {mode === "upload"
                    ? t("page.plugins.upload_dialog_title", {
                        defaultValue: "Upload .urplug Package",
                      })
                    : isUpgrade
                      ? t("page.plugins.wizard_upgrade_title", {
                          defaultValue: "Upgrade Plugin",
                        })
                      : t("page.plugins.wizard_install_title", {
                          defaultValue: "Install Plugin",
                        })}
                </DialogTitle>
                <DialogDescription>
                  {mode === "upload"
                    ? t("page.plugins.wizard_upload_desc", {
                        defaultValue:
                          "Drop or select a signed .urplug package to inspect permissions, verify signature, and install.",
                      })
                    : t("page.plugins.wizard_catalog_desc", {
                        defaultValue:
                          "Review requested permissions and host access before installing.",
                      })}
                </DialogDescription>
              </DialogHeader>

              <div className="space-y-4">
                {mode === "upload" && (
                  <div>
                    <input
                      ref={fileInputRef}
                      type="file"
                      accept=".urplug,application/octet-stream,application/zip"
                      className="sr-only"
                      onChange={(e) => {
                        void handleFileSelected(e.target.files?.[0] ?? null);
                      }}
                    />
                    <div
                      role="button"
                      tabIndex={0}
                      onClick={() => fileInputRef.current?.click()}
                      onKeyDown={(e) => {
                        if (e.key === "Enter" || e.key === " ") {
                          e.preventDefault();
                          fileInputRef.current?.click();
                        }
                      }}
                      onDragOver={(e) => {
                        e.preventDefault();
                        setDragActive(true);
                      }}
                      onDragLeave={() => setDragActive(false)}
                      onDrop={(e) => {
                        e.preventDefault();
                        setDragActive(false);
                        const dropped = e.dataTransfer.files?.[0] ?? null;
                        void handleFileSelected(dropped);
                      }}
                      className={cn(
                        "flex flex-col items-center justify-center gap-2 rounded-lg border-2 border-dashed p-5 text-center transition-colors cursor-pointer",
                        dragActive
                          ? "border-primary bg-primary/5"
                          : "border-border hover:border-primary/50 hover:bg-muted/30",
                      )}
                    >
                      {inspecting ? (
                        <>
                          <Loader2 className="h-6 w-6 animate-spin text-primary" />
                          <span className="text-xs text-muted-foreground">
                            {t("page.plugins.inspecting_package", {
                              defaultValue: "Inspecting package manifest…",
                            })}
                          </span>
                        </>
                      ) : selectedFile ? (
                        <>
                          <FileArchive className="h-6 w-6 text-primary" />
                          <div className="text-xs font-medium text-foreground">
                            {selectedFile.name}
                          </div>
                          <div className="text-[11px] text-muted-foreground">
                            {t("page.plugins.drop_replace_hint", {
                              defaultValue:
                                "Click or drop another .urplug file to replace",
                            })}
                          </div>
                        </>
                      ) : (
                        <>
                          <Upload className="h-6 w-6 text-muted-foreground" />
                          <div className="text-xs font-medium text-foreground">
                            {t("page.plugins.drop_urplug_hint", {
                              defaultValue:
                                "Drag and drop a .urplug file here, or click to browse",
                            })}
                          </div>
                        </>
                      )}
                    </div>
                  </div>
                )}

                {inspectError && (
                  <InlineAlert
                    variant="destructive"
                    title={t("page.plugins.inspect_failed", {
                      defaultValue: "Failed to inspect package",
                    })}
                    message={inspectError}
                  />
                )}

                {previewData && (
                  <div className="space-y-3 rounded-lg border border-border bg-muted/20 p-3.5 text-xs">
                    <div className="flex flex-wrap items-start justify-between gap-2">
                      <div>
                        <div className="font-semibold text-sm text-foreground">
                          {previewData.name}
                        </div>
                        <div className="font-mono text-[11px] text-muted-foreground">
                          {previewData.id} · v
                          {previewData.version.replace(/^v/i, "")}
                          {previewData.publisher
                            ? ` · ${previewData.publisher}`
                            : ""}
                        </div>
                      </div>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {previewData.signed &&
                        previewData.signatureValid &&
                        previewData.trusted ? (
                          <Badge variant="success" className="gap-1">
                            <ShieldCheck className="h-3 w-3" />
                            {t("page.plugins.signature_trusted", {
                              defaultValue: "Signed · Trusted",
                            })}
                          </Badge>
                        ) : previewData.signed && previewData.signatureValid ? (
                          <Badge variant="warning" className="gap-1">
                            <ShieldAlert className="h-3 w-3" />
                            {t("page.plugins.signature_untrusted", {
                              defaultValue: "Signed · Untrusted Publisher",
                            })}
                          </Badge>
                        ) : (
                          <Badge variant="destructive" className="gap-1">
                            <ShieldAlert className="h-3 w-3" />
                            {t("page.plugins.signature_invalid", {
                              defaultValue: "Unsigned / Invalid Signature",
                            })}
                          </Badge>
                        )}

                        {previewData.compatible ? (
                          <Badge variant="success">
                            {t("page.plugins.compatible", {
                              defaultValue: "Compatible",
                            })}
                          </Badge>
                        ) : (
                          <Badge variant="destructive">
                            {t("page.plugins.incompatible", {
                              defaultValue: "Incompatible",
                            })}
                          </Badge>
                        )}
                      </div>
                    </div>

                    {previewData.description && (
                      <p className="text-muted-foreground leading-relaxed">
                        {previewData.description}
                      </p>
                    )}

                    {previewData.alreadyInstalled &&
                      previewData.installedVersion && (
                        <div className="text-primary font-medium">
                          {t("page.plugins.upgrade_from_to", {
                            defaultValue: "Upgrade {{from}} → {{to}}",
                            from: previewData.installedVersion,
                            to: previewData.version,
                          })}
                        </div>
                      )}

                    {previewData.warningUntested && (
                      <InlineAlert
                        variant="warning"
                        title={t("page.plugins.untested", {
                          defaultValue: "Untested",
                        })}
                        message={t("page.plugins.untested_warning_desc", {
                          defaultValue:
                            "This plugin has not been verified against the latest core version.",
                        })}
                      />
                    )}

                    {!previewData.compatible && (
                      <InlineAlert
                        variant="destructive"
                        title={t("page.plugins.incompatible", {
                          defaultValue: "Incompatible",
                        })}
                        message={
                          previewData.compatibilityReason ||
                          (previewData.failedContracts.length > 0
                            ? previewData.failedContracts
                                .map(
                                  (fc) =>
                                    `${fc.kind} ${fc.id}: required ${fc.required}, actual ${fc.actual}`,
                                )
                                .join("; ")
                            : t("page.plugins.incompatible_inline", {
                                defaultValue:
                                  "Incompatible with current core version.",
                              }))
                        }
                      />
                    )}

                    {previewData.highRisk.length > 0 && (
                      <InlineAlert
                        variant="warning"
                        title={t("page.plugins.high_risk_scopes", {
                          defaultValue: "High-risk scopes requested",
                        })}
                        message={previewData.highRisk.join(", ")}
                      />
                    )}

                    {previewData.scopes.length > 0 && (
                      <div>
                        <div className="font-medium text-foreground mb-1">
                          {t("page.plugins.platform_scopes", {
                            defaultValue: "Platform Scopes",
                          })}
                        </div>
                        <div className="flex flex-wrap gap-1">
                          {previewData.scopes.map((s) => (
                            <Badge
                              key={s}
                              variant="secondary"
                              className="font-mono"
                            >
                              {s}
                            </Badge>
                          ))}
                        </div>
                      </div>
                    )}

                    {previewData.delegatedScopes.length > 0 && (
                      <div>
                        <div className="font-medium text-foreground mb-1">
                          {t("page.plugins.delegated_scopes", {
                            defaultValue: "Delegated Scopes",
                          })}
                        </div>
                        <div className="flex flex-wrap gap-1">
                          {previewData.delegatedScopes.map((s) => (
                            <Badge
                              key={s}
                              variant="outline"
                              className="font-mono"
                            >
                              {s}
                            </Badge>
                          ))}
                        </div>
                      </div>
                    )}

                    {previewData.allowedHosts.length > 0 && (
                      <div>
                        <div className="font-medium text-foreground mb-1">
                          {t("page.open_platform.plugins.allowed_hosts")}
                        </div>
                        <div className="flex flex-wrap gap-1">
                          {previewData.allowedHosts.map((h) => (
                            <Badge
                              key={h}
                              variant="outline"
                              className="font-mono"
                            >
                              {h}
                            </Badge>
                          ))}
                        </div>
                      </div>
                    )}
                  </div>
                )}

                {incompatibleError && (
                  <InlineAlert
                    variant="destructive"
                    title={incompatibleError.message}
                    message={
                      incompatibleError.failedContracts.length > 0
                        ? incompatibleError.failedContracts
                            .map(
                              (fc) =>
                                `${fc.kind} ${fc.id}: required ${fc.required}, actual ${fc.actual}`,
                            )
                            .join("; ")
                        : ""
                    }
                  />
                )}

                {previewData && (
                  <label className="flex items-start gap-2.5 rounded-md border border-border bg-card p-3 text-xs cursor-pointer">
                    <Checkbox
                      checked={autoEnable}
                      disabled={!previewData.compatible || installing}
                      onCheckedChange={(checked) =>
                        setAutoEnable(Boolean(checked))
                      }
                    />
                    <div className="space-y-0.5">
                      <div className="font-medium text-foreground">
                        {t("page.plugins.auto_enable_after_install", {
                          defaultValue: "Enable immediately after installation",
                        })}
                      </div>
                      <div className="text-muted-foreground">
                        {t("page.plugins.auto_enable_after_install_desc", {
                          defaultValue:
                            "Approve requested scopes and hosts and start the plugin in one step.",
                        })}
                      </div>
                    </div>
                  </label>
                )}
              </div>

              <DialogFooter>
                <Button
                  type="button"
                  variant="outline"
                  disabled={installing}
                  onClick={() => onOpenChange(false)}
                >
                  {t("action.cancel", { defaultValue: "Cancel" })}
                </Button>
                <Button
                  type="button"
                  disabled={!canInstall || installing}
                  onClick={() => setStepUpOpen(true)}
                >
                  {primaryLabel}
                </Button>
              </DialogFooter>
            </>
          )}
        </DialogContent>
      </Dialog>

      <StepUpDialog
        open={stepUpOpen}
        onOpenChange={setStepUpOpen}
        onVerified={(token) => {
          void handleStepUpVerified(token);
        }}
      />
    </>
  );
}
