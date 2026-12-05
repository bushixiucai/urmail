import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { AlertTriangle, CheckCircle2, Loader2, RefreshCw } from "lucide-react";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { toast } from "@/components/ui/toast";
import { confirmDNSPlan, previewDNSPlan } from "./api";
import type { DNSConflictAction, DNSPlan, DomainItem } from "./types";

interface QuickDNSSyncDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  domain: DomainItem;
  onSynced?: () => void;
}

function conflictKeyOf(conflict: string): string {
  return conflict.trim().split(/\s+/).slice(0, 2).join(" ");
}

export function QuickDNSSyncDialog({
  open,
  onOpenChange,
  domain,
  onSynced,
}: QuickDNSSyncDialogProps) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();

  const [loading, setLoading] = useState(false);
  const [applying, setApplying] = useState(false);
  const [plan, setPlan] = useState<DNSPlan | null>(null);
  const [error, setError] = useState("");
  const [resolutions, setResolutions] = useState<
    Record<string, DNSConflictAction>
  >({});

  const loadPreview = useCallback(
    async (nextResolutions?: Record<string, DNSConflictAction>) => {
      setLoading(true);
      setError("");
      try {
        const res = await previewDNSPlan(domain.id, {
          kind: "provider",
          options: {
            include_optional: { dmarc: true, autoconfig: true },
            conflict_resolutions:
              nextResolutions && Object.keys(nextResolutions).length > 0
                ? nextResolutions
                : undefined,
          },
        });
        setPlan(res.plan);
      } catch (err: unknown) {
        setError(errorMessage(err));
      } finally {
        setLoading(false);
      }
    },
    [domain.id, errorMessage],
  );

  useEffect(() => {
    if (open) {
      setPlan(null);
      setError("");
      setResolutions({});
      void loadPreview();
    }
  }, [open, loadPreview]);

  const handleConfirm = async () => {
    if (!plan || plan.changes.conflicts.length > 0) return;
    setApplying(true);
    setError("");
    try {
      await confirmDNSPlan(domain.id, plan.id, plan.source_digest);
      const deadline = Date.now() + 30000;
      while (Date.now() < deadline) {
        await new Promise((r) => window.setTimeout(r, 1500));
        const res = await request<{ plans: DNSPlan[] }>(
          `/api/v1/domains/${domain.id}/dns/plans`,
        );
        const current = (res.plans ?? []).find((p) => p.id === plan.id);
        if (!current) break;
        if (current.status === "completed") {
          toast.success(t("page.dns.saved"));
          onSynced?.();
          onOpenChange(false);
          return;
        }
        if (
          current.status === "failed" ||
          current.status === "uncertain" ||
          current.status === "canceled"
        ) {
          setError(
            current.last_error_code ??
              t(`page.dns.state.${current.status}`, {
                defaultValue: current.status,
              }),
          );
          setPlan(current);
          return;
        }
      }
      onSynced?.();
      onOpenChange(false);
    } catch (err: unknown) {
      setError(errorMessage(err));
    } finally {
      setApplying(false);
    }
  };

  const conflicts = plan?.changes.conflicts ?? [];
  const actions = plan?.changes.actions ?? [];
  const allConflictsSelected =
    conflicts.length > 0 &&
    conflicts.every((c) => Boolean(resolutions[conflictKeyOf(c)]));

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-2xl max-h-[85vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{t("dns.sync_modal.title")}</DialogTitle>
          <DialogDescription>{t("dns.sync_modal.desc")}</DialogDescription>
        </DialogHeader>

        {error && (
          <div
            role="alert"
            className="rounded-md border border-destructive/30 bg-destructive/10 p-3 text-xs text-destructive break-words"
          >
            {error}
          </div>
        )}

        {loading && !plan ? (
          <div className="flex items-center justify-center gap-2 py-8 text-sm text-muted-foreground">
            <Loader2 className="h-4 w-4 animate-spin" />
            <span>{t("state.loading")}</span>
          </div>
        ) : plan ? (
          <div className="space-y-4">
            {conflicts.length > 0 && (
              <div
                role="alert"
                className="rounded-md border border-destructive/30 bg-destructive/10 p-3 space-y-2.5"
              >
                <div className="flex items-center gap-2 text-xs font-medium text-destructive">
                  <AlertTriangle className="h-4 w-4 shrink-0" />
                  <span>{t("page.dns.conflict")}</span>
                </div>
                <div className="space-y-2">
                  {conflicts.map((conflict) => {
                    const cKey = conflictKeyOf(conflict);
                    return (
                      <div
                        key={conflict}
                        className="flex flex-wrap items-center justify-between gap-2 rounded bg-background/90 p-2 text-xs"
                      >
                        <code className="break-all text-foreground">
                          {conflict}
                        </code>
                        <div className="flex items-center gap-2">
                          <span className="text-muted-foreground">
                            {t("dns.conflict.action_label")}:
                          </span>
                          <select
                            className="h-8 rounded-md border border-input bg-background px-2 text-xs"
                            value={resolutions[cKey] ?? ""}
                            onChange={(e) => {
                              const val = e.target.value as
                                | DNSConflictAction
                                | "";
                              setResolutions((prev) => {
                                const next = { ...prev };
                                if (val) next[cKey] = val;
                                else delete next[cKey];
                                return next;
                              });
                            }}
                          >
                            <option value="">--</option>
                            <option value="overwrite">
                              {t("dns.conflict.overwrite")}
                            </option>
                            <option value="merge">
                              {t("dns.conflict.merge")}
                            </option>
                            <option value="skip">
                              {t("dns.conflict.skip")}
                            </option>
                          </select>
                        </div>
                      </div>
                    );
                  })}
                </div>
                <Button
                  type="button"
                  size="sm"
                  variant={allConflictsSelected ? "default" : "outline"}
                  disabled={loading || applying}
                  onClick={() => void loadPreview(resolutions)}
                >
                  <RefreshCw className="h-3.5 w-3.5 mr-1.5" />
                  {t("page.dns.preview_only")}
                </Button>
              </div>
            )}

            {actions.length === 0 && conflicts.length === 0 ? (
              <div className="flex items-center gap-2 rounded-md border border-emerald-500/30 bg-emerald-500/10 p-3 text-sm text-emerald-700 dark:text-emerald-300">
                <CheckCircle2 className="h-4 w-4 shrink-0" />
                <span>{t("dns.sync_modal.no_changes")}</span>
              </div>
            ) : (
              <div className="overflow-x-auto rounded border">
                <table className="w-full text-left text-xs">
                  <thead>
                    <tr className="border-b bg-muted/40">
                      <th className="p-2">{t("page.dns.change")}</th>
                      <th className="p-2">{t("page.dns.record")}</th>
                      <th className="p-2">{t("page.dns.before")}</th>
                      <th className="p-2">{t("page.dns.after")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {actions.map((action, index) => {
                      const recType =
                        action.kind === "delete"
                          ? action.before?.type
                          : action.after.type;
                      const recName =
                        action.kind === "delete"
                          ? action.before?.name
                          : action.after.name;
                      return (
                        <tr
                          key={`${recType}:${recName}:${index}`}
                          className="border-b last:border-b-0"
                        >
                          <td className="p-2">
                            <Badge
                              variant={
                                action.kind === "delete"
                                  ? "destructive"
                                  : "outline"
                              }
                              className="text-[10px]"
                            >
                              {t(`page.dns.change.${action.kind}`, {
                                defaultValue: action.kind,
                              })}
                            </Badge>
                          </td>
                          <td className="p-2 font-mono break-all">
                            {recType} {recName}
                          </td>
                          <td className="p-2 font-mono max-w-48 break-all text-muted-foreground">
                            {action.before?.value ?? t("page.dns.absent")}
                          </td>
                          <td className="p-2 font-mono max-w-48 break-all">
                            {action.kind === "delete"
                              ? t("page.dns.change.delete")
                              : action.after.value}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        ) : null}

        <DialogFooter className="gap-2">
          <Button
            type="button"
            variant="outline"
            disabled={applying}
            onClick={() => onOpenChange(false)}
          >
            {t("action.cancel")}
          </Button>
          {plan && actions.length > 0 && (
            <Button
              type="button"
              disabled={loading || applying || conflicts.length > 0}
              onClick={() => void handleConfirm()}
            >
              {applying ? (
                <>
                  <Loader2 className="h-3.5 w-3.5 mr-1.5 animate-spin" />
                  {t("dns.sync_modal.syncing")}
                </>
              ) : (
                t("dns.sync_modal.apply_now")
              )}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
