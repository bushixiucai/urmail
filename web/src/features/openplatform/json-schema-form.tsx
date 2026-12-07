import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";

interface SchemaProperty {
  type?: string;
  title?: string;
  description?: string;
  default?: unknown;
  enum?: string[];
  format?: string;
  items?: SchemaProperty;
  properties?: Record<string, SchemaProperty>;
}

function formatArrayValue(raw: unknown): string {
  if (Array.isArray(raw)) {
    return raw.map((item) => String(item)).join(", ");
  }
  if (typeof raw === "string") {
    return raw;
  }
  return "";
}

function parseArrayInput(text: string, itemType?: string): unknown[] {
  const parts = text
    .split(/[,\s]+/)
    .map((s) => s.trim())
    .filter((s) => s.length > 0);
  if (itemType === "integer") {
    const out: number[] = [];
    for (const part of parts) {
      if (/^-?\d+$/.test(part)) {
        const n = Number.parseInt(part, 10);
        if (Number.isSafeInteger(n)) out.push(n);
      }
    }
    return out;
  }
  if (itemType === "number") {
    const out: number[] = [];
    for (const part of parts) {
      const n = Number(part);
      if (Number.isFinite(n)) out.push(n);
    }
    return out;
  }
  return text
    .split(",")
    .map((s) => s.trim())
    .filter((s) => s.length > 0);
}

interface ArrayFieldInputProps {
  id?: string;
  value: unknown;
  itemType?: string;
  required?: boolean;
  onChange: (next: unknown[]) => void;
}

function ArrayFieldInput({
  id,
  value,
  itemType,
  required,
  onChange,
}: ArrayFieldInputProps) {
  const [text, setText] = useState(() => formatArrayValue(value));
  const serialized = formatArrayValue(value);

  useEffect(() => {
    setText((prev) => {
      const prevParsed = JSON.stringify(parseArrayInput(prev, itemType));
      const nextParsed = JSON.stringify(
        Array.isArray(value) ? value : parseArrayInput(serialized, itemType),
      );
      return prevParsed === nextParsed ? prev : serialized;
    });
  }, [serialized, itemType, value]);

  return (
    <Input
      id={id}
      type="text"
      value={text}
      placeholder={
        itemType === "integer" || itemType === "number"
          ? "123456, -100123456"
          : "item1, item2"
      }
      onChange={(e) => {
        const nextText = e.target.value;
        setText(nextText);
        onChange(parseArrayInput(nextText, itemType));
      }}
      required={required}
    />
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
}

export function JsonSchemaForm({
  schema,
  value,
  configuredFields,
  i18nPrefix,
  onChange,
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

  return (
    <div className="space-y-3">
      <div className="flex justify-end">
        <button
          type="button"
          onClick={() => setRawMode(true)}
          className="text-xs underline text-muted-foreground hover:text-foreground cursor-pointer"
        >
          {t("page.open_platform.plugins.use_json_editor")}
        </button>
      </div>
      {Object.entries(props).map(([key, prop]) =>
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
        ),
      )}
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
) {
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

  if (prop.type === "boolean") {
    return (
      <div
        key={fieldId}
        className="flex items-center justify-between rounded-md border p-2.5"
      >
        <div className="space-y-0.5">
          <div className="text-xs font-medium">
            {label}
            {isReq && <span className="text-destructive ml-0.5">*</span>}
          </div>
          {description && (
            <p className="text-[11px] text-muted-foreground">
              {description}
            </p>
          )}
        </div>
        <Switch
          checked={Boolean(currentVal)}
          onCheckedChange={(checked) => onChange({ ...value, [key]: checked })}
        />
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
          <p className="text-[11px] text-muted-foreground">
            {description}
          </p>
        )}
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
        <ArrayFieldInput
          id={fieldId}
          value={currentVal}
          itemType={prop.items?.type}
          required={isReq}
          onChange={(arr) => onChange({ ...value, [key]: arr })}
        />
        {description && (
          <p className="text-[11px] text-muted-foreground">
            {description}
          </p>
        )}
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
        <div className="space-y-0.5">
          <div className="text-xs font-medium">{label}</div>
          {description && (
            <p className="text-[11px] text-muted-foreground">
              {description}
            </p>
          )}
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
            ),
          )}
        </div>
      </div>
    );
  }

  const isNumeric = prop.type === "number" || prop.type === "integer";
  const isSecret =
    prop.format === "password" ||
    key.toLowerCase().includes("secret") ||
    key.toLowerCase().includes("token");

  if (isSecret) {
    return (
      <SecretFieldInput
        key={fieldId}
        id={fieldId}
        label={label}
        description={description}
        value={currentVal}
        required={isReq}
        configured={configuredFields?.[fieldId]}
        onChange={(next) => onChange({ ...value, [key]: next })}
      />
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
    </div>
  );
}
