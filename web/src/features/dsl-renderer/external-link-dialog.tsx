import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";

/**
 * "Leave the site" confirmation for external DSL links. The host name is shown
 * character by character so a look-alike domain cannot hide inside a familiar
 * word (same idea as the server-side mail link confirmation page, which is
 * signed per message and therefore not usable for app content).
 */
export function ExternalLinkDialog({
  url,
  onClose,
}: {
  url: URL | null;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const isMail = url?.protocol === "mailto:";
  const destination = url ? (isMail ? url.pathname : url.hostname) : "";
  return (
    <Dialog
      open={url !== null}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent className="max-w-md" data-testid="dsl-external-dialog">
        <DialogHeader>
          <DialogTitle>{t("dsl.external.title")}</DialogTitle>
          <DialogDescription>{t("dsl.external.description")}</DialogDescription>
        </DialogHeader>
        {url && (
          <div className="space-y-2 text-sm">
            <p className="text-xs text-muted-foreground">
              {t("dsl.external.destination")}
            </p>
            <p
              className="flex flex-wrap gap-x-0.5 font-mono text-base font-semibold"
              aria-label={destination}
              data-testid="dsl-external-host"
            >
              {Array.from(destination).map((ch, i) => (
                <span
                  key={i}
                  aria-hidden="true"
                  className="rounded bg-muted px-1 py-0.5"
                >
                  {ch}
                </span>
              ))}
            </p>
            <p
              className="break-all rounded-md border border-border bg-muted/40 p-2 font-mono text-xs"
              data-testid="dsl-external-url"
            >
              {url.toString()}
            </p>
          </div>
        )}
        <DialogFooter>
          <Button type="button" variant="outline" onClick={onClose}>
            {t("dsl.external.cancel")}
          </Button>
          <Button
            type="button"
            data-testid="dsl-external-continue"
            onClick={() => {
              if (url) {
                if (url.protocol === "mailto:") {
                  window.location.href = url.toString();
                } else {
                  window.open(url.toString(), "_blank", "noopener,noreferrer");
                }
              }
              onClose();
            }}
          >
            {t("dsl.external.continue")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
