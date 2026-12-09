import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { AlertTriangle, Loader2, ShieldAlert, Sparkles, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  useAIAssistant,
  type AIPhishingResult,
} from "@/features/workspace/capabilities/ai-assistant-client";
import { cn } from "@/lib/utils";

export function MailAIPhishingBanner({
  folderEnc,
  uid,
  subject,
  fromEmail,
  bannerStyle = "inline",
}: {
  folderEnc?: string;
  uid?: number;
  subject?: string;
  fromEmail?: string;
  bannerStyle?: "inline" | "card" | string;
}) {
  const { t } = useTranslation();
  const ai = useAIAssistant();
  const { available: aiAvailable, checkPhishing } = ai;
  const [result, setResult] = useState<AIPhishingResult | null>(null);

  useEffect(() => {
    if (
      !aiAvailable ||
      !uid ||
      !folderEnc ||
      folderEnc.startsWith("__ext__:")
    ) {
      setResult(null);
      return;
    }
    let cancelled = false;
    void checkPhishing({ folderEnc, uid, subject, from: fromEmail })
      .then((res) => {
        if (!cancelled) setResult(res);
      })
      .catch(() => {
        if (!cancelled) setResult(null);
      });
    return () => {
      cancelled = true;
    };
  }, [aiAvailable, checkPhishing, folderEnc, uid, subject, fromEmail]);

  if (!ai.available || !result) return null;
  const level = (result.risk_level ?? "low").toLowerCase();
  if (level !== "medium" && level !== "high") return null;

  const isHigh = level === "high";
  return (
    <div
      data-testid="ai-phishing-native-banner"
      data-ext-banner-style={bannerStyle}
      className={cn(
        "mb-3 border px-3 py-2.5 text-xs flex items-start gap-2.5",
        bannerStyle === "card" ? "rounded-lg shadow-xs" : "rounded-md",
        isHigh
          ? "border-[var(--vellum-danger-border)] bg-[var(--vellum-danger-fill)] text-[var(--vellum-danger-text)]"
          : "border-[var(--vellum-warning-border)] bg-[var(--vellum-warning-fill)] text-[var(--vellum-warning-text)]",
      )}
    >
      {isHigh ? (
        <ShieldAlert className="h-4 w-4 shrink-0 mt-0.5" />
      ) : (
        <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" />
      )}
      <div className="min-w-0 flex-1 space-y-1">
        <div className="font-semibold">
          {isHigh
            ? t(ai.uiLabels.phishing_high ?? "High Phishing Risk Detected", {
                defaultValue: "High Phishing Risk Detected",
              })
            : t(ai.uiLabels.phishing_medium ?? "Suspicious Email Warning", {
                defaultValue: "Suspicious Email Warning",
              })}
        </div>
        {result.summary && <p className="opacity-90">{result.summary}</p>}
        {Array.isArray(result.reasons) && result.reasons.length > 0 && (
          <ul className="list-disc pl-4 space-y-0.5 opacity-90">
            {result.reasons.slice(0, 3).map((r, i) => (
              <li key={i}>{r}</li>
            ))}
          </ul>
        )}
      </div>
    </div>
  );
}

export function MailAIAssistPanel({
  subject,
  body,
  position = "sidebar",
  onInsertReply,
  onClose,
}: {
  subject: string;
  body: string;
  position?: "sidebar" | "drawer" | string;
  onInsertReply?: (text: string) => void;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const ai = useAIAssistant();
  const [loading, setLoading] = useState(false);
  const [output, setOutput] = useState<string>("");
  const [needsConsent, setNeedsConsent] = useState(false);
  const [error, setError] = useState<string | null>(null);

  if (!ai.available) return null;

  const runAssist = async (
    action: "summarize" | "extract_tasks" | "draft_reply",
  ) => {
    setLoading(true);
    setError(null);
    setNeedsConsent(false);
    try {
      const res =
        action === "summarize"
          ? await ai.summarize({ subject, text: body })
          : await ai.assist({ action, subject, body });
      if (res.consent_required) {
        setNeedsConsent(true);
        return;
      }
      setOutput(res.summary || res.text || "");
    } catch (err) {
      setError(err instanceof Error ? err.message : t("error.INTERNAL_ERROR"));
    } finally {
      setLoading(false);
    }
  };

  const handleConsent = async () => {
    setLoading(true);
    try {
      await ai.grantCloudConsent();
      setNeedsConsent(false);
    } finally {
      setLoading(false);
    }
  };

  return (
    <aside
      data-testid="ai-assist-native-panel"
      data-ext-ai-panel={position}
      className={cn(
        "flex flex-col border-l border-[var(--vellum-border)] bg-[var(--vellum-surface)] p-3 gap-3 overflow-y-auto",
        position === "drawer"
          ? "fixed inset-y-0 right-0 z-40 w-80 shadow-xl"
          : "w-72 shrink-0",
      )}
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 text-xs font-semibold">
          <Sparkles className="h-3.5 w-3.5 text-[var(--brand-primary)]" />
          <span>
            {t(ai.uiLabels.title ?? "AI Assistant", {
              defaultValue: "AI Assistant",
            })}
          </span>
        </div>
        <button
          type="button"
          onClick={onClose}
          className="p-1 rounded hover:bg-[var(--vellum-row-hover)]"
          aria-label={t("action.close", { defaultValue: "Close" })}
        >
          <X className="h-3.5 w-3.5" />
        </button>
      </div>

      <div className="flex flex-wrap gap-1.5">
        <Button
          type="button"
          size="sm"
          variant="outline"
          disabled={loading}
          onClick={() => void runAssist("summarize")}
          className="h-7 text-xs"
        >
          {t(ai.uiLabels.summarize ?? "Summarize", {
            defaultValue: "Summarize",
          })}
        </Button>
        <Button
          type="button"
          size="sm"
          variant="outline"
          disabled={loading}
          onClick={() => void runAssist("draft_reply")}
          className="h-7 text-xs"
        >
          {t(ai.uiLabels.draft_reply ?? "Draft Reply", {
            defaultValue: "Draft Reply",
          })}
        </Button>
      </div>

      {needsConsent && (
        <div className="rounded-md border border-amber-500/40 bg-amber-500/10 p-2.5 text-xs space-y-2">
          <p>
            {t(
              ai.uiLabels.consent_banner ??
                "Cloud AI consent is required to process this message.",
              {
                defaultValue:
                  "Cloud AI consent is required to process this message.",
              },
            )}
          </p>
          <Button
            type="button"
            size="sm"
            onClick={() => void handleConsent()}
            disabled={loading}
            className="h-7 text-xs"
          >
            {t(ai.uiLabels.allow_cloud ?? "Allow Cloud AI", {
              defaultValue: "Allow Cloud AI",
            })}
          </Button>
        </div>
      )}

      {loading && (
        <div className="flex items-center gap-2 text-xs text-muted-foreground">
          <Loader2 className="h-3.5 w-3.5 animate-spin" />
          <span>
            {t(ai.uiLabels.thinking ?? "Thinking...", {
              defaultValue: "Thinking...",
            })}
          </span>
        </div>
      )}

      {error && <p className="text-xs text-destructive">{error}</p>}

      {output && (
        <div className="space-y-2">
          <div className="rounded-md border border-[var(--vellum-border)] bg-[var(--vellum-surface-muted)] p-2.5 text-xs whitespace-pre-wrap leading-relaxed">
            {output}
          </div>
          {onInsertReply && (
            <Button
              type="button"
              size="sm"
              variant="secondary"
              onClick={() => onInsertReply(output)}
              className="h-7 w-full text-xs"
            >
              {t(ai.uiLabels.insert_reply ?? "Insert as Reply", {
                defaultValue: "Insert as Reply",
              })}
            </Button>
          )}
        </div>
      )}
    </aside>
  );
}

export function MailAIComposeAssist({
  subject,
  onInsertText,
}: {
  subject: string;
  onInsertText: (text: string) => void;
}) {
  const { t } = useTranslation();
  const ai = useAIAssistant();
  const [open, setOpen] = useState(false);
  const [prompt, setPrompt] = useState("");
  const [loading, setLoading] = useState(false);

  if (!ai.available) return null;

  const handleGenerate = async (action: string) => {
    setLoading(true);
    try {
      const res = await ai.assist({ action, subject, prompt });
      if (res.text) {
        onInsertText(res.text);
        setOpen(false);
        setPrompt("");
      }
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="relative inline-block">
      <Button
        type="button"
        variant="ghost"
        size="sm"
        data-testid="ai-compose-assist-btn"
        onClick={() => setOpen((v) => !v)}
        className="h-8 gap-1.5 text-xs"
      >
        <Sparkles className="h-3.5 w-3.5 text-[var(--brand-primary)]" />
        <span>
          {t(ai.uiLabels.write ?? "AI Write", { defaultValue: "AI Write" })}
        </span>
      </Button>
      {open && (
        <div className="absolute bottom-full left-0 mb-2 w-72 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface)] p-3 shadow-lg z-50 space-y-2">
          <textarea
            rows={2}
            value={prompt}
            onChange={(e) => setPrompt(e.target.value)}
            placeholder={t(
              ai.uiLabels.prompt_placeholder ??
                "Describe what you want to write...",
              {
                defaultValue: "Describe what you want to write...",
              },
            )}
            className="w-full rounded-md border border-[var(--vellum-border)] bg-background p-2 text-xs"
          />
          <div className="flex items-center justify-end gap-1.5">
            <Button
              type="button"
              size="sm"
              variant="ghost"
              onClick={() => setOpen(false)}
              className="h-7 text-xs"
            >
              {t("action.cancel", { defaultValue: "Cancel" })}
            </Button>
            <Button
              type="button"
              size="sm"
              disabled={loading || !prompt.trim()}
              onClick={() => void handleGenerate("draft")}
              className="h-7 text-xs"
            >
              {loading && <Loader2 className="h-3 w-3 mr-1 animate-spin" />}
              {t(ai.uiLabels.generate ?? "Generate", {
                defaultValue: "Generate",
              })}
            </Button>
          </div>
        </div>
      )}
    </div>
  );
}
