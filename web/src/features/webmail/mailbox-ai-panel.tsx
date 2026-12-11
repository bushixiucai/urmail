import { useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ApiRequestError } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { PluginConsentDialog } from "@/features/workspace/apps/plugin-consent-dialog";
import { useWorkspaceTheme } from "@/features/workspace/workspace-theme-context";
import { mailboxRequest } from "./mailbox-api";

export function plainToHTML(value: string) {
  return value
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/\n/g, "<br>");
}

type Task = "summary" | "classify" | "translate" | "risk" | "improve" | "draft";
type Message = { folder: string; uid: number; uid_validity: number };
type Grant = {
  task: string;
  app: string;
  delegated: boolean;
  cloud_consent: boolean;
};
type Result = {
  bullets?: string[];
  category?: string;
  confidence?: number;
  translated_text?: string;
  revised_text?: string;
  body?: string;
  subject?: string;
  score?: number;
  risk_level?: string;
  reasons?: string[];
};
type Saved = { operation_id: string; result: Result; is_default: boolean };
const root = "/api/v1/mailbox/workspace/ai";

type Props = {
  message?: Message;
  draft?: string;
  locked?: boolean;
  onAdopt?: (value: string, subject?: string) => void;
};

export function MailboxAIPanel({ message, draft, locked, onAdopt }: Props) {
  const { t, i18n } = useTranslation();
  const explain = useApiErrorMessage();
  const explainRef = useRef(explain);
  explainRef.current = explain;
  const [open, setOpen] = useState(false);
  const [tasks, setTasks] = useState<Grant[]>([]);
  const [saved, setSaved] = useState<Saved[]>([]);
  const [tasksLoading, setTasksLoading] = useState(true);
  const [summariesLoading, setSummariesLoading] = useState(
    Boolean(
      !onAdopt && message?.folder && message?.uid && message?.uid_validity,
    ),
  );
  const [task, setTask] = useState<Task>(onAdopt ? "improve" : "summary");
  const [instruction, setInstruction] = useState("");
  const [language, setLanguage] = useState(i18n?.resolvedLanguage || "en");
  const [result, setResult] = useState<Result | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);
  const [consentApp, setConsentApp] = useState("");
  const [grantApp, setGrantApp] = useState("");
  const [refresh, setRefresh] = useState(0);
  const [inputAtRun, setInputAtRun] = useState<string | undefined>();
  const attempt = useRef<{ args: string; id: string } | null>(null);
  const safeMode = Boolean(useWorkspaceTheme()?.safeMode?.active);
  const choices = useMemo(() => {
    if (safeMode) return [];
    const visible = onAdopt
      ? ["improve", "draft"]
      : ["summary", "translate", "classify", "risk"];
    return tasks.filter((x) => visible.includes(x.task.split("@")[0]));
  }, [safeMode, onAdopt, tasks]);
  const selected = choices.find((x) => x.task === task + "@1");
  const folder = message?.folder,
    uid = message?.uid,
    validity = message?.uid_validity;
  useEffect(() => {
    if (safeMode) {
      setTasks([]);
      setTasksLoading(false);
      return;
    }
    setTasksLoading(true);
    const ac = new AbortController();
    mailboxRequest<{ tasks: Grant[] }>(root + "/tasks", { signal: ac.signal })
      .then((v) => {
        if (!ac.signal.aborted) setTasks(v?.tasks || []);
      })
      .catch(() => {})
      .finally(() => {
        if (!ac.signal.aborted) setTasksLoading(false);
      });
    return () => ac.abort();
  }, [refresh, safeMode]);
  useEffect(() => {
    if (onAdopt || !folder || !uid || !validity) {
      setSaved([]);
      setSummariesLoading(false);
      return;
    }
    setSummariesLoading(true);
    const ac = new AbortController();
    mailboxRequest<{ summaries: Saved[] }>(root + "/summaries", {
      method: "POST",
      body: { folder, uid, uid_validity: validity },
      signal: ac.signal,
    })
      .then((v) => {
        if (!ac.signal.aborted) setSaved(v?.summaries || []);
      })
      .catch((e) => {
        if (!ac.signal.aborted) setError(explainRef.current(e));
      })
      .finally(() => {
        if (!ac.signal.aborted) setSummariesLoading(false);
      });
    return () => ac.abort();
  }, [onAdopt, folder, uid, validity, refresh]);
  useEffect(() => {
    if (choices.length && !selected)
      setTask(choices[0].task.split("@")[0] as Task);
  }, [choices, selected]);
  async function run(regenerate = false) {
    if (safeMode || !selected || busy) return;
    if (!selected.delegated) {
      setGrantApp(selected.app);
      return;
    }
    const body = {
      message,
      draft,
      instruction: task === "summary" && !regenerate ? "" : instruction,
      target_language: task === "translate" ? language : "",
      regenerate,
    };
    const args = JSON.stringify([task, body]);
    if (attempt.current?.args !== args)
      attempt.current = { args, id: crypto.randomUUID() };
    setBusy(true);
    setError("");
    setConsentApp("");
    setResult(null);
    try {
      const out = await mailboxRequest<{ status: string; result?: Result }>(
        root + "/tasks/" + task + "@1",
        {
          method: "POST",
          body: { ...body, request_id: attempt.current.id },
          timeoutMs: 75000,
        },
      );
      setPending(out.status === "reserved" || out.status === "uncertain");
      if (out.status === "completed") {
        setResult(out.result || null);
        setInputAtRun(draft);
        attempt.current = null;
        if (task === "summary") setRefresh((x) => x + 1);
      } else if (out.status === "released") {
        attempt.current = null;
        setError(t("workspace.ai.released"));
      }
    } catch (e) {
      if (
        e instanceof ApiRequestError &&
        e.code === "AI_CLOUD_CONSENT_REQUIRED"
      )
        setConsentApp(selected.app);
      else setError(explain(e));
    } finally {
      setBusy(false);
    }
  }
  async function consent(app: string, granted: boolean) {
    setBusy(true);
    setError("");
    try {
      await mailboxRequest(root + "/consents/" + encodeURIComponent(app), {
        method: "PUT",
        body: { granted },
      });
      setConsentApp("");
      setRefresh((x) => x + 1);
    } catch (e) {
      setError(explain(e));
    } finally {
      setBusy(false);
    }
  }
  async function changeSaved(id: string, promote: boolean) {
    setBusy(true);
    setError("");
    try {
      await mailboxRequest(
        root +
          "/summaries/" +
          encodeURIComponent(id) +
          (promote ? "/default" : ""),
        { method: promote ? "PUT" : "DELETE", body: message },
      );
      setResult(null);
      setRefresh((x) => x + 1);
    } catch (e) {
      setError(explain(e));
    } finally {
      setBusy(false);
    }
  }
  const loading = tasksLoading || summariesLoading;
  if (!choices.length && onAdopt) return null;
  if (!onAdopt && !loading && !choices.length && !saved.length) return null;
  const main = result?.revised_text || result?.body || result?.translated_text;
  const shown = result && !(task === "summary" && saved.length > 0);
  return (
    <details
      className="mb-2 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] px-3.5 py-1 text-[13px] text-[var(--um-ink)]"
      open={open}
      onToggle={(e) => setOpen(e.currentTarget.open)}
    >
      <summary className="cursor-pointer py-1.5 text-[13px] font-semibold tracking-[-0.01em] text-[var(--um-ink)]">
        {t("workspace.ai.title")}
      </summary>
      {open && (
        <div className="space-y-2 py-2">
          {choices.length > 0 && (
            <>
              <label className="block">
                {t("workspace.ai.task")}{" "}
                <select
                  className="rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)] px-2 py-1 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]"
                  value={task}
                  disabled={busy}
                  onChange={(e) => {
                    setTask(e.target.value as Task);
                    setResult(null);
                    setError("");
                    setPending(false);
                    setConsentApp("");
                    setInstruction("");
                  }}
                >
                  {choices.map((x) => (
                    <option key={x.task} value={x.task.split("@")[0]}>
                      {t("workspace.ai." + x.task.split("@")[0])}
                    </option>
                  ))}
                </select>
              </label>
              {task === "translate" && (
                <Input
                  aria-label={t("workspace.ai.language")}
                  placeholder={t("workspace.ai.language")}
                  value={language}
                  onChange={(e) => setLanguage(e.target.value)}
                  maxLength={32}
                />
              )}
              {(task === "summary" ||
                task === "draft" ||
                task === "improve") && (
                <Input
                  aria-label={t("workspace.ai.instruction")}
                  placeholder={t("workspace.ai.instruction")}
                  value={instruction}
                  onChange={(e) => setInstruction(e.target.value)}
                  maxLength={4000}
                />
              )}
              <div className="flex flex-wrap gap-2">
                <Button
                  type="button"
                  size="sm"
                  disabled={
                    busy ||
                    locked ||
                    (!onAdopt && task === "summary" && !!instruction.trim())
                  }
                  onClick={() => void run()}
                >
                  {t(
                    pending
                      ? "workspace.ai.check"
                      : !selected?.delegated
                        ? "workspace.ai.authorize"
                        : "workspace.ai.run",
                  )}
                </Button>
                {task === "summary" && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    disabled={busy}
                    onClick={() => void run(true)}
                  >
                    {t("workspace.ai.regenerate")}
                  </Button>
                )}
              </div>
            </>
          )}
          {consentApp && (
            <div className="space-y-1">
              <p>{t("workspace.ai.disclose", { app: consentApp })}</p>
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={busy}
                onClick={() => void consent(consentApp, true)}
              >
                {t("workspace.ai.allow")}
              </Button>
            </div>
          )}
          {selected?.cloud_consent && (
            <Button
              type="button"
              variant="link"
              size="sm"
              disabled={busy}
              onClick={() => void consent(selected.app, false)}
            >
              {t("workspace.ai.revoke", { app: selected.app })}
            </Button>
          )}
          {grantApp && (
            <PluginConsentDialog
              request={{ pluginId: grantApp, requiredScopes: ["mail:read"] }}
              onClose={() => setGrantApp("")}
              onGranted={() => {
                setGrantApp("");
                setRefresh((x) => x + 1);
              }}
            />
          )}
          {busy && <p role="status">{t("workspace.ai.working")}</p>}
          {pending && <p role="status">{t("workspace.ai.pending")}</p>}
          {error && (
            <p role="alert" className="text-destructive">
              {error}
            </p>
          )}
          {shown && (
            <div className="whitespace-pre-wrap">
              {main || result.category || result.risk_level}
              {typeof result.confidence === "number" &&
                " · " + Math.round(result.confidence * 100) + "%"}
              {result.bullets?.map((x, i) => (
                <p key={i}>{x}</p>
              ))}
              {result.reasons?.map((x, i) => (
                <p key={i}>{x}</p>
              ))}
              {main && onAdopt && (
                <div>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    disabled={locked || inputAtRun !== draft}
                    onClick={() => {
                      onAdopt(main, result.subject);
                      setResult(null);
                    }}
                  >
                    {t("workspace.ai.adopt")}
                  </Button>
                </div>
              )}
            </div>
          )}
          {!onAdopt &&
            (task === "summary" || !choices.length) &&
            saved.map((s) => (
              <div
                className="border-t border-[var(--um-border)] pt-2"
                key={s.operation_id}
              >
                {s.is_default && (
                  <p className="font-medium">{t("workspace.ai.default")}</p>
                )}
                <ul className="list-disc pl-4">
                  {s.result.bullets?.map((x, i) => (
                    <li key={i}>{x}</li>
                  ))}
                </ul>
                <div className="flex gap-2">
                  {!s.is_default && (
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      disabled={busy}
                      onClick={() => void changeSaved(s.operation_id, true)}
                    >
                      {t("workspace.ai.make_default")}
                    </Button>
                  )}
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    disabled={busy}
                    onClick={() => void changeSaved(s.operation_id, false)}
                  >
                    {t("workspace.ai.delete")}
                  </Button>
                </div>
              </div>
            ))}
          {!choices.length && !saved.length && !error && (
            <p>{t("workspace.ai.empty")}</p>
          )}
        </div>
      )}
    </details>
  );
}
