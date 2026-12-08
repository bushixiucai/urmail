import { useState, useEffect, useCallback } from "react";
import { useTranslation } from "react-i18next";
import {
  Calendar,
  CheckSquare,
  Globe,
  Loader2,
  X,
  AlertTriangle,
  RotateCcw,
} from "lucide-react";
import type { MailboxAIAssistResponse } from "@/features/webmail/mailbox-api";
import { Button } from "@/components/ui/button";

export interface WebmailStructuredSummaryProps {
  response: MailboxAIAssistResponse | null;
  isLoading?: boolean;
  error?: string | null;
  messageUid: number;
  activeOperation?: "standard" | "shorter" | "todos" | "translate" | string;
  onDismiss: () => void;
  onRetry?: () => void;
  onRefineStandard?: () => void;
  onRefineShorter?: () => void;
  onRefineTodos?: () => void;
  onRefineTranslate?: () => void;
  onCancel?: () => void;
}

export function WebmailStructuredSummary({
  response,
  isLoading,
  error,
  messageUid,
  activeOperation,
  onDismiss,
  onRetry,
  onRefineStandard,
  onRefineShorter,
  onRefineTodos,
  onRefineTranslate,
  onCancel,
}: WebmailStructuredSummaryProps) {
  const { t } = useTranslation();
  const [checkedTodos, setCheckedTodos] = useState<Record<number, boolean>>({});

  // Escape key handler for accessible collapse
  useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        onDismiss();
      }
    };
    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, [onDismiss]);

  const todos = response?.result?.todos ?? response?.result?.items ?? [];
  const todosLength = todos.length;

  // Load persistent checked state from localStorage
  useEffect(() => {
    if (!messageUid || todosLength === 0) {
      setCheckedTodos({});
      return;
    }
    const initial: Record<number, boolean> = {};
    for (let idx = 0; idx < todosLength; idx++) {
      try {
        const stored = localStorage.getItem(
          `urmail_ai_todo_${messageUid}_${idx}`,
        );
        if (stored === "true") {
          initial[idx] = true;
        }
      } catch {
        // Ignore localStorage errors
      }
    }
    setCheckedTodos(initial);
  }, [messageUid, todosLength]);

  const toggleTodo = useCallback(
    (idx: number) => {
      setCheckedTodos((prev) => {
        const nextState = !prev[idx];
        try {
          localStorage.setItem(
            `urmail_ai_todo_${messageUid}_${idx}`,
            String(nextState),
          );
        } catch {
          // Ignore localStorage errors
        }
        return { ...prev, [idx]: nextState };
      });
    },
    [messageUid],
  );

  const result = response?.result;
  const keyDates = result?.key_dates ?? [];
  const bullets = result?.bullets ?? [];
  const language = result?.language || result?.detected_source;
  const isTodosOp = activeOperation === "todos";
  const isShorterOp = activeOperation === "shorter";
  const isCacheHit = Boolean(response?.cache_hit);
  const isDegraded = Boolean(response?.degraded);
  const confidenceScore =
    result?.confidence != null
      ? Math.round(result.confidence * 100)
      : result?.score != null
        ? Math.round(result.score * 100)
        : null;

  return (
    <div
      role="region"
      aria-live="polite"
      data-testid="structured-summary-card"
      className="p-4 sm:p-5 mb-5 rounded-lg border border-[var(--vellum-border)] border-l-4 border-l-[var(--vellum-ai-accent)] bg-[var(--vellum-surface-muted)] transition-all"
    >
      {/* 1. Top Meta Row: Language, Dates, Cache Hit, Dismiss */}
      <div className="flex flex-wrap items-center justify-between gap-2 pb-3 border-b border-[var(--vellum-border)]">
        <div className="flex flex-wrap items-center gap-2">
          {language && (
            <span
              data-testid="ai-summary-language"
              className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-xs font-medium bg-[var(--vellum-ai-accent-soft)] text-[var(--vellum-ai-accent-strong)]"
            >
              <Globe className="w-3 h-3" />
              <span>{language}</span>
            </span>
          )}
          {keyDates.map((kd, idx) => (
            <span
              key={idx}
              data-testid="ai-key-date-badge"
              className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-xs font-medium bg-[var(--vellum-warning-fill)] text-[var(--vellum-warning-text)]"
            >
              <Calendar className="w-3 h-3" />
              <span>
                {kd.label}: {kd.date}
              </span>
            </span>
          ))}
        </div>

        <div className="flex items-center gap-2 ml-auto">
          {isCacheHit && (
            <span
              data-testid="ai-cache-hit"
              className="text-xs text-[var(--vellum-ink-secondary)] flex items-center gap-1 font-medium"
            >
              {t("webmail_next.ai_cache_hit")}
            </span>
          )}
          <Button
            data-testid="btn-dismiss-summary"
            type="button"
            variant="ghost"
            size="icon"
            onClick={onDismiss}
            className="h-6 w-6 p-1 text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] rounded hover:bg-black/5 transition-colors"
            aria-label={t("webmail_next.ai_dismiss")}
            title={t("webmail_next.ai_dismiss")}
          >
            <X className="w-4 h-4" />
          </Button>
        </div>
      </div>

      {/* 2. Degraded Warning Notice */}
      {isDegraded && (
        <div
          data-testid="ai-degraded-notice"
          className="mt-3 p-2.5 bg-[var(--vellum-warning-fill)] border border-[var(--vellum-warning-border)] rounded-md text-xs text-[var(--vellum-warning-text)] flex items-center gap-2"
        >
          <AlertTriangle className="w-4 h-4 shrink-0 text-[var(--vellum-warning-strong)]" />
          <span>{t("webmail_next.ai_degraded_notice")}</span>
        </div>
      )}

      {/* 3. Loading State */}
      {isLoading && (
        <div
          data-testid="ai-summary-loading"
          className="flex items-center justify-between py-6 text-xs text-[var(--vellum-ink-secondary)]"
        >
          <div className="flex items-center gap-2">
            <Loader2 className="w-4 h-4 animate-spin text-[var(--vellum-ai-accent)]" />
            <span>{t("page.webmail.ai_generating")}</span>
          </div>
          {onCancel && (
            <Button
              type="button"
              variant="link"
              size="sm"
              onClick={onCancel}
              className="h-auto p-0 text-xs text-[var(--vellum-danger-strong)] hover:underline font-medium"
            >
              {t("page.webmail.ai_cancel")}
            </Button>
          )}
        </div>
      )}

      {/* 4. Error State */}
      {!isLoading && error && (
        <div
          data-testid="ai-summary-error"
          className="py-4 text-xs text-[var(--vellum-danger-strong)] flex items-center justify-between gap-2"
        >
          <span>{error}</span>
          {onRetry && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={onRetry}
              className="h-auto px-2.5 py-1 bg-[var(--vellum-surface)] border-[var(--vellum-danger-strong)]/30 text-[var(--vellum-danger-strong)] rounded hover:bg-[var(--vellum-danger-fill-soft)] hover:text-[var(--vellum-danger-strong)] text-xs font-medium flex items-center gap-1 transition-colors"
            >
              <RotateCcw className="w-3 h-3" />
              <span>{t("webmail_next.ai_retry")}</span>
            </Button>
          )}
        </div>
      )}

      {/* 5. Summary Content Body */}
      {!isLoading && !error && result && (
        <div className="pt-3 space-y-4">
          {/* Key Points */}
          {!isTodosOp &&
            (bullets.length > 0 || result.summary || result.text) && (
              <div>
                <div className="flex items-center justify-between mb-2">
                  <h4 className="text-xs font-bold text-[var(--vellum-ink)]">
                    {isShorterOp
                      ? t(
                          "webmail_next.ai_shorter_summary_title",
                          "One-line summary",
                        )
                      : t("webmail_next.ai_key_points_title")}
                  </h4>
                  {confidenceScore != null && (
                    <span className="text-xs text-[var(--vellum-ink-secondary)]">
                      {t("webmail_next.ai_confidence", {
                        score: confidenceScore,
                      })}
                    </span>
                  )}
                </div>

                {bullets.length > 0 ? (
                  <ul
                    data-testid="ai-key-points-list"
                    className="list-disc list-inside space-y-1.5 text-xs text-[var(--vellum-ink)] leading-relaxed"
                  >
                    {bullets.map((bullet, idx) => (
                      <li key={idx} className="pl-1">
                        {bullet}
                      </li>
                    ))}
                  </ul>
                ) : result.summary || result.text ? (
                  <p
                    data-testid="ai-fallback-text"
                    className="text-xs text-[var(--vellum-ink)] leading-relaxed"
                  >
                    {result.summary || result.text}
                  </p>
                ) : null}
              </div>
            )}

          {/* Action Items / Todos */}
          {(isTodosOp || todos.length > 0) && (
            <div
              data-testid="ai-todo-list"
              className={`space-y-2 ${
                !isTodosOp &&
                (bullets.length > 0 || result.summary || result.text)
                  ? "pt-3 border-t border-[var(--vellum-border)]"
                  : ""
              }`}
            >
              <div className="flex items-center gap-1.5 text-xs font-bold text-[var(--vellum-ink)] mb-2">
                <CheckSquare className="w-3.5 h-3.5 text-[var(--vellum-ai-accent)]" />
                <span>
                  {t("webmail_next.ai_action_items_title")}
                  {todos.length > 0 ? ` (${todos.length})` : ""}
                </span>
              </div>
              {todos.length > 0 ? (
                <div className="space-y-1.5">
                  {todos.map((todo, idx) => {
                    const isChecked = checkedTodos[idx] || false;
                    return (
                      <label
                        key={idx}
                        className="flex items-start gap-2.5 text-xs text-[var(--vellum-ink)] cursor-pointer hover:bg-black/5 p-1 rounded transition-colors"
                      >
                        <input
                          type="checkbox"
                          checked={isChecked}
                          onChange={() => toggleTodo(idx)}
                          className="mt-0.5 rounded border-[var(--vellum-ink-disabled)] text-[var(--vellum-cta)] focus:ring-[var(--brand-primary)]"
                        />
                        <span
                          className={`flex-1 leading-snug ${
                            isChecked
                              ? "line-through text-[var(--vellum-ink-secondary)]"
                              : ""
                          }`}
                        >
                          {todo.task}
                        </span>
                        {(todo.due_date || todo.assignee) && (
                          <span className="text-[12px] text-[var(--vellum-ink-secondary)] shrink-0">
                            {todo.due_date && todo.assignee
                              ? t("webmail_next.ai_due_date_with_assignee", {
                                  assignee: todo.assignee,
                                  date: todo.due_date,
                                })
                              : todo.due_date
                                ? t("webmail_next.ai_due_date", {
                                    date: todo.due_date,
                                  })
                                : t("webmail_next.ai_assignee", {
                                    assignee: todo.assignee,
                                  })}
                          </span>
                        )}
                      </label>
                    );
                  })}
                </div>
              ) : (
                <p
                  data-testid="ai-todos-empty"
                  className="text-xs text-[var(--vellum-ink-secondary)] py-1"
                >
                  {t(
                    "webmail_next.ai_no_todos",
                    "No action items detected in email",
                  )}
                </p>
              )}
            </div>
          )}

          {/* Full Translation View Companion */}
          {result.translated_text && (
            <div
              data-testid="ai-translation-block"
              className="pt-3 border-t border-[var(--vellum-border)] text-xs space-y-1"
            >
              <div className="font-semibold text-[var(--vellum-ink)] flex items-center gap-1.5">
                <Globe className="w-3.5 h-3.5 text-[var(--vellum-ai-accent)]" />
                <span>{t("webmail_next.ai_refine_translate")}</span>
              </div>
              <p className="text-[var(--vellum-ink)] leading-relaxed whitespace-pre-wrap">
                {result.translated_text}
              </p>
            </div>
          )}

          {/* 6. Refine Chips Row */}
          <div className="pt-3 border-t border-[var(--vellum-border)] flex flex-wrap items-center gap-2">
            {onRefineStandard && (
              <Button
                data-testid="chip-refine-standard"
                type="button"
                variant="outline"
                size="sm"
                onClick={onRefineStandard}
                className="h-6 px-2.5 bg-[var(--vellum-surface)] hover:bg-[var(--vellum-row-hover)] border-[var(--vellum-border)] rounded-full text-xs text-[var(--vellum-ink)] font-medium transition-colors"
              >
                {t("webmail_next.ai_refine_standard")}
              </Button>
            )}
            {onRefineShorter && (
              <Button
                data-testid="chip-refine-shorter"
                type="button"
                variant="outline"
                size="sm"
                onClick={onRefineShorter}
                className="h-6 px-2.5 bg-[var(--vellum-surface)] hover:bg-[var(--vellum-row-hover)] border-[var(--vellum-border)] rounded-full text-xs text-[var(--vellum-ink)] font-medium transition-colors"
              >
                {t("webmail_next.ai_refine_shorter")}
              </Button>
            )}
            {onRefineTodos && (
              <Button
                data-testid="chip-refine-todos"
                type="button"
                variant="outline"
                size="sm"
                onClick={onRefineTodos}
                className="h-6 px-2.5 bg-[var(--vellum-surface)] hover:bg-[var(--vellum-row-hover)] border-[var(--vellum-border)] rounded-full text-xs text-[var(--vellum-ink)] font-medium transition-colors"
              >
                {t("webmail_next.ai_refine_todos")}
              </Button>
            )}
            {onRefineTranslate && (
              <Button
                data-testid="chip-refine-translate"
                type="button"
                variant="outline"
                size="sm"
                onClick={onRefineTranslate}
                className="h-6 px-2.5 bg-[var(--vellum-surface)] hover:bg-[var(--vellum-row-hover)] border-[var(--vellum-border)] rounded-full text-xs text-[var(--vellum-ink)] font-medium transition-colors"
              >
                {t("webmail_next.ai_refine_translate")}
              </Button>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
