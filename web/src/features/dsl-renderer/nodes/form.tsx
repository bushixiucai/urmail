import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type FormEvent,
} from "react";
import { useTranslation } from "react-i18next";
import type { FormNode } from "@urmail/dsl";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { toText } from "../eval";
import { useRunActions, useRuntime, useText } from "../runtime";
import type { NodeProps } from "./shared";

type Field = FormNode["fields"][number];
type RawValues = Record<string, unknown>;

const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
const MAX_TEXT = 20000;

const INPUT_CLASS =
  "flex h-9 w-full rounded-md border border-input bg-background px-3 py-1 text-sm shadow-sm transition-colors placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50 aria-[invalid=true]:border-[var(--um-danger-border)]";

function pad(n: number): string {
  return String(n).padStart(2, "0");
}

/** ISO instant -> `YYYY-MM-DDTHH:mm` for `datetime-local`. */
function toLocalInput(value: unknown): string {
  if (typeof value !== "string" || !value) return "";
  if (/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/.test(value)) return value;
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return "";
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function optionKey(i: number): string {
  return String(i);
}

function initialValue(field: Field, fallback: unknown): unknown {
  switch (field.type) {
    case "checkbox":
      return fallback === true;
    case "multiselect":
      return Array.isArray(fallback) ? fallback : [];
    case "select": {
      const i = (field.options ?? []).findIndex((o) => o.value === fallback);
      return i >= 0 ? optionKey(i) : "";
    }
    case "datetime":
      return toLocalInput(fallback);
    case "number":
      return typeof fallback === "number" ? String(fallback) : toText(fallback);
    default:
      return toText(fallback);
  }
}

export function FormView({ node, path }: NodeProps<FormNode>) {
  const { t } = useTranslation();
  const rt = useRuntime();
  const text = useText();
  const run = useRunActions();
  const baseId = useId();
  const fields = useMemo(
    () => (Array.isArray(node.fields) ? node.fields : []),
    [node.fields],
  );
  const [raw, setRaw] = useState<RawValues>(() => {
    const init: RawValues = {};
    for (const f of fields) {
      init[f.name] = initialValue(f, rt.resolve(f.default));
    }
    return init;
  });
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [pending, setPending] = useState(false);
  const rawRef = useRef(raw);
  rawRef.current = raw;

  const validateAll = useCallback((): Record<string, string> => {
    const out: Record<string, string> = {};
    for (const f of fields) {
      const v = rawRef.current[f.name];
      const required = f.required === true;
      const empty =
        f.type === "checkbox"
          ? v !== true
          : f.type === "multiselect"
            ? !Array.isArray(v) || v.length === 0
            : typeof v !== "string" || v.trim() === "";
      if (empty) {
        if (required) out[f.name] = t("dsl.form.required");
        continue;
      }
      if (f.type === "number") {
        const n = Number(v);
        if (!Number.isFinite(n)) out[f.name] = t("dsl.form.invalid_number");
        else if (typeof f.min === "number" && n < f.min)
          out[f.name] = t("dsl.form.min", { min: f.min });
        else if (typeof f.max === "number" && n > f.max)
          out[f.name] = t("dsl.form.max", { max: f.max });
      } else if (
        f.type === "text" ||
        f.type === "textarea" ||
        f.type === "markdown" ||
        f.type === "mail_ref"
      ) {
        const len = String(v).length;
        if (len > MAX_TEXT) out[f.name] = t("dsl.form.too_long");
        else if (typeof f.min === "number" && len < f.min)
          out[f.name] = t("dsl.form.min_length", { min: f.min });
        else if (typeof f.max === "number" && len > f.max)
          out[f.name] = t("dsl.form.max_length", { max: f.max });
      } else if (f.type === "member" || f.type === "contact") {
        if (!EMAIL.test(String(v).trim()))
          out[f.name] = t("dsl.form.invalid_email");
      } else if (f.type === "date") {
        if (!/^\d{4}-\d{2}-\d{2}$/.test(String(v)))
          out[f.name] = t("dsl.form.invalid_date");
      } else if (f.type === "datetime") {
        if (Number.isNaN(new Date(String(v)).getTime()))
          out[f.name] = t("dsl.form.invalid_date");
      } else if (f.type === "select") {
        if (!(f.options ?? [])[Number(v)])
          out[f.name] = t("dsl.form.invalid_option");
      }
    }
    return out;
  }, [fields, t]);

  const collect = useCallback((): Record<string, unknown> => {
    const out: Record<string, unknown> = {};
    for (const f of fields) {
      const v = rawRef.current[f.name];
      switch (f.type) {
        case "checkbox":
          out[f.name] = v === true;
          break;
        case "multiselect":
          out[f.name] = Array.isArray(v) ? v : [];
          break;
        case "select": {
          const opt = (f.options ?? [])[Number(v)];
          out[f.name] = v === "" || !opt ? null : opt.value;
          break;
        }
        case "number":
          out[f.name] =
            typeof v === "string" && v.trim() !== "" ? Number(v) : null;
          break;
        case "datetime": {
          const d = typeof v === "string" && v ? new Date(v) : null;
          out[f.name] =
            d && !Number.isNaN(d.getTime()) ? d.toISOString() : null;
          break;
        }
        default:
          out[f.name] = typeof v === "string" && v !== "" ? v : null;
      }
    }
    return out;
  }, [fields]);

  const { registerForm } = rt;
  useEffect(
    () =>
      registerForm(node.id, {
        validate: () => {
          const next = validateAll();
          setErrors(next);
          return Object.keys(next).length === 0;
        },
        values: collect,
      }),
    [registerForm, node.id, validateAll, collect],
  );

  const set = (name: string, value: unknown) => {
    setRaw((prev) => ({ ...prev, [name]: value }));
    setErrors((prev) => {
      if (!(name in prev)) return prev;
      const next = { ...prev };
      delete next[name];
      return next;
    });
  };

  const onSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (pending) return;
    const next = validateAll();
    setErrors(next);
    if (Object.keys(next).length > 0) return;
    setPending(true);
    try {
      await run(node.on_submit, `${path}/on_submit`, { input: collect() });
    } finally {
      setPending(false);
    }
  };

  return (
    <form
      data-dsl="form"
      noValidate
      onSubmit={(e) => void onSubmit(e)}
      className="space-y-4"
    >
      {fields.map((f) => {
        const id = `${baseId}-${f.name}`;
        const err = errors[f.name];
        const common = {
          id,
          name: f.name,
          disabled: pending,
          readOnly: f.readonly === true,
          "aria-invalid": err ? true : undefined,
          "aria-describedby": err ? `${id}-err` : undefined,
          "aria-required": f.required === true ? true : undefined,
        } as const;
        const placeholder = text(f.placeholder) || undefined;
        const value = raw[f.name];
        return (
          <div key={f.name} className="space-y-1.5" data-field={f.name}>
            <label htmlFor={id} className="text-sm font-medium">
              {text(f.label)}
              {f.required === true && (
                <span
                  aria-hidden="true"
                  className="ml-0.5 text-[var(--um-danger-text)]"
                >
                  *
                </span>
              )}
            </label>
            {f.type === "textarea" || f.type === "markdown" ? (
              <textarea
                {...common}
                rows={f.type === "markdown" ? 6 : 3}
                placeholder={placeholder}
                value={String(value ?? "")}
                onChange={(e) => set(f.name, e.target.value)}
                className={cn(INPUT_CLASS, "h-auto min-h-[80px] py-2")}
              />
            ) : f.type === "select" ? (
              <select
                {...common}
                disabled={pending || f.readonly === true}
                value={String(value ?? "")}
                onChange={(e) => set(f.name, e.target.value)}
                className={INPUT_CLASS}
              >
                <option value="">{placeholder ?? t("dsl.form.choose")}</option>
                {(f.options ?? []).map((o, i) => (
                  <option key={i} value={optionKey(i)}>
                    {text(o.label)}
                  </option>
                ))}
              </select>
            ) : f.type === "multiselect" ? (
              <fieldset
                aria-labelledby={`${id}-legend`}
                aria-invalid={err ? true : undefined}
                aria-describedby={err ? `${id}-err` : undefined}
                className="flex flex-wrap gap-x-4 gap-y-1"
                id={id}
              >
                <legend id={`${id}-legend`} className="sr-only">
                  {text(f.label)}
                </legend>
                {(f.options ?? []).map((o, i) => {
                  const list = Array.isArray(value) ? value : [];
                  const checked = list.some((x) => x === o.value);
                  return (
                    <label
                      key={i}
                      className="inline-flex items-center gap-1.5 text-sm"
                    >
                      <input
                        type="checkbox"
                        checked={checked}
                        disabled={pending || f.readonly === true}
                        onChange={() =>
                          set(
                            f.name,
                            checked
                              ? list.filter((x) => x !== o.value)
                              : [...list, o.value],
                          )
                        }
                      />
                      {text(o.label)}
                    </label>
                  );
                })}
              </fieldset>
            ) : f.type === "checkbox" ? (
              <div>
                <input
                  {...common}
                  type="checkbox"
                  checked={value === true}
                  disabled={pending || f.readonly === true}
                  onChange={(e) => set(f.name, e.target.checked)}
                />
              </div>
            ) : (
              <input
                {...common}
                type={
                  f.type === "number"
                    ? "number"
                    : f.type === "date"
                      ? "date"
                      : f.type === "datetime"
                        ? "datetime-local"
                        : f.type === "member" || f.type === "contact"
                          ? "email"
                          : "text"
                }
                step={f.type === "number" ? "any" : undefined}
                min={
                  f.type === "number" && typeof f.min === "number"
                    ? f.min
                    : undefined
                }
                max={
                  f.type === "number" && typeof f.max === "number"
                    ? f.max
                    : undefined
                }
                autoComplete="off"
                placeholder={placeholder}
                data-field-type={f.type}
                value={String(value ?? "")}
                onChange={(e) => set(f.name, e.target.value)}
                className={INPUT_CLASS}
              />
            )}
            {err && (
              <p
                id={`${id}-err`}
                role="alert"
                className="text-xs text-[var(--um-danger-text)]"
              >
                {err}
              </p>
            )}
          </div>
        );
      })}
      <Button
        type="submit"
        disabled={pending}
        data-testid={`dsl-form-submit-${node.id}`}
      >
        {text(node.submit_label) || t("dsl.form.submit")}
      </Button>
    </form>
  );
}
