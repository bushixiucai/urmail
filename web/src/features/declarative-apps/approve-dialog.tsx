import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { ShieldCheck } from "lucide-react";
import { InlineAlert } from "@/components/console";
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
import { Skeleton } from "@/components/ui/skeleton";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { getDeclarativeApp } from "./api";
import { PermissionSummary, snapshotFromRecord } from "./permission-summary";
import type { DeclarativeAppRecord } from "./types";

/**
 * Approval review: shows exactly what the pending version will be allowed to
 * do (data scope, collections, outbound events, hosts) before the super admin
 * confirms. The confirmation quotes the digest of the reviewed version.
 */
export function ApproveDialog({
  app,
  busy,
  onCancel,
  onConfirm,
}: {
  app: DeclarativeAppRecord | null;
  busy: boolean;
  onCancel: () => void;
  onConfirm: (app: DeclarativeAppRecord, digest: string) => void;
}) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();
  const id = app?.id ?? "";
  const pending = useQuery({
    queryKey: ["console", "declarative-apps", id, "detail"],
    queryFn: () => getDeclarativeApp(id),
    enabled: Boolean(app),
    retry: false,
    gcTime: 0,
  });
  // `plugin.manifest` is still the running version while an upgrade is
  // staged, so what is reviewed comes from the `pending_*` fields.
  const detail = pending.data;
  const digest = detail?.pending_digest;
  const snapshot =
    detail?.pending_permissions ??
    (app ? snapshotFromRecord(detail?.plugin ?? app) : {});
  const version = detail?.pending_version ?? detail?.plugin.version;

  return (
    <Dialog
      open={Boolean(app)}
      onOpenChange={(open) => {
        if (!open && !busy) onCancel();
      }}
    >
      <DialogContent className="max-w-lg" data-testid="declarative-approve">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <ShieldCheck className="h-4 w-4" aria-hidden="true" />
            {t("declarative_app.approve.title", {
              name:
                detail?.plugin.manifest.name ||
                app?.manifest.name ||
                app?.id ||
                "",
            })}
          </DialogTitle>
          <DialogDescription>
            {t("declarative_app.approve.description")}
          </DialogDescription>
        </DialogHeader>
        {pending.isPending && <Skeleton className="h-24 w-full" />}
        {pending.isError && (
          <InlineAlert message={errorMessage(pending.error)} />
        )}
        {detail && (
          <div className="space-y-3">
            <div className="flex flex-wrap items-center gap-2 text-sm">
              <Badge variant="outline">v{version}</Badge>
              <Badge variant="warning">
                {t("declarative_app.unsigned_badge")}
              </Badge>
            </div>
            <p className="break-all font-mono text-[11px] text-muted-foreground">
              {t("declarative_app.digest")}: {digest}
            </p>
            <PermissionSummary
              permissions={snapshot}
              diff={detail.plugin.permission_diff ?? app?.permission_diff}
            />
            <p className="text-xs text-muted-foreground">
              {t("declarative_app.approve.enables")}
            </p>
          </div>
        )}
        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            disabled={busy}
            onClick={onCancel}
          >
            {t("action.cancel")}
          </Button>
          <Button
            type="button"
            disabled={busy || !digest || !app}
            onClick={() => app && digest && onConfirm(app, digest)}
            data-testid="declarative-approve-confirm"
          >
            {busy
              ? t("common.submitting")
              : t("declarative_app.approve.confirm")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
