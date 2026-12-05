import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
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
}

interface JsonSchemaFormProps {
  schema?: Record<string, unknown>;
  value: Record<string, unknown>;
  onChange: (next: Record<string, unknown>) => void;
}

export function JsonSchemaForm({
  schema,
  value,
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
              if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
                setRawError(null);
                onChange(parsed);
              } else {
                setRawError(t("page.open_platform.plugins.invalid_json_object"));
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
      {Object.entries(props).map(([key, prop]) => {
        const currentVal = value[key] ?? prop.default;
        const label = prop.title ?? key;
        const isReq = required.has(key);

        if (prop.type === "boolean") {
          return (
            <div
              key={key}
              className="flex items-center justify-between rounded-md border p-2.5"
            >
              <div className="space-y-0.5">
                <div className="text-xs font-medium">
                  {label}
                  {isReq && <span className="text-destructive ml-0.5">*</span>}
                </div>
                {prop.description && (
                  <p className="text-[11px] text-muted-foreground">
                    {prop.description}
                  </p>
                )}
              </div>
              <Switch
                checked={Boolean(currentVal)}
                onCheckedChange={(checked) =>
                  onChange({ ...value, [key]: checked })
                }
              />
            </div>
          );
        }

        if (Array.isArray(prop.enum) && prop.enum.length > 0) {
          return (
            <div key={key} className="space-y-1">
              <label className="text-xs font-medium">
                {label}
                {isReq && <span className="text-destructive ml-0.5">*</span>}
              </label>
              <Select
                value={String(currentVal ?? prop.enum[0])}
                onValueChange={(v) => onChange({ ...value, [key]: v })}
              >
                <SelectTrigger>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {prop.enum.map((opt) => (
                    <SelectItem key={opt} value={opt}>
                      {opt}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              {prop.description && (
                <p className="text-[11px] text-muted-foreground">
                  {prop.description}
                </p>
              )}
            </div>
          );
        }

        const isNumeric = prop.type === "number" || prop.type === "integer";
        const isSecret =
          prop.format === "password" ||
          key.toLowerCase().includes("secret") ||
          key.toLowerCase().includes("token");

        return (
          <div key={key} className="space-y-1">
            <label className="text-xs font-medium">
              {label}
              {isReq && <span className="text-destructive ml-0.5">*</span>}
            </label>
            <Input
              type={isSecret ? "password" : isNumeric ? "number" : "text"}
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
            {prop.description && (
              <p className="text-[11px] text-muted-foreground">
                {prop.description}
              </p>
            )}
          </div>
        );
      })}
    </div>
  );
}
