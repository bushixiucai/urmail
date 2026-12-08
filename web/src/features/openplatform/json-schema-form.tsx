import { KeyboardEvent, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Plus, X } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";

export interface SchemaAction {
  id: string;
  label_key?: string;
  label?: string;
  variant?: "default" | "secondary" | "outline" | "destructive" | "ghost";
}

export interface VisibleWhenRule {
  field: string;
  equals?: unknown;
  notEquals?: unknown;
  truthy?: boolean;
}

export interface SchemaSection {
  id?: string;
  title?: string;
  title_key?: string;
  description?: string;
  description_key?: string;
  fields?: string[];
  actions?: SchemaAction[];
  "x-actions"?: SchemaAction[];
  "x-visible-when"?: VisibleWhenRule | VisibleWhenRule[];
}

interface SchemaProperty {
  type?: string;
  title?: string;
  description?: string;
  default?: unknown;
  enum?: string[];
  format?: string;
  items?: SchemaProperty;
  properties?: Record<string, SchemaProperty>;
  "x-visible-when"?: VisibleWhenRule | VisibleWhenRule[];
  "x-actions"?: SchemaAction[];
  "x-section"?: string;
  "x-group"?: string;
}

function getByPath(
  obj: Record<string, unknown>,
  path: string,
  defaults?: Record<string, unknown>,
): unknown {
  const parts = path.split(".").filter(Boolean);
  let cur: unknown = obj;
  for (const part of parts) {
    if (cur && typeof cur === "object" && !Array.isArray(cur)) {
      cur = (cur as Record<string, unknown>)[part];
    } else {
      cur = undefined;
      break;
    }
  }
  if (cur !== undefined) return cur;
  if (!defaults) return undefined;
  let defCur: unknown = defaults;
  for (const part of parts) {
    if (defCur && typeof defCur === "object" && !Array.isArray(defCur)) {
      defCur = (defCur as Record<string, unknown>)[part];
    } else {
      return undefined;
    }
  }
  return defCur;
}

function extractSchemaDefaults(
  props: Record<string, SchemaProperty> | null,
): Record<string, unknown> {
  if (!props) return {};
  const out: Record<string, unknown> = {};
  for (const [k, p] of Object.entries(props)) {
    if (p.properties) {
      out[k] = extractSchemaDefaults(p.properties);
    } else if (p.default !== undefined) {
      out[k] = p.default;
    }
  }
  return out;
}

function evaluateSingleRule(
  rule: VisibleWhenRule,
  rootValue: Record<string, unknown>,
  defaults: Record<string, unknown>,
): boolean {
  const actual = getByPath(rootValue, rule.field, defaults);
  if (rule.equals !== undefined && actual !== rule.equals) {
    return false;
  }
  if (rule.notEquals !== undefined && actual === rule.notEquals) {
    return false;
  }
  if (rule.truthy !== undefined && Boolean(actual) !== rule.truthy) {
    return false;
  }
  return true;
}

function isVisible(
  ruleOrRules: VisibleWhenRule | VisibleWhenRule[] | undefined,
  rootValue: Record<string, unknown>,
  defaults: Record<string, unknown>,
): boolean {
  if (!ruleOrRules) return true;
  if (Array.isArray(ruleOrRules)) {
    return ruleOrRules.every((r) => evaluateSingleRule(r, rootValue, defaults));
  }
  return evaluateSingleRule(ruleOrRules, rootValue, defaults);
}

function isSecretKey(key: string, format?: string): boolean {
  if (format === "password") return true;
  return /(secret|token|password|api_key)/i.test(key);
}

function normalizeArrayItems(raw: unknown): unknown[] {
  if (Array.isArray(raw)) return raw;
  if (typeof raw === "string") {
    return raw
      .split(",")
      .map((s) => s.trim())
      .filter((s) => s.length > 0);
  }
  return [];
}

function parseChipToken(
  rawToken: string,
  itemType?: string,
): { ok: true; value: unknown } | { ok: false } {
  const trimmed = rawToken.trim();
  if (!trimmed) return { ok: false };
  if (itemType === "integer") {
    if (!/^-?\d+$/.test(trimmed)) return { ok: false };
    const n = Number.parseInt(trimmed, 10);
    return Number.isSafeInteger(n) ? { ok: true, value: n } : { ok: false };
  }
  if (itemType === "number") {
    const n = Number(trimmed);
    return Number.isFinite(n) ? { ok: true, value: n } : { ok: false };
  }
  return { ok: true, value: trimmed };
}

interface ArrayChipInputProps {
  id?: string;
  value: unknown;
  itemType?: string;
  required?: boolean;
  onChange: (next: unknown[]) => void;
}

function ArrayChipInput({
  id,
  value,
  itemType,
  required,
  onChange,
}: ArrayChipInputProps) {
  const { t } = useTranslation();
  const [draft, setDraft] = useState("");
  const items = useMemo(() => normalizeArrayItems(value), [value]);

  const commitTokens = (rawInput: string) => {
    const parts = rawInput
      .split(/[,\n]+/)
      .map((s) => s.trim())
      .filter(Boolean);
    if (parts.length === 0) return;

    const next = [...items];
    for (const part of parts) {
      const parsed = parseChipToken(part, itemType);
      if (!parsed.ok) continue;
      if (!next.some((existing) => String(existing) === String(parsed.value))) {
        next.push(parsed.value);
      }
    }
    onChange(next);
    setDraft("");
  };

  const handleKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "Enter" || e.key === ",") {
      e.preventDefault();
      commitTokens(draft);
    } else if (e.key === "Backspace" && draft === "" && items.length > 0) {
      e.preventDefault();
      onChange(items.slice(0, -1));
    }
  };

  return (
    <div className="space-y-2">
      {items.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {items.map((item, idx) => (
            <Badge
              key={`${String(item)}-${idx}`}
              variant="secondary"
              className="gap-1 pr-1 font-normal"
            >
              <span className="max-w-[220px] truncate">{String(item)}</span>
              <button
                type="button"
                aria-label={t("json_schema.remove_item", {
                  defaultValue: "Remove {{item}}",
                  item: String(item),
                })}
                onClick={() => onChange(items.filter((_, i) => i !== idx))}
                className="rounded-full p-0.5 text-muted-foreground hover:bg-background hover:text-foreground cursor-pointer"
              >
                <X className="h-3 w-3" />
              </button>
            </Badge>
          ))}
        </div>
      )}
      <div className="flex items-center gap-1.5">
        <Input
          id={id}
          type="text"
          value={draft}
          placeholder={
            itemType === "integer" || itemType === "number"
              ? t("json_schema.chip_placeholder_number", {
                  defaultValue: "Type a number and press Enter…",
                })
              : t("json_schema.chip_placeholder", {
                  defaultValue: "Type a value and press Enter…",
                })
          }
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={handleKeyDown}
          onBlur={() => {
            if (draft.trim()) commitTokens(draft);
          }}
          required={required && items.length === 0}
        />
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="h-9 shrink-0"
          onClick={() => commitTokens(draft)}
          disabled={!draft.trim()}
        >
          <Plus className="h-3.5 w-3.5 mr-1" />
          {t("json_schema.add_item", { defaultValue: "Add" })}
        </Button>
      </div>
    </div>
  );
}

interface SecretFieldInputProps {
  id: string;
  label: string;
  description?: string;
  value: unknown;
  required?: boolean;
  configured?: boolean;
  onChange: (next: string) => void;
}

const MASKED_SECRET_SENTINEL = "********";

function SecretFieldInput({
  id,
  label,
  description,
  value,
  required,
  configured,
  onChange,
}: SecretFieldInputProps) {
  const { t } = useTranslation();
  const [cleared, setCleared] = useState(false);

  const isMaskedSentinel = value === MASKED_SECRET_SENTINEL;
  const isConfigured = !cleared && (Boolean(configured) || isMaskedSentinel);
  const displayValue =
    isMaskedSentinel || (isConfigured && value === undefined)
      ? ""
      : typeof value === "string"
        ? value
        : "";

  return (
    <div className="space-y-1">
      <div className="flex items-center justify-between gap-2">
        <label htmlFor={id} className="text-xs font-medium">
          {label}
          {required && !isConfigured && (
            <span className="text-destructive ml-0.5">*</span>
          )}
        </label>
        <div className="flex items-center gap-2">
          {isConfigured && (
            <Badge variant="success" className="text-[11px]">
              {t("page.open_platform.plugins.secret_configured")}
            </Badge>
          )}
          {isConfigured && (
            <button
              type="button"
              onClick={() => {
                setCleared(true);
                onChange("");
              }}
              className="text-[11px] underline text-muted-foreground hover:text-foreground cursor-pointer"
            >
              {t("page.open_platform.plugins.secret_clear")}
            </button>
          )}
          {cleared && (
            <button
              type="button"
              onClick={() => {
                setCleared(false);
                onChange(MASKED_SECRET_SENTINEL);
              }}
              className="text-[11px] underline text-primary cursor-pointer"
            >
              {t("page.open_platform.plugins.secret_keep_existing")}
            </button>
          )}
        </div>
      </div>
      <Input
        id={id}
        type="password"
        autoComplete="new-password"
        value={displayValue}
        placeholder={
          isConfigured
            ? t("page.open_platform.plugins.secret_keep_placeholder")
            : undefined
        }
        onChange={(e) => {
          setCleared(false);
          onChange(e.target.value);
        }}
        required={required && !isConfigured}
      />
      {description && (
        <p className="text-[11px] text-muted-foreground">{description}</p>
      )}
    </div>
  );
}

interface JsonSchemaFormProps {
  schema?: Record<string, unknown>;
  value: Record<string, unknown>;
  configuredFields?: Record<string, boolean>;
  i18nPrefix?: string;
  onChange: (next: Record<string, unknown>) => void;
  onAction?: (actionId: string) => void;
  runningActionId?: string | null;
}

function renderActionButtons(
  actions: SchemaAction[] | undefined,
  onAction: ((actionId: string) => void) | undefined,
  runningActionId: string | null | undefined,
  t: (k: string, opts?: { defaultValue?: string }) => string,
) {
  if (!actions || actions.length === 0 || !onAction) return null;
  return (
    <div className="flex flex-wrap items-center gap-2">
      {actions.map((action) => {
        const label = action.label_key
          ? t(action.label_key, { defaultValue: action.label ?? action.id })
          : (action.label ?? action.id);
        return (
          <Button
            key={action.id}
            type="button"
            variant={action.variant ?? "outline"}
            size="sm"
            disabled={runningActionId === action.id}
            onClick={() => onAction(action.id)}
          >
            {label}
          </Button>
        );
      })}
    </div>
  );
}

export function JsonSchemaForm({
  schema,
  value,
  configuredFields,
  i18nPrefix,
  onChange,
  onAction,
  runningActionId,
}: JsonSchemaFormProps) {
  const { t } = useTranslation();
  const [rawMode, setRawMode] = useState(false);
  const [rawText, setRawText] = useState(() => JSON.stringify(value, null, 2));
  const [rawError, setRawError] = useState<string | null>(null);

  const props =
    (schema?.properties as Record<string, SchemaProperty> | undefined) ?? null;
  const required = new Set<string>(
    Array.isArray(schema?.required) ? (schema?.required as string[]) : [],
  );
  const defaults = useMemo(() => extractSchemaDefaults(props), [props]);

  const rawSections =
    (schema?.["x-sections"] as SchemaSection[] | undefined) ??
    (schema?.["ui:groups"] as SchemaSection[] | undefined);
  const rootActions = schema?.["x-actions"] as SchemaAction[] | undefined;

  useEffect(() => {
    setRawText(JSON.stringify(value, null, 2));
  }, [value]);

  if (!props || Object.keys(props).length === 0 || rawMode) {
    return (
      <div className="space-y-2">
        {props && Object.keys(props).length > 0 && (
          <div className="flex justify-end">
            <button
              type="button"
              onClick={() => setRawMode(false)}
              className="text-xs underline text-primary cursor-pointer"
            >
              {t("page.open_platform.plugins.use_form_editor")}
            </button>
          </div>
        )}
        <textarea
          rows={6}
          value={rawText}
          onChange={(e) => {
            const next = e.target.value;
            setRawText(next);
            try {
              const parsed = JSON.parse(next) as Record<string, unknown>;
              if (
                parsed &&
                typeof parsed === "object" &&
                !Array.isArray(parsed)
              ) {
                setRawError(null);
                onChange(parsed);
              } else {
                setRawError(
                  t("page.open_platform.plugins.invalid_json_object"),
                );
              }
            } catch {
              setRawError(t("page.open_platform.plugins.invalid_json_object"));
            }
          }}
          className="w-full rounded-md border bg-background p-2.5 font-mono text-xs"
        />
        {rawError && <p className="text-xs text-destructive">{rawError}</p>}
      </div>
    );
  }

  const allEntries = Object.entries(props);
  const hasExplicitSections =
    Array.isArray(rawSections) && rawSections.length > 0;

  if (hasExplicitSections) {
    const assignedKeys = new Set<string>();
    const sections = rawSections
      .filter((sec) => isVisible(sec["x-visible-when"], value, defaults))
      .map((sec, idx) => {
        const secId = sec.id ?? `section-${idx}`;
        const explicitFields = Array.isArray(sec.fields) ? sec.fields : [];
        const matchedKeys =
          explicitFields.length > 0
            ? explicitFields.filter((k) => k in props)
            : allEntries
                .filter(
                  ([k, p]) =>
                    (p["x-section"] ?? p["x-group"]) === secId &&
                    !assignedKeys.has(k),
                )
                .map(([k]) => k);
        for (const k of matchedKeys) assignedKeys.add(k);

        const secTitle = sec.title_key
          ? t(sec.title_key, { defaultValue: sec.title ?? secId })
          : i18nPrefix && sec.id
            ? t(`${i18nPrefix}.sections.${sec.id}.title`, {
                defaultValue: sec.title ?? sec.id,
              })
            : (sec.title ?? secId);
        const secDesc = sec.description_key
          ? t(sec.description_key, { defaultValue: sec.description ?? "" }) ||
            undefined
          : i18nPrefix && sec.id
            ? t(`${i18nPrefix}.sections.${sec.id}.description`, {
                defaultValue: sec.description ?? "",
              }) || undefined
            : sec.description;

        return {
          id: secId,
          title: secTitle,
          description: secDesc,
          keys: matchedKeys,
          actions: sec["x-actions"] ?? sec.actions,
        };
      });

    const ungroupedKeys = allEntries
      .map(([k]) => k)
      .filter((k) => !assignedKeys.has(k));

    return (
      <div className="space-y-4">
        <div className="flex items-center justify-between gap-2">
          <div>
            {renderActionButtons(rootActions, onAction, runningActionId, t)}
          </div>
          <button
            type="button"
            onClick={() => setRawMode(true)}
            className="text-xs underline text-muted-foreground hover:text-foreground cursor-pointer"
          >
            {t("page.open_platform.plugins.use_json_editor")}
          </button>
        </div>

        {sections.map((sec) => {
          const visibleFields = sec.keys.filter((k) =>
            isVisible(props[k]?.["x-visible-when"], value, defaults),
          );
          if (
            visibleFields.length === 0 &&
            (!sec.actions || sec.actions.length === 0)
          ) {
            return null;
          }
          return (
            <section
              key={sec.id}
              className="rounded-lg border border-border bg-card p-4 space-y-3"
            >
              <div className="flex flex-wrap items-start justify-between gap-2">
                <div className="space-y-0.5">
                  <h4 className="text-sm font-semibold text-foreground">
                    {sec.title}
                  </h4>
                  {sec.description && (
                    <p className="text-xs text-muted-foreground">
                      {sec.description}
                    </p>
                  )}
                </div>
                {renderActionButtons(sec.actions, onAction, runningActionId, t)}
              </div>
              <div className="space-y-3">
                {visibleFields.map((key) =>
                  renderSchemaField(
                    key,
                    props[key],
                    value,
                    onChange,
                    required.has(key),
                    "",
                    configuredFields,
                    i18nPrefix,
                    t,
                    value,
                    defaults,
                    onAction,
                    runningActionId,
                  ),
                )}
              </div>
            </section>
          );
        })}

        {ungroupedKeys.length > 0 && (
          <section className="rounded-lg border border-border bg-card p-4 space-y-3">
            {ungroupedKeys
              .filter((k) =>
                isVisible(props[k]?.["x-visible-when"], value, defaults),
              )
              .map((key) =>
                renderSchemaField(
                  key,
                  props[key],
                  value,
                  onChange,
                  required.has(key),
                  "",
                  configuredFields,
                  i18nPrefix,
                  t,
                  value,
                  defaults,
                  onAction,
                  runningActionId,
                ),
              )}
          </section>
        )}
      </div>
    );
  }

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between gap-2">
        <div>
          {renderActionButtons(rootActions, onAction, runningActionId, t)}
        </div>
        <button
          type="button"
          onClick={() => setRawMode(true)}
          className="text-xs underline text-muted-foreground hover:text-foreground cursor-pointer"
        >
          {t("page.open_platform.plugins.use_json_editor")}
        </button>
      </div>
      <div className="space-y-3">
        {allEntries
          .filter(([, prop]) =>
            isVisible(prop["x-visible-when"], value, defaults),
          )
          .map(([key, prop]) =>
            renderSchemaField(
              key,
              prop,
              value,
              onChange,
              required.has(key),
              "",
              configuredFields,
              i18nPrefix,
              t,
              value,
              defaults,
              onAction,
              runningActionId,
            ),
          )}
      </div>
    </div>
  );
}

function renderSchemaField(
  key: string,
  prop: SchemaProperty,
  value: Record<string, unknown>,
  onChange: (next: Record<string, unknown>) => void,
  isReq: boolean,
  prefix = "",
  configuredFields?: Record<string, boolean>,
  i18nPrefix?: string,
  t?: (k: string, opts?: { defaultValue?: string }) => string,
  rootValue?: Record<string, unknown>,
  rootDefaults?: Record<string, unknown>,
  onAction?: (actionId: string) => void,
  runningActionId?: string | null,
) {
  const effectiveRoot = rootValue ?? value;
  const effectiveDefaults = rootDefaults ?? {};
  if (!isVisible(prop["x-visible-when"], effectiveRoot, effectiveDefaults)) {
    return null;
  }

  const fieldId = prefix ? `${prefix}.${key}` : key;
  const currentVal = value[key] ?? prop.default;
  const label =
    i18nPrefix && t
      ? t(`${i18nPrefix}.${fieldId}.title`, { defaultValue: prop.title ?? key })
      : (prop.title ?? key);
  const description =
    i18nPrefix && t
      ? t(`${i18nPrefix}.${fieldId}.description`, {
          defaultValue: prop.description ?? "",
        }) || undefined
      : prop.description;
  const fieldActions = prop["x-actions"];

  if (prop.type === "boolean") {
    return (
      <div key={fieldId} className="space-y-2">
        <div className="flex items-center justify-between rounded-md border p-2.5">
          <div className="space-y-0.5">
            <div className="text-xs font-medium">
              {label}
              {isReq && <span className="text-destructive ml-0.5">*</span>}
            </div>
            {description && (
              <p className="text-[11px] text-muted-foreground">{description}</p>
            )}
          </div>
          <Switch
            checked={Boolean(currentVal)}
            onCheckedChange={(checked) =>
              onChange({ ...value, [key]: checked })
            }
          />
        </div>
        {t && renderActionButtons(fieldActions, onAction, runningActionId, t)}
      </div>
    );
  }

  if (Array.isArray(prop.enum) && prop.enum.length > 0) {
    const EMPTY_SENTINEL = "__urmail_empty__";
    const toSelectValue = (raw: string) => (raw === "" ? EMPTY_SENTINEL : raw);
    const fromSelectValue = (sel: string) =>
      sel === EMPTY_SENTINEL ? "" : sel;
    const rawVal = String(currentVal ?? prop.enum[0]);
    return (
      <div key={fieldId} className="space-y-1">
        <label className="text-xs font-medium">
          {label}
          {isReq && <span className="text-destructive ml-0.5">*</span>}
        </label>
        <Select
          value={toSelectValue(rawVal)}
          onValueChange={(v) =>
            onChange({ ...value, [key]: fromSelectValue(v) })
          }
        >
          <SelectTrigger>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {prop.enum.map((opt) => (
              <SelectItem key={toSelectValue(opt)} value={toSelectValue(opt)}>
                {opt || "—"}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        {description && (
          <p className="text-[11px] text-muted-foreground">{description}</p>
        )}
        {t && renderActionButtons(fieldActions, onAction, runningActionId, t)}
      </div>
    );
  }

  if (prop.type === "array") {
    return (
      <div key={fieldId} className="space-y-1">
        <label htmlFor={fieldId} className="text-xs font-medium">
          {label}
          {isReq && <span className="text-destructive ml-0.5">*</span>}
        </label>
        <ArrayChipInput
          id={fieldId}
          value={currentVal}
          itemType={prop.items?.type}
          required={isReq}
          onChange={(arr) => onChange({ ...value, [key]: arr })}
        />
        {description && (
          <p className="text-[11px] text-muted-foreground">{description}</p>
        )}
        {t && renderActionButtons(fieldActions, onAction, runningActionId, t)}
      </div>
    );
  }

  if (
    prop.type === "object" &&
    prop.properties &&
    Object.keys(prop.properties).length > 0
  ) {
    const childValue =
      value[key] && typeof value[key] === "object" && !Array.isArray(value[key])
        ? (value[key] as Record<string, unknown>)
        : {};
    return (
      <div key={fieldId} className="space-y-2.5 rounded-md border p-3">
        <div className="flex flex-wrap items-start justify-between gap-2">
          <div className="space-y-0.5">
            <div className="text-xs font-medium">{label}</div>
            {description && (
              <p className="text-[11px] text-muted-foreground">{description}</p>
            )}
          </div>
          {t &&
            renderActionButtons(fieldActions, onAction, runningActionId, t)}
        </div>
        <div className="space-y-2.5">
          {Object.entries(prop.properties).map(([childKey, childProp]) =>
            renderSchemaField(
              childKey,
              childProp,
              childValue,
              (nextChild) => onChange({ ...value, [key]: nextChild }),
              false,
              fieldId,
              configuredFields,
              i18nPrefix,
              t,
              effectiveRoot,
              effectiveDefaults,
              onAction,
              runningActionId,
            ),
          )}
        </div>
      </div>
    );
  }

  const isNumeric = prop.type === "number" || prop.type === "integer";
  const isSecret = isSecretKey(key, prop.format);

  if (isSecret) {
    return (
      <div key={fieldId} className="space-y-1.5">
        <SecretFieldInput
          id={fieldId}
          label={label}
          description={description}
          value={currentVal}
          required={isReq}
          configured={configuredFields?.[fieldId]}
          onChange={(next) => onChange({ ...value, [key]: next })}
        />
        {t && renderActionButtons(fieldActions, onAction, runningActionId, t)}
      </div>
    );
  }

  return (
    <div key={fieldId} className="space-y-1">
      <label htmlFor={fieldId} className="text-xs font-medium">
        {label}
        {isReq && <span className="text-destructive ml-0.5">*</span>}
      </label>
      <Input
        id={fieldId}
        type={isNumeric ? "number" : "text"}
        value={currentVal === undefined ? "" : String(currentVal)}
        onChange={(e) => {
          const v = e.target.value;
          onChange({
            ...value,
            [key]: isNumeric ? (v === "" ? undefined : Number(v)) : v,
          });
        }}
        required={isReq}
      />
      {description && (
        <p className="text-[11px] text-muted-foreground">{description}</p>
      )}
      {t && renderActionButtons(fieldActions, onAction, runningActionId, t)}
    </div>
  );
}
