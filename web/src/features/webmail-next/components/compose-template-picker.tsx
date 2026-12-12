import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { loadTextdomain } from "@urmail/i18n";
import { LayoutTemplate } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import {
  appLabel,
  listComposeTemplates,
  renderComposeTemplate,
  type ComposeTemplate,
  type RenderedTemplate,
} from "@/features/webmail/mailbox-pipeline-api";

/** 由核心填充的内置变量；其余变量由写信人输入。 */
const BUILTIN_VARIABLES = new Set(["mailbox_email", "display_name", "date"]);

export function customVariables(tpl: ComposeTemplate): string[] {
  return (tpl.variables ?? []).filter((v) => !BUILTIN_VARIABLES.has(v));
}

interface ComposeTemplatePickerProps {
  /** 渲染结果交给写信器：主题只在为空时由调用方决定是否覆盖，正文是纯文本 + 已转义 HTML。 */
  onInsert: (rendered: RenderedTemplate) => void;
  /** 只在写信窗口打开时加载，避免无谓的请求。 */
  active: boolean;
}

/**
 * 写信模板选择器（M4 compose.template）：列出对当前邮箱启用的应用模板，渲染由服务端完成
 * （纯文本变量替换，输出已转义），这里不做任何 HTML 拼接。没有可用模板时不渲染。
 */
export function ComposeTemplatePicker({
  onInsert,
  active,
}: ComposeTemplatePickerProps) {
  const { t, i18n } = useTranslation();
  const language = i18n?.language ?? "en";
  const errorMessage = useApiErrorMessage();
  const [templates, setTemplates] = useState<ComposeTemplate[]>([]);
  const [labels, setLabels] = useState<Record<string, Record<string, string>>>(
    {},
  );
  const [open, setOpen] = useState(false);
  const [picked, setPicked] = useState<ComposeTemplate | null>(null);
  const [vars, setVars] = useState<Record<string, string>>({});
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!active) return;
    let cancelled = false;
    void (async () => {
      try {
        const list = await listComposeTemplates();
        if (cancelled) return;
        setTemplates(list);
        const apps = [...new Set(list.map((x) => x.app_id))];
        const loaded = await Promise.all(
          apps.map(
            async (id) =>
              [
                id,
                await loadTextdomain(`plugin:${id}`, language).catch(
                  () => ({}) as Record<string, string>,
                ),
              ] as const,
          ),
        );
        if (!cancelled) setLabels(Object.fromEntries(loaded));
      } catch {
        if (!cancelled) setTemplates([]);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [active, language]);

  if (templates.length === 0) return null;

  const insert = async (
    tpl: ComposeTemplate,
    values: Record<string, string>,
  ) => {
    setBusy(true);
    try {
      const rendered = await renderComposeTemplate(tpl.app_id, tpl.id, values);
      onInsert(rendered);
      setOpen(false);
      setPicked(null);
      setVars({});
      setError(null);
    } catch (err: unknown) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  const choose = (tpl: ComposeTemplate) => {
    if (customVariables(tpl).length === 0) {
      void insert(tpl, {});
      return;
    }
    setPicked(tpl);
    setVars({});
  };

  const title = t("webmail_next.compose_templates.title", "Templates");

  return (
    <div
      className="relative"
      ref={rootRef}
      data-testid="compose-template-picker"
    >
      <button
        type="button"
        onClick={() => setOpen((o) => !o)}
        className="rounded-md p-1.5 text-[var(--um-ink-secondary)] transition-colors hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]"
        title={title}
        aria-label={title}
        aria-expanded={open}
      >
        <LayoutTemplate className="h-4 w-4" />
      </button>
      {open && (
        <div className="absolute bottom-10 left-0 z-40 w-64 rounded-xl border border-[var(--um-border-strong)] bg-[var(--um-surface)] p-1 shadow-[var(--elev-dock)]">
          {picked ? (
            <div className="space-y-2 p-2" data-testid="compose-template-vars">
              <div className="text-xs font-medium">
                {appLabel(labels[picked.app_id], picked.label_key, picked.id)}
              </div>
              {customVariables(picked).map((name) => (
                <label key={name} className="block space-y-1 text-xs">
                  <span className="text-[var(--um-ink-secondary)]">{name}</span>
                  <Input
                    value={vars[name] ?? ""}
                    maxLength={1024}
                    onChange={(e) =>
                      setVars({ ...vars, [name]: e.target.value })
                    }
                  />
                </label>
              ))}
              <div className="flex justify-end gap-2">
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() => setPicked(null)}
                >
                  {t("webmail_next.compose_templates.back", "Back")}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  disabled={busy}
                  onClick={() => void insert(picked, vars)}
                  data-testid="compose-template-insert"
                >
                  {t("webmail_next.compose_templates.insert", "Insert")}
                </Button>
              </div>
            </div>
          ) : (
            templates.map((tpl) => (
              <Button
                key={`${tpl.app_id}/${tpl.id}`}
                type="button"
                variant="ghost"
                disabled={busy}
                onClick={() => choose(tpl)}
                className="h-auto w-full flex-col items-start rounded-lg px-2.5 py-1.5 text-left text-xs font-normal hover:bg-[var(--um-row-hover)]"
              >
                <div className="truncate font-medium text-[var(--um-ink)]">
                  {appLabel(labels[tpl.app_id], tpl.label_key, tpl.id)}
                </div>
                <div className="truncate text-[var(--um-ink-secondary)]">
                  {tpl.app_id}
                </div>
              </Button>
            ))
          )}
          {error && (
            <p role="alert" className="px-2 py-1 text-xs text-red-600">
              {error}
            </p>
          )}
        </div>
      )}
    </div>
  );
}
