import { useCallback, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { loadTextdomain } from "@urmail/i18n";
import { Plus, Puzzle, Save, Trash2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import {
  appLabel,
  deleteAppRule,
  listAppRules,
  listRuleExtensions,
  saveAppRule,
  type AppRule,
  type AppRuleDraft,
  type AppRuleItem,
  type ParamsSchema,
  type ParamsSchemaProperty,
  type RuleExtension,
} from "@/features/webmail/mailbox-pipeline-api";

type Bundles = Record<string, Record<string, string>>;

const SELECT_CLASS =
  "h-9 w-full rounded-md border border-[var(--um-border)] bg-transparent px-2 text-sm";

function emptyDraft(): AppRuleDraft {
  return {
    name: "",
    enabled: true,
    match: "all",
    conditions: [],
    actions: [],
  };
}

/** 按 Schema 默认值生成初始参数（只处理标量属性，与后端校验的子集一致）。 */
export function defaultParams(
  schema: ParamsSchema | undefined,
): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const [name, prop] of Object.entries(schema?.properties ?? {})) {
    if (prop.default !== undefined) out[name] = prop.default;
  }
  return out;
}

/** 把表单里的字符串输入还原成 Schema 声明的类型；无法解析的数字保持缺省（由后端复核）。 */
export function coerceParam(
  prop: ParamsSchemaProperty,
  raw: string,
): string | number | undefined {
  if (prop.type === "integer" || prop.type === "number") {
    if (raw.trim() === "") return undefined;
    const n = Number(raw);
    if (!Number.isFinite(n)) return undefined;
    return prop.type === "integer" ? Math.trunc(n) : n;
  }
  return raw;
}

interface ParamsFieldsProps {
  schema?: ParamsSchema;
  value: Record<string, unknown>;
  onChange: (next: Record<string, unknown>) => void;
  testId: string;
}

function ParamsFields({ schema, value, onChange, testId }: ParamsFieldsProps) {
  const entries = Object.entries(schema?.properties ?? {});
  if (entries.length === 0) return null;
  const required = new Set(schema?.required ?? []);
  const set = (name: string, v: unknown) => {
    const next = { ...value };
    if (v === undefined) delete next[name];
    else next[name] = v;
    onChange(next);
  };
  return (
    <div className="mt-2 grid gap-2 sm:grid-cols-2" data-testid={testId}>
      {entries.map(([name, prop]) => {
        const label = (prop.title || name) + (required.has(name) ? " *" : "");
        const current = value[name];
        const id = `${testId}-${name}`;
        return (
          <label key={name} className="space-y-1 text-xs" htmlFor={id}>
            <span className="text-[var(--um-ink-secondary)]">{label}</span>
            {prop.type === "boolean" ? (
              <div>
                <Switch
                  id={id}
                  checked={current === true}
                  onCheckedChange={(v) => set(name, v)}
                />
              </div>
            ) : prop.enum && prop.enum.length > 0 ? (
              <select
                id={id}
                className={SELECT_CLASS}
                value={current === undefined ? "" : String(current)}
                onChange={(e) => {
                  const picked = prop.enum?.find(
                    (o) => String(o) === e.target.value,
                  );
                  set(name, picked);
                }}
              >
                <option value="" />
                {prop.enum.map((o) => (
                  <option key={String(o)} value={String(o)}>
                    {String(o)}
                  </option>
                ))}
              </select>
            ) : (
              <Input
                id={id}
                type={prop.type === "string" ? "text" : "number"}
                value={current === undefined ? "" : String(current)}
                maxLength={prop.type === "string" ? prop.maxLength : undefined}
                min={prop.minimum}
                max={prop.maximum}
                onChange={(e) => set(name, coerceParam(prop, e.target.value))}
              />
            )}
            {prop.description && (
              <span className="block text-[11px] text-[var(--um-ink-muted)]">
                {prop.description}
              </span>
            )}
          </label>
        );
      })}
    </div>
  );
}

interface ItemListProps {
  kind: "condition" | "action";
  items: AppRuleItem[];
  extensions: RuleExtension[];
  label: (ext: RuleExtension) => string;
  onChange: (next: AppRuleItem[]) => void;
}

function ItemList({ kind, items, extensions, label, onChange }: ItemListProps) {
  const { t } = useTranslation();
  const options = extensions.filter((e) => e.kind === kind);
  const byType = new Map(options.map((e) => [e.type, e]));
  const update = (i: number, item: AppRuleItem) =>
    onChange(items.map((it, idx) => (idx === i ? item : it)));
  return (
    <div className="space-y-2" data-testid={`app-rule-${kind}s`}>
      {items.map((item, i) => {
        const ext = byType.get(item.type);
        return (
          <div
            key={i}
            className="rounded-md border border-[var(--um-border)] p-2"
          >
            <div className="flex items-center gap-2">
              <select
                className={SELECT_CLASS}
                aria-label={
                  kind === "condition"
                    ? t("webmail_next.app_rules.condition_type", "Condition")
                    : t("webmail_next.app_rules.action_type", "Action")
                }
                value={item.type}
                onChange={(e) => {
                  const next = byType.get(e.target.value);
                  update(i, {
                    type: e.target.value,
                    params: defaultParams(next?.params_schema),
                  });
                }}
              >
                {!ext && <option value={item.type}>{item.type}</option>}
                {options.map((o) => (
                  <option key={o.type} value={o.type}>
                    {label(o)}
                  </option>
                ))}
              </select>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                aria-label={t("webmail_next.app_rules.remove_item", "Remove")}
                onClick={() => onChange(items.filter((_, idx) => idx !== i))}
              >
                <Trash2 className="h-3.5 w-3.5" />
              </Button>
            </div>
            <ParamsFields
              schema={ext?.params_schema}
              value={item.params ?? {}}
              onChange={(params) => update(i, { ...item, params })}
              testId={`app-rule-${kind}-${i}-params`}
            />
          </div>
        );
      })}
      <Button
        type="button"
        variant="outline"
        size="sm"
        disabled={options.length === 0}
        onClick={() =>
          onChange([
            ...items,
            {
              type: options[0].type,
              params: defaultParams(options[0].params_schema),
            },
          ])
        }
      >
        <Plus className="mr-1 h-3.5 w-3.5" />
        {kind === "condition"
          ? t("webmail_next.app_rules.add_condition", "Add condition")
          : t("webmail_next.app_rules.add_action", "Add action")}
      </Button>
    </div>
  );
}

/**
 * 应用规则（M4）：应用提供的规则条件 / 动作。条件由应用同步判断（失败 = 不匹配），
 * 动作异步执行（只能标记已读 / 星标 / 标签 / 移动）。参数表单由应用清单里的 params_schema 渲染。
 * 没有任何可用扩展且没有已保存规则时不渲染，避免给没安装相关应用的用户添噪音。
 */
export function AppRulesSection() {
  const { t, i18n } = useTranslation();
  const language = i18n?.language ?? "en";
  const errorMessage = useApiErrorMessage();
  const [loading, setLoading] = useState(true);
  const [extensions, setExtensions] = useState<RuleExtension[]>([]);
  const [rules, setRules] = useState<AppRule[]>([]);
  const [bundles, setBundles] = useState<Bundles>({});
  const [editing, setEditing] = useState<AppRuleDraft | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [unavailable, setUnavailable] = useState(false);
  const [pendingDelete, setPendingDelete] = useState<AppRule | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const [ext, rs] = await Promise.all([
        listRuleExtensions(),
        listAppRules(),
      ]);
      setExtensions(ext);
      setRules(rs);
      const apps = [...new Set(ext.map((e) => e.app_id))];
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
      setBundles(Object.fromEntries(loaded));
      setError(null);
    } catch {
      // 应用规则是可选能力：加载失败时整体隐藏，不打扰没有安装相关应用的用户。
      setUnavailable(true);
    } finally {
      setLoading(false);
    }
  }, [language]);

  useEffect(() => {
    void load();
  }, [load]);

  const label = useCallback(
    (ext: RuleExtension) =>
      appLabel(bundles[ext.app_id], ext.label_key, ext.type),
    [bundles],
  );
  const labelByType = useMemo(
    () => new Map(extensions.map((e) => [e.type, label(e)])),
    [extensions, label],
  );

  if (
    loading ||
    unavailable ||
    (extensions.length === 0 && rules.length === 0)
  ) {
    return null;
  }

  const save = async (draft: AppRuleDraft) => {
    setSaving(true);
    try {
      await saveAppRule(draft);
      setEditing(null);
      setError(null);
      await load();
    } catch (err: unknown) {
      setError(errorMessage(err));
    } finally {
      setSaving(false);
    }
  };

  const summary = (items: AppRuleItem[]) =>
    items.map((i) => labelByType.get(i.type) ?? i.type).join(" · ");

  return (
    <section className="space-y-3" data-testid="app-rules-section">
      <div>
        <h3 className="flex items-center gap-2 text-sm font-semibold">
          <Puzzle className="h-4 w-4" />
          {t("webmail_next.app_rules.title", "App rules")}
        </h3>
        <p className="mt-1 text-xs text-[var(--um-ink-secondary)]">
          {t(
            "webmail_next.app_rules.desc",
            "Conditions and actions provided by installed apps. Conditions are checked with a strict time limit; if an app fails to answer, the condition counts as not matching.",
          )}
        </p>
      </div>

      {error && (
        <p role="alert" className="text-xs text-red-600">
          {error}
        </p>
      )}

      <ul className="space-y-2">
        {rules.map((r) => (
          <li
            key={r.id}
            className="flex items-center justify-between gap-3 rounded-md border border-[var(--um-border)] p-3"
            data-testid={`app-rule-${r.id}`}
          >
            <button
              type="button"
              className="min-w-0 flex-1 text-left"
              onClick={() => setEditing({ ...r })}
            >
              <div className="truncate text-sm font-medium">{r.name}</div>
              <div className="truncate text-xs text-[var(--um-ink-secondary)]">
                {summary(r.conditions)} → {summary(r.actions)}
              </div>
            </button>
            <Switch
              checked={r.enabled}
              aria-label={t("webmail_next.app_rules.enabled", "Enabled")}
              onCheckedChange={(v) => void save({ ...r, enabled: v })}
            />
            <Button
              type="button"
              variant="ghost"
              size="sm"
              aria-label={t("webmail_next.app_rules.delete", "Delete")}
              onClick={() => setPendingDelete(r)}
            >
              <Trash2 className="h-3.5 w-3.5" />
            </Button>
          </li>
        ))}
      </ul>

      {editing ? (
        <div
          className="space-y-3 rounded-md border border-[var(--um-border)] p-3"
          data-testid="app-rule-editor"
        >
          <Input
            value={editing.name}
            maxLength={100}
            placeholder={t("webmail_next.app_rules.name", "Rule name")}
            aria-label={t("webmail_next.app_rules.name", "Rule name")}
            onChange={(e) => setEditing({ ...editing, name: e.target.value })}
          />
          <label className="flex items-center gap-2 text-xs">
            <span>{t("webmail_next.app_rules.match", "Match")}</span>
            <select
              className={SELECT_CLASS + " max-w-40"}
              value={editing.match}
              onChange={(e) =>
                setEditing({
                  ...editing,
                  match: e.target.value === "any" ? "any" : "all",
                })
              }
            >
              <option value="all">
                {t("webmail_next.app_rules.match_all", "All conditions")}
              </option>
              <option value="any">
                {t("webmail_next.app_rules.match_any", "Any condition")}
              </option>
            </select>
          </label>
          <div className="text-xs font-medium">
            {t("webmail_next.app_rules.conditions", "Conditions")}
          </div>
          <ItemList
            kind="condition"
            items={editing.conditions}
            extensions={extensions}
            label={label}
            onChange={(conditions) => setEditing({ ...editing, conditions })}
          />
          <div className="text-xs font-medium">
            {t("webmail_next.app_rules.actions", "Actions")}
          </div>
          <ItemList
            kind="action"
            items={editing.actions}
            extensions={extensions}
            label={label}
            onChange={(actions) => setEditing({ ...editing, actions })}
          />
          <div className="flex justify-end gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => setEditing(null)}
            >
              {t("webmail_next.app_rules.cancel", "Cancel")}
            </Button>
            <Button
              type="button"
              size="sm"
              disabled={
                saving ||
                editing.name.trim() === "" ||
                editing.conditions.length === 0 ||
                editing.actions.length === 0
              }
              onClick={() => void save(editing)}
              data-testid="app-rule-save"
            >
              <Save className="mr-1 h-3.5 w-3.5" />
              {t("webmail_next.app_rules.save", "Save")}
            </Button>
          </div>
        </div>
      ) : (
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={extensions.length === 0}
          onClick={() => setEditing(emptyDraft())}
          data-testid="app-rule-new"
        >
          <Plus className="mr-1 h-3.5 w-3.5" />
          {t("webmail_next.app_rules.new", "New app rule")}
        </Button>
      )}

      <ConfirmDialog
        open={pendingDelete !== null}
        title={t("webmail_next.app_rules.delete_title", "Delete this rule?")}
        description={pendingDelete?.name ?? ""}
        confirmLabel={t("webmail_next.app_rules.delete", "Delete")}
        cancelLabel={t("webmail_next.app_rules.cancel", "Cancel")}
        destructive
        onOpenChange={(open) => {
          if (!open) setPendingDelete(null);
        }}
        onConfirm={async () => {
          const target = pendingDelete;
          setPendingDelete(null);
          if (!target) return;
          try {
            await deleteAppRule(target.id);
            await load();
          } catch (err: unknown) {
            setError(errorMessage(err));
          }
        }}
      />
    </section>
  );
}
