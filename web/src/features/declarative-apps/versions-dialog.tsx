import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { InlineAlert } from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Skeleton } from "@/components/ui/skeleton";
import { formatH23DateTime } from "@/lib/format-h23";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { SuperAdminHint } from "@/features/plugins/plugin-lifecycle";
import { listDeclarativeVersions } from "./api";
import type { DeclarativeAppRecord } from "./types";

export function declarativeVersionsKey(id: string) {
  return ["console", "declarative-apps", id, "versions"] as const;
}

/** Version history with rollback (super admin + Step-Up, handled by the caller). */
export function VersionsDialog({
  app,
  canWrite,
  busy,
  onClose,
  onRollback,
}: {
  app: DeclarativeAppRecord | null;
  canWrite: boolean;
  busy: boolean;
  onClose: () => void;
  onRollback: (app: DeclarativeAppRecord, version: string) => void;
}) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();
  const id = app?.id ?? "";
  const versions = useQuery({
    queryKey: declarativeVersionsKey(id),
    queryFn: () => listDeclarativeVersions(id),
    enabled: Boolean(app),
    retry: false,
  });
  return (
    <Dialog
      open={Boolean(app)}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent className="max-w-xl" data-testid="declarative-versions">
        <DialogHeader>
          <DialogTitle>
            {t("declarative_app.versions.title", {
              name: app?.manifest.name || app?.id || "",
            })}
          </DialogTitle>
          <DialogDescription>
            {t("declarative_app.versions.description")}
          </DialogDescription>
        </DialogHeader>
        {versions.isPending && <Skeleton className="h-20 w-full" />}
        {versions.isError && (
          <InlineAlert message={errorMessage(versions.error)} />
        )}
        {versions.data && versions.data.length === 0 && (
          <p className="text-sm text-muted-foreground">
            {t("declarative_app.versions.empty")}
          </p>
        )}
        {versions.data && versions.data.length > 0 && (
          <ul className="divide-y text-sm">
            {versions.data.map((v) => (
              <li
                key={`${v.version}:${v.digest}`}
                className="flex flex-wrap items-center gap-2 py-2"
              >
                <span className="font-mono">v{v.version}</span>
                {v.active && (
                  <Badge variant="success">
                    {t("declarative_app.versions.active")}
                  </Badge>
                )}
                {v.staged && (
                  <Badge variant="warning">
                    {t("declarative_app.versions.staged")}
                  </Badge>
                )}
                <span className="min-w-0 flex-1 truncate font-mono text-[11px] text-muted-foreground">
                  {v.digest.slice(0, 19)}
                </span>
                <span className="text-xs text-muted-foreground">
                  {formatH23DateTime(v.installed_at)}
                </span>
                {!v.active && !v.staged && (
                  <SuperAdminHint allowed={canWrite}>
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={!canWrite || busy}
                      onClick={() => app && onRollback(app, v.version)}
                      data-testid={`declarative-rollback-${v.version}`}
                    >
                      {t("declarative_app.versions.rollback")}
                    </Button>
                  </SuperAdminHint>
                )}
              </li>
            ))}
          </ul>
        )}
      </DialogContent>
    </Dialog>
  );
}
