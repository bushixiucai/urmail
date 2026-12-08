import { useState, useEffect } from "react";
import { useTranslation } from "react-i18next";
import {
  Sparkles,
  Check,
  Loader2,
  X,
  AlertTriangle,
  RotateCcw,
} from "lucide-react";
import {
  fetchMailboxAITarget,
  grantMailboxAIConsent,
  runMailboxAI,
  type MailboxAIChange,
  type MailboxAIAssistResponse,
} from "@/features/webmail/mailbox-api";
import { Button } from "@/components/ui/button";

export interface WebmailSelectionPolishProps {
  selectedText: string;
  /**
   * Plain text of the draft the selection belongs to. The assist endpoint
   * rejects polish requests whose body is empty, so the surrounding draft
   * travels as `body` while the selection travels as `draft`.
   */
  draftBody?: string;
  position: { top: number; left: number };
  onReplace: (revisedText: string) => void;
  onClose: () => void;
  onOpenAISettings?: () => void;
}

export function WebmailSelectionPolish({
  selectedText,
  draftBody,
  position,
  onReplace,
  onClose,
  onOpenAISettings,
}: WebmailSelectionPolishProps) {
  const { t } = useTranslation();
  const [isLoading, setIsLoading] = useState(false);
  const [revisedText, setRevisedText] = useState<string | null>(null);
  const [changes, setChanges] = useState<MailboxAIChange[]>([]);
  const [errorNotice, setErrorNotice] = useState<string | null>(null);
  const [isConsentStale, setIsConsentStale] = useState(false);
  const [isPopoverOpen, setIsPopoverOpen] = useState(false);
  const [showUnconfigured, setShowUnconfigured] = useState(false);

  useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        onClose();
      }
    };
    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, [onClose]);

  const handlePolish = async () => {
    if (!selectedText.trim()) return;
    setIsLoading(true);
    setErrorNotice(null);
    setIsConsentStale(false);
    setShowUnconfigured(false);
    setRevisedText(null);
    setChanges([]);

    try {
      const target = await fetchMailboxAITarget();
      if (
        !target.enabled ||
        !target.allowed ||
        target.plugin_enabled === false
      ) {
        setShowUnconfigured(true);
        setIsPopoverOpen(true);
        setIsLoading(false);
        return;
      }
      if (target.consent_required) {
        await grantMailboxAIConsent(true);
      }

      // The server validates that body is non-empty and refines `draft`; the
      // whole draft gives the model the surrounding context.
      const requestBody = draftBody?.trim() ? draftBody : selectedText;
      const response: MailboxAIAssistResponse = await runMailboxAI({
        operation: "polish",
        selection: selectedText,
        draft: selectedText,
        body: requestBody,
      });

      const revised =
        response.result.revised_text || response.result.text || selectedText;
      setRevisedText(revised);
      setChanges(response.result.changes || []);
      setIsPopoverOpen(true);
    } catch (err: unknown) {
      const apiErr = err as {
        status?: number;
        code?: string;
        error?: { code?: string };
      };
      const code = apiErr?.code || apiErr?.error?.code || "";
      const isStale =
        apiErr?.status === 409 ||
        code === "AI_CONTENT_CONSENT_STALE" ||
        code === "AI_CLOUD_CONSENT_STALE";

      if (isStale) {
        setIsConsentStale(true);
      } else if (code === "AI_UNCONFIGURED" || code === "AI_DISABLED") {
        setShowUnconfigured(true);
      } else if (code) {
        // Surface the concrete server reason (e.g. INVALID_PARAMS,
        // AI_SOURCE_CHANGED, AI_PROVIDER_UNAVAILABLE) instead of swallowing it
        // into a generic failure, so the user knows what to act on.
        setErrorNotice(
          t(`error.${code}`, {
            defaultValue: t("page.webmail.ai_generation_failed"),
          }),
        );
      } else {
        setErrorNotice(t("page.webmail.ai_generation_failed"));
      }
      setIsPopoverOpen(true);
    } finally {
      setIsLoading(false);
    }
  };

  const getChangeTypeLabel = (type: string) => {
    switch (type) {
      case "clarity":
        return t("webmail_next.ai_change_clarity");
      case "grammar":
        return t("webmail_next.ai_change_grammar");
      case "tone":
        return t("webmail_next.ai_change_tone");
      case "structure":
        return t("webmail_next.ai_change_structure");
      default:
        return type;
    }
  };

  const handleApply = () => {
    if (revisedText !== null) {
      onReplace(revisedText);
      onClose();
    }
  };

  return (
    <div
      data-testid="selection-polish-container"
      style={{
        top: `${position.top}px`,
        left: `${position.left}px`,
      }}
      className="fixed z-50 -translate-x-1/2 flex flex-col items-center pointer-events-auto"
    >
      {/* 28px Floating Micro-Capsule */}
      {!isPopoverOpen && (
        <div
          data-testid="selection-polish-capsule"
          className="h-7 px-3 bg-[var(--vellum-ink)] text-[var(--vellum-cta-foreground)] rounded-[14px] shadow-[0_4px_14px_rgba(0,0,0,0.22)] flex items-center gap-2 text-xs select-none animate-in fade-in zoom-in-95 duration-150"
        >
          <Button
            type="button"
            variant="ghost"
            size="sm"
            data-testid="btn-selection-polish"
            disabled={isLoading}
            onClick={handlePolish}
            className="h-auto px-0 py-0 bg-transparent hover:bg-transparent text-[var(--vellum-cta-foreground)] flex items-center gap-1.5 text-xs font-medium hover:text-[var(--vellum-ai-accent-strong)] transition-colors disabled:opacity-50"
          >
            {isLoading ? (
              <Loader2 className="w-3.5 h-3.5 animate-spin" />
            ) : (
              <Sparkles className="w-3.5 h-3.5 text-[var(--vellum-ai-accent)]" />
            )}
            <span>{t("webmail_next.ai_selection_polish_btn")}</span>
          </Button>
          <span className="text-[var(--vellum-cta-foreground)]/40">|</span>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            data-testid="btn-selection-diff-preview"
            disabled={isLoading}
            onClick={handlePolish}
            className="h-auto px-0 py-0 bg-transparent hover:bg-transparent font-normal text-[12px] text-[var(--vellum-cta-foreground)]/80 hover:text-[var(--vellum-cta-foreground)] transition-colors"
          >
            {t("webmail_next.ai_selection_polish_diff")}
          </Button>
        </div>
      )}

      {/* Expanded Diff & Rationale Popover Card */}
      {isPopoverOpen && (
        <div
          data-testid="selection-diff-popover"
          className="w-[360px] p-3 bg-[var(--vellum-surface)] border border-[var(--vellum-border)] rounded-lg shadow-xl text-xs space-y-3 animate-in fade-in slide-in-from-top-1"
        >
          {/* Header */}
          <div className="flex items-center justify-between gap-2 border-b border-[var(--vellum-border)] pb-2">
            <span className="font-semibold text-xs text-[var(--vellum-ink)]">
              {t("webmail_next.ai_diff_view_title")}
            </span>
            <div className="flex items-center gap-1.5">
              {revisedText !== null && (
                <Button
                  type="button"
                  size="sm"
                  data-testid="btn-apply-polish"
                  onClick={handleApply}
                  className="h-auto px-2 py-0.5 bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] rounded text-[12px] font-semibold hover:bg-[var(--vellum-cta-hover)] flex items-center gap-1 transition-colors"
                >
                  <Check className="w-3 h-3" />
                  <span>{t("webmail_next.ai_apply_replace_btn")}</span>
                </Button>
              )}
              <Button
                type="button"
                variant="ghost"
                size="icon"
                onClick={onClose}
                aria-label={t("webmail_next.close")}
                className="h-6 w-6 p-1 hover:bg-[var(--vellum-border)] rounded text-[var(--vellum-ink-secondary)]"
              >
                <X className="w-3.5 h-3.5" />
              </Button>
            </div>
          </div>

          {/* Unconfigured Alert */}
          {showUnconfigured && (
            <div className="space-y-2">
              <p className="text-[var(--vellum-ink)]">
                {t("webmail_next.ai_unconfigured_prompt")}
              </p>
              {onOpenAISettings && (
                <Button
                  type="button"
                  size="sm"
                  data-testid="btn-go-to-settings"
                  onClick={() => {
                    onClose();
                    onOpenAISettings();
                  }}
                  className="h-auto px-3 py-1 bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] rounded text-xs font-medium hover:bg-[var(--vellum-cta-hover)] transition-colors"
                >
                  {t("webmail_next.ai_go_to_settings")}
                </Button>
              )}
            </div>
          )}

          {/* Consent stale: silent retry already failed, offer an explicit one */}
          {isConsentStale && (
            <div
              role="alert"
              data-testid="selection-polish-consent-stale-card"
              className="p-2.5 rounded-lg border border-[var(--vellum-warning-border)] bg-[var(--vellum-warning-fill)] text-[var(--vellum-warning-text)] space-y-2"
            >
              <div className="flex items-start gap-2">
                <AlertTriangle className="w-3.5 h-3.5 shrink-0 mt-0.5 text-[var(--vellum-warning-strong)]" />
                <div className="flex-1 space-y-1">
                  <p className="font-semibold text-[var(--vellum-warning-text-strong)]">
                    {t("webmail_next.ai_consent_stale_title")}
                  </p>
                  <p className="leading-relaxed">
                    {t("error.AI_CONTENT_CONSENT_STALE")}
                  </p>
                </div>
              </div>
              <div className="flex items-center gap-2">
                <Button
                  type="button"
                  size="sm"
                  data-testid="btn-polish-consent-retry"
                  onClick={() => void handlePolish()}
                  disabled={isLoading}
                  className="h-auto px-2.5 py-1 bg-[var(--vellum-ai-accent)] hover:bg-[var(--vellum-ai-accent-strong)] text-white rounded text-xs font-medium flex items-center gap-1 transition-colors disabled:opacity-50"
                >
                  <RotateCcw className="w-3 h-3" />
                  <span>{t("webmail_next.ai_consent_reauthorize_btn")}</span>
                </Button>
              </div>
            </div>
          )}

          {/* Concrete failure reason with a retry action */}
          {errorNotice && !isConsentStale && (
            <div
              role="alert"
              data-testid="selection-polish-error"
              className="p-2 rounded bg-[var(--vellum-danger-fill)] text-[var(--vellum-danger-text)] text-xs space-y-2"
            >
              <div className="flex items-start gap-2">
                <AlertTriangle className="w-3.5 h-3.5 shrink-0 mt-0.5" />
                <span className="flex-1">{errorNotice}</span>
              </div>
              <Button
                type="button"
                variant="destructive"
                size="sm"
                data-testid="btn-polish-retry"
                onClick={() => void handlePolish()}
                disabled={isLoading}
                className="h-auto px-2.5 py-1 bg-[var(--vellum-danger-strong)] hover:bg-[var(--vellum-danger-strong-hover)] text-white rounded text-xs font-medium flex items-center gap-1 transition-colors disabled:opacity-50"
              >
                <RotateCcw className="w-3 h-3" />
                <span>{t("webmail_next.ai_retry")}</span>
              </Button>
            </div>
          )}

          {/* Diff View */}
          {revisedText !== null && (
            <div className="p-2 bg-[var(--vellum-ground)] border border-[var(--vellum-border)] rounded leading-relaxed select-text space-y-1">
              <div>
                <span className="diff-del bg-[var(--vellum-danger-fill)] text-[var(--vellum-danger-text)] line-through px-0.5 rounded mr-1">
                  {selectedText}
                </span>
              </div>
              <div>
                <span className="diff-add bg-[var(--vellum-success-fill)] text-[var(--vellum-success-text)] font-medium px-0.5 rounded">
                  {revisedText}
                </span>
              </div>
            </div>
          )}

          {/* Changes Rationale Block */}
          {changes.length > 0 && (
            <div className="space-y-1">
              <span className="font-semibold text-[12px] text-[var(--vellum-ink-secondary)]">
                {t("webmail_next.ai_changes_rationale")}
              </span>
              <ul className="list-disc list-inside space-y-0.5 text-[12px] text-[var(--vellum-ink)]">
                {changes.map((ch, idx) => (
                  <li key={idx}>
                    <span className="font-medium text-[var(--vellum-ink-secondary)]">
                      [{getChangeTypeLabel(ch.type)}]{" "}
                    </span>
                    <span>{ch.note}</span>
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
