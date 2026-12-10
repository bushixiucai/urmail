import { formatH23DateTime } from "@/lib/format-h23";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { PluginVisibilityPanel } from "./plugin-visibility-panel";
const api = "/api/v1/workspace/ai";
type Policy = { task: string; app: string; providers: string[] | null };
type Budget = { calls: number; tokens: number; cost_micros: number };
type Audit = {
  operation_id: string;
  task_type: string;
  app_id: string;
  status: string;
  locality: string;
  payer: string;
  actual_tokens: number;
  actual_cost_micros: number;
  created_at: number;
};
export function WorkspaceAIAdminPanel({ canWrite }: { canWrite: boolean }) {
  const { t } = useTranslation();
  const explain = useApiErrorMessage();
  const [open, setOpen] = useState(false);
  const [policies, setPolicies] = useState<Policy[]>([]);
  const [task, setTask] = useState("summary@1");
  const [app, setApp] = useState("");
  const [mailbox, setMailbox] = useState("0");
  const [budget, setBudget] = useState<Budget>();
  const [audit, setAudit] = useState<Audit[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [revision, setRevision] = useState(0);
  const selected = policies.find((p) => p.task === task);
  useEffect(() => {
    if (!open) return;
    const ac = new AbortController();
    request<{ policies: Policy[] }>(api + "/policy", { signal: ac.signal })
      .then((v) => {
        if (!ac.signal.aborted) setPolicies(v.policies);
      })
      .catch((e) => {
        if (!ac.signal.aborted) setError(explain(e));
      });
    return () => ac.abort();
  }, [open, revision, explain]);
  useEffect(() => setApp(selected?.app || ""), [selected]);
  useEffect(() => {
    setBudget(undefined);
    setAudit([]);
    setNotice("");
  }, [mailbox]);
  const mailboxIsValid =
    /^(0|[1-9]\d*)$/.test(mailbox) && Number.isSafeInteger(Number(mailbox));
  async function operate(action: () => Promise<void>) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await action();
    } catch (e) {
      setError(explain(e));
    } finally {
      setBusy(false);
    }
  }
  async function loadBudget() {
    if (!mailboxIsValid) return;
    await operate(async () => {
      const [values, history] = await Promise.all([
        request<Budget>(api + "/budgets/" + mailbox),
        mailbox === "0"
          ? Promise.resolve({ operations: [] })
          : request<{ operations: Audit[] | null }>(api + "/audit/" + mailbox),
      ]);
      setBudget({
        calls: values.calls,
        tokens: values.tokens,
        cost_micros: values.cost_micros,
      });
      setAudit(history.operations || []);
    });
  }
  return (
    <details
      className="rounded-md border p-3"
      open={open}
      onToggle={(e) => setOpen(e.currentTarget.open)}
    >
      <summary className="cursor-pointer font-medium">
        {t("workspace.ai.admin")}
      </summary>
      {open && (
        <div className="space-y-3 pt-3 text-sm">
          <div className="flex flex-wrap items-end gap-2">
            <label>
              {t("workspace.ai.task")}{" "}
              <select
                disabled={busy}
                value={task}
                onChange={(e) => setTask(e.target.value)}
              >
                {policies.map((p) => (
                  <option key={p.task} value={p.task}>
                    {t("workspace.ai." + p.task.split("@")[0])}
                  </option>
                ))}
              </select>
            </label>
            <label>
              {t("workspace.ai.provider")}{" "}
              <select
                value={app}
                disabled={busy || !canWrite}
                onChange={(e) => setApp(e.target.value)}
              >
                <option value="">{t("workspace.ai.off")}</option>
                {Array.from(
                  new Set([
                    ...(selected?.providers || []),
                    ...(selected?.app ? [selected.app] : []),
                  ]),
                ).map((id) => (
                  <option key={id}>{id}</option>
                ))}
              </select>
            </label>
            <Button
              type="button"
              size="sm"
              disabled={busy || !canWrite || app === selected?.app}
              onClick={() =>
                void operate(async () => {
                  await request(api + "/policy/" + task, {
                    method: "PUT",
                    body: { app },
                  });
                  setRevision((x) => x + 1);
                  setNotice(t("workspace.ai.saved"));
                })
              }
            >
              {t("workspace.ai.save")}
            </Button>
          </div>
          {selected && (
            <PluginVisibilityPanel
              key={task}
              pluginId={task}
              pluginName={t("workspace.ai." + task.split("@")[0])}
              policyEndpoint={api + "/scope/" + task}
              canWrite={canWrite}
            />
          )}
          <div className="space-y-2 border-t pt-3">
            <label>
              {t("workspace.ai.budget_mailbox")}
              <Input
                type="number"
                min="0"
                value={mailbox}
                disabled={busy}
                onChange={(e) => setMailbox(e.target.value)}
              />
            </label>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={busy || !mailboxIsValid}
              onClick={() => void loadBudget()}
            >
              {t("workspace.ai.load_budget")}
            </Button>
            {budget && (
              <div className="space-y-2">
                <p>{t("workspace.ai.budget_help")}</p>
                <div className="flex flex-wrap items-end gap-2">
                  {(["calls", "tokens", "cost_micros"] as const).map((k) => (
                    <label key={k}>
                      {t("workspace.ai." + k)}
                      <Input
                        type="number"
                        min="0"
                        disabled={busy || !canWrite}
                        value={budget[k]}
                        onChange={(e) =>
                          setBudget({ ...budget, [k]: Number(e.target.value) })
                        }
                      />
                    </label>
                  ))}
                  <Button
                    type="button"
                    size="sm"
                    disabled={
                      !canWrite ||
                      busy ||
                      Object.values(budget).some(
                        (x) => !Number.isSafeInteger(x) || x < 0,
                      )
                    }
                    onClick={() =>
                      void operate(async () => {
                        await request(api + "/budgets/" + mailbox, {
                          method: "PUT",
                          body: budget,
                        });
                        setNotice(t("workspace.ai.saved"));
                      })
                    }
                  >
                    {t("workspace.ai.save")}
                  </Button>
                </div>
              </div>
            )}
            {budget && mailbox !== "0" && (
              <div>
                <p className="font-medium">{t("workspace.ai.audit")}</p>
                {!audit.length && <p>{t("workspace.ai.no_usage")}</p>}
                <ul>
                  {audit.map((op) => (
                    <li className="border-t py-1" key={op.operation_id}>
                      {formatH23DateTime(new Date(op.created_at * 1000))} ·{" "}
                      {t("workspace.ai." + op.task_type.split("@")[0])} ·{" "}
                      {op.app_id} · {t("workspace.ai." + op.locality)} ·{" "}
                      {t("workspace.ai." + op.payer)} ·{" "}
                      {t("workspace.ai." + op.status)} · {op.actual_tokens}{" "}
                      tokens · {op.actual_cost_micros} µ
                    </li>
                  ))}
                </ul>
              </div>
            )}
          </div>
          {error && (
            <p role="alert" className="text-destructive">
              {error}
            </p>
          )}
          {notice && <p role="status">{notice}</p>}
        </div>
      )}
    </details>
  );
}
