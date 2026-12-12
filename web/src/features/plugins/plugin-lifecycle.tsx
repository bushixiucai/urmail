import { useCallback, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ShieldAlert } from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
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
import type { ExtendedPluginRecord } from "./types";
import { getPluginId, getPluginName } from "./types";

/** Code the Open API answers with when a non-super admin hits a lifecycle route. */
export const FORBIDDEN_CODE = "FORBIDDEN";

/** 400 code: restoring a pending_reapproval plugin without `approve_expanded`. */
export const REAPPROVAL_REQUIRED_CODE = "REAPPROVAL_REQUIRED";

/**
 * True for the 403 `FORBIDDEN` the plugin lifecycle routes (enable / approve /
 * rollback / uninstall / catalog sources / auto-update / domain-scope /
 * restore) return to an admin who is not a super admin. Step-Up must never be
 * offered for it: a fresh token would not change the answer.
 */
export function isForbiddenError(err: unknown): boolean {
  return (
    err instanceof Error &&
    (err as { code?: unknown }).code === FORBIDDEN_CODE &&
    (err as { status?: unknown }).status === 403
  );
}

export function isReapprovalRequiredError(err: unknown): boolean {
  return (
    err instanceof Error &&
    (err as { code?: unknown }).code === REAPPROVAL_REQUIRED_CODE
  );
}

/**
 * Error-to-message resolver for lifecycle operations: a 403 FORBIDDEN is
 * reported as "super admin permission is required" instead of the generic
 * "no permission" text.
 */
export function usePluginLifecycleErrorMessage(): (err: unknown) => string {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();
  return useCallback(
    (err: unknown) =>
      isForbiddenError(err)
        ? t("error.SUPER_ADMIN_REQUIRED")
        : errorMessage(err),
    [t, errorMessage],
  );
}

/**
 * Whether the current admin may run the super-admin-only plugin lifecycle
 * operations. Without an auth context (isolated renders) nothing is gated and
 * the backend remains the authority.
 */
export function usePluginSuperAdmin(): boolean {
  const auth = useOptionalAuth();
  return auth ? Boolean(auth.isSuperAdmin) : true;
}

/**
 * Whether the current admin may list, start and download archive exports.
 * The console permission is `archive:content` on purpose: exports hand member
 * mail bodies to the application, so `system:manage` alone is not enough and
 * the backend rejects it.
 */
export function useArchiveContentAccess(): boolean {
  const auth = useOptionalAuth();
  return auth ? auth.hasPermission("archive:content") : true;
}

/**
 * Wraps a (disabled) control with the "super admin required" hint. Disabled
 * buttons swallow pointer events, so the tooltip lives on the wrapper.
 */
export function SuperAdminHint({
  allowed,
  children,
}: {
  allowed: boolean;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  if (allowed) return <>{children}</>;
  return (
    <span className="inline-flex" title={t("error.SUPER_ADMIN_REQUIRED")}>
      {children}
    </span>
  );
}

const DIFF_SECTIONS = [
  ["diff_added_scopes", "added_scopes"],
  ["diff_added_delegated_scopes", "added_delegated_scopes"],
  ["diff_added_host_capabilities", "added_host_capabilities"],
  ["diff_added_allowed_hosts", "added_allowed_hosts"],
  ["diff_added_routes", "added_routes"],
  ["diff_added_provider_access", "added_provider_access"],
  ["diff_elevated_hooks", "elevated_hooks"],
] as const;

/**
 * Explicit confirmation of expanded permissions before a pending re-approval
 * restore (`approve_expanded: true`). The caller runs the restore (with
 * Step-Up) from `onConfirm`; this dialog never sends anything itself.
 */
export function ReapprovalDialog({
  plugin,
  busy,
  onCancel,
  onConfirm,
}: {
  plugin: ExtendedPluginRecord | null;
  busy?: boolean;
  onCancel: () => void;
  onConfirm: (plugin: ExtendedPluginRecord) => void;
}) {
  const { t } = useTranslation();
  const [confirmedFor, setConfirmedFor] = useState<string | null>(null);
  const pid = plugin ? getPluginId(plugin) : null;
  const confirmed = pid !== null && confirmedFor === pid;

  return (
    <Dialog
      open={Boolean(plugin)}
      onOpenChange={(open) => {
        if (!open) {
          setConfirmedFor(null);
          onCancel();
        }
      }}
    >
      <DialogContent className="max-w-lg">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <ShieldAlert className="h-4 w-4 text-amber-600" />
            {t("page.open_platform.plugins.reapproval_title", {
              name: plugin ? getPluginName(plugin) : "",
            })}
          </DialogTitle>
          <DialogDescription>
            {t("page.open_platform.plugins.reapproval_desc")}
          </DialogDescription>
        </DialogHeader>
        {plugin && (
          <div className="space-y-3 text-xs">
            {DIFF_SECTIONS.map(([labelKey, field]) => {
              const list = plugin.permission_diff?.[field];
              if (!Array.isArray(list) || list.length === 0) return null;
              return (
                <div key={labelKey} className="space-y-1">
                  <div className="font-medium">
                    {t(`page.open_platform.plugins.${labelKey}`)}
                  </div>
                  <div className="flex flex-wrap gap-1">
                    {list.map((item) => (
                      <Badge
                        key={item}
                        variant="secondary"
                        className="font-mono text-[10px]"
                      >
                        {item}
                      </Badge>
                    ))}
                  </div>
                </div>
              );
            })}
            <label className="flex items-start gap-2 pt-2 border-t cursor-pointer">
              <Checkbox
                checked={confirmed}
                onCheckedChange={(c) => setConfirmedFor(c ? pid : null)}
              />
              <span>{t("page.open_platform.plugins.reapproval_confirm")}</span>
            </label>
          </div>
        )}
        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            onClick={() => {
              setConfirmedFor(null);
              onCancel();
            }}
          >
            {t("action.cancel", { defaultValue: "Cancel" })}
          </Button>
          <Button
            type="button"
            disabled={!confirmed || busy}
            onClick={() => {
              if (!plugin || !confirmed) return;
              setConfirmedFor(null);
              onConfirm(plugin);
            }}
          >
            {t("page.open_platform.plugins.reapproval_proceed")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
