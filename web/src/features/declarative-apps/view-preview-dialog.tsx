import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { toast } from "@/components/ui/toast";
import { createStaticHost, DslView } from "@/features/dsl-renderer";
import { buildSampleRows } from "./sample-data";
import type { DeclarativeManifestLite } from "./types";

export interface PreviewTarget {
  appId: string;
  name: string;
  manifest: Pick<DeclarativeManifestLite, "views" | "collections">;
}

/**
 * Renders an app's DSL views against generated sample rows. No request leaves
 * the console: writes, navigation and composer prefill are only announced.
 */
export function ViewPreviewDialog({
  target,
  onClose,
}: {
  target: PreviewTarget | null;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const [chosen, setChosen] = useState<string | null>(null);
  const views = target?.manifest.views ?? [];
  const activeId = views.some((v) => v.id === chosen)
    ? chosen
    : (views[0]?.id ?? null);
  const active = views.find((v) => v.id === activeId);

  const host = useMemo(
    () =>
      createStaticHost({
        appId: target?.appId,
        samples: target ? buildSampleRows(target.manifest) : {},
        onEffect: () =>
          toast.warning(t("declarative_app.preview.effect_skipped")),
        notify: (message) => {
          if (message) toast.warning(message);
        },
      }),
    [target, t],
  );

  return (
    <Dialog
      open={target !== null}
      onOpenChange={(open) => {
        if (!open) {
          setChosen(null);
          onClose();
        }
      }}
    >
      <DialogContent className="max-w-4xl" data-testid="declarative-preview">
        <DialogHeader>
          <DialogTitle>
            {t("declarative_app.preview.title", { name: target?.name ?? "" })}
          </DialogTitle>
          <DialogDescription>
            {t("declarative_app.preview.description")}
          </DialogDescription>
        </DialogHeader>
        {views.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            {t("declarative_app.preview.no_views")}
          </p>
        ) : (
          <div className="space-y-3">
            <div
              role="tablist"
              aria-label={t("declarative_app.preview.views")}
              className="flex flex-wrap gap-1"
            >
              {views.map((v) => (
                <Button
                  key={v.id}
                  type="button"
                  role="tab"
                  size="sm"
                  variant={v.id === activeId ? "secondary" : "ghost"}
                  aria-selected={v.id === activeId}
                  className="max-w-48 truncate"
                  onClick={() => setChosen(v.id)}
                >
                  {v.title || v.id}
                </Button>
              ))}
            </div>
            <div className="max-h-[60vh] overflow-auto rounded-md border p-3">
              {active && (
                <DslView
                  key={`${target?.appId}/${active.id}`}
                  document={active.dsl}
                  host={host}
                  showIssues
                />
              )}
            </div>
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
