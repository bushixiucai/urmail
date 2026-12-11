import { useCallback, useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Check,
  Copy,
  ExternalLink,
  Loader2,
  RefreshCw,
  ShieldAlert,
  Unlink,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";
import { vellumCard } from "../components/vellum";
import { Switch } from "@/components/ui/switch";
import { toast } from "@/components/ui/toast";
import { mailboxRequest } from "@/features/webmail/mailbox-api";
import {
  extractPluginConsentRequired,
  PluginConsentDialog,
  type PluginConsentRequest,
} from "@/features/workspace/apps/plugin-consent-dialog";

const dangerSoft =
  "border border-[var(--um-danger-border)] bg-[var(--um-danger-fill-soft)] text-[var(--um-danger-text)] hover:bg-[var(--um-danger-fill)] hover:text-[var(--um-danger-text)]";

export interface VisibleWhenRule {
  field: string;
  equals?: unknown;
  notEquals?: unknown;
  truthy?: boolean;
}

export interface SchemaActionDef {
  id: string;
  label?: string;
  label_key?: string;
  rpc_path?: string;
  path?: string;
  method?: "GET" | "POST" | "PUT" | "PATCH" | "DELETE";
  body?: Record<string, unknown>;
  variant?: "default" | "secondary" | "outline" | "destructive" | "ghost";
  refresh?: boolean;
}

export interface SchemaSectionDef {
  id?: string;
  title?: string;
  title_key?: string;
  description?: string;
  description_key?: string;
  fields?: string[];
  actions?: SchemaActionDef[];
  "x-actions"?: SchemaActionDef[];
  "x-visible-when"?: VisibleWhenRule | VisibleWhenRule[];
}

interface SchemaPropertyDef {
  type?: string;
  title?: string;
  title_key?: string;
  description?: string;
  description_key?: string;
  placeholder?: string;
  placeholder_key?: string;
  default?: unknown;
  enum?: string[];
  "x-enum-labels"?: Record<string, string>;
  "x-enum-label-keys"?: Record<string, string>;
  format?: string;
  readOnly?: boolean;
  "x-visible-when"?: VisibleWhenRule | VisibleWhenRule[];
  "x-actions"?: SchemaActionDef[];
  "x-section"?: string;
  "x-group"?: string;
}

export interface PluginSchemaSettingsProps {
  pluginId: string;
  pluginName?: string;
  schema: Record<string, unknown>;
  onAction?: (type: string, payload?: unknown) => void | Promise<void>;
}

interface ActionResultState {
  actionId: string;
  code?: string;
  url?: string;
  message?: string;
}

interface PluginStatusLinkItem {
  id?: string | number;
  external_subject?: string;
  username?: string;
  external_username?: string;
  label?: string;
  name?: string;
  display_name?: string;
}

interface PluginStatusPayload {
  configured?: boolean;
  active?: boolean;
  /** Generic status subtitle supplied by the plugin (e.g. the connected account label). */
  display_name?: string;
  links?: PluginStatusLinkItem[];
  data?: {
    configured?: boolean;
    active?: boolean;
    display_name?: string;
    links?: PluginStatusLinkItem[];
  };
}

function dispatchPluginStateChanged(pluginId: string): void {
  if (typeof window === "undefined") return;
  window.dispatchEvent(
    new CustomEvent("urmail:plugin-state-changed", {
      detail: { pluginId },
    }),
  );
}

function normalizeRpcPath(
  rawPath: string | undefined,
  fallback: string,
): string {
  const chosen = (rawPath ?? "").trim() || fallback;
  const withoutLeading = chosen.replace(/^\/+/, "");
  return withoutLeading ? `/${withoutLeading}` : "";
}

function resolveEndpointConfig(schema: Record<string, unknown>): {
  getPath: string;
  savePath: string;
  saveMethod: "PATCH" | "POST" | "PUT";
} {
  const rawEndpoint = schema["x-endpoint"];
  const rawMethod =
    typeof schema["x-method"] === "string"
      ? schema["x-method"].trim().toUpperCase()
      : "PATCH";
  const saveMethod: "PATCH" | "POST" | "PUT" =
    rawMethod === "POST" || rawMethod === "PUT" ? rawMethod : "PATCH";

  if (typeof rawEndpoint === "string") {
    const normalized = normalizeRpcPath(rawEndpoint, "/settings");
    return {
      getPath: normalized,
      savePath: normalized,
      saveMethod,
    };
  }
  if (rawEndpoint && typeof rawEndpoint === "object") {
    const rec = rawEndpoint as Record<string, unknown>;
    const getPath = normalizeRpcPath(
      typeof rec.get === "string" ? rec.get : undefined,
      "/settings",
    );
    const savePath = normalizeRpcPath(
      typeof rec.save === "string"
        ? rec.save
        : typeof rec.patch === "string"
          ? rec.patch
          : undefined,
      getPath,
    );
    const objMethod =
      typeof rec.method === "string" ? rec.method.trim().toUpperCase() : "";
    const resolvedMethod: "PATCH" | "POST" | "PUT" =
      objMethod === "POST" || objMethod === "PUT" || objMethod === "PATCH"
        ? objMethod
        : saveMethod;
    return {
      getPath,
      savePath,
      saveMethod: resolvedMethod,
    };
  }

  return {
    getPath: "/settings",
    savePath: "/settings",
    saveMethod,
  };
}

function extractSchemaDefaults(
  props: Record<string, SchemaPropertyDef> | null,
): Record<string, unknown> {
  if (!props) return {};
  const out: Record<string, unknown> = {};
  for (const [k, prop] of Object.entries(props)) {
    if (prop.default !== undefined) {
      out[k] = prop.default;
    }
  }
  return out;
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

function evaluateVisibleRule(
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

function isFieldVisible(
  ruleOrRules: VisibleWhenRule | VisibleWhenRule[] | undefined,
  rootValue: Record<string, unknown>,
  defaults: Record<string, unknown>,
): boolean {
  if (!ruleOrRules) return true;
  if (Array.isArray(ruleOrRules)) {
    return ruleOrRules.every((r) =>
      evaluateVisibleRule(r, rootValue, defaults),
    );
  }
  return evaluateVisibleRule(ruleOrRules, rootValue, defaults);
}

function isSecretField(key: string, format?: string): boolean {
  if (format === "password") return true;
  return /(secret|token|password|api_key)/i.test(key);
}

function unwrapSettingsPayload(
  raw: unknown,
  props: Record<string, SchemaPropertyDef> | null,
): Record<string, unknown> {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
    return {};
  }
  const obj = raw as Record<string, unknown>;
  if (
    obj.settings &&
    typeof obj.settings === "object" &&
    !Array.isArray(obj.settings) &&
    !(props && "settings" in props)
  ) {
    return obj.settings as Record<string, unknown>;
  }
  if (
    obj.data &&
    typeof obj.data === "object" &&
    !Array.isArray(obj.data) &&
    !(props && "data" in props)
  ) {
    return obj.data as Record<string, unknown>;
  }
  return obj;
}

function openExternalSafe(
  url: string,
  onAction?: (type: string, payload?: unknown) => void | Promise<void>,
): void {
  if (onAction) {
    void onAction("open_url", { url });
    return;
  }
  try {
    const parsed = new URL(url, window.location.origin);
    if (
      parsed.protocol === "https:" ||
      (parsed.protocol === "http:" && parsed.origin === window.location.origin)
    ) {
      window.open(parsed.toString(), "_blank", "noopener,noreferrer");
    }
  } catch {
    // Ignore malformed URLs.
  }
}

export function PluginSchemaSettings({
  pluginId,
  pluginName,
  schema,
  onAction,
}: PluginSchemaSettingsProps) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();

  const props = useMemo(
    () =>
      (schema.properties as Record<string, SchemaPropertyDef> | undefined) ??
      null,
    [schema],
  );
  const requiredSet = useMemo(
    () =>
      new Set<string>(
        Array.isArray(schema.required) ? (schema.required as string[]) : [],
      ),
    [schema],
  );
  const defaults = useMemo(() => extractSchemaDefaults(props), [props]);
  const endpointConfig = useMemo(() => resolveEndpointConfig(schema), [schema]);
  const statusPath = useMemo(() => {
    const raw =
      typeof schema["x-status-endpoint"] === "string"
        ? schema["x-status-endpoint"].trim()
        : "";
    return raw ? normalizeRpcPath(raw, "/status") : "";
  }, [schema]);

  const [formValues, setFormValues] = useState<Record<string, unknown>>(() => ({
    ...defaults,
  }));
  const [dirty, setDirty] = useState(false);
  const [consentRequest, setConsentRequest] =
    useState<PluginConsentRequest | null>(null);
  const [actionResult, setActionResult] = useState<ActionResultState | null>(
    null,
  );
  const [copiedCode, setCopiedCode] = useState(false);
  const [runningActionId, setRunningActionId] = useState<string | null>(null);
  const [unlinkingId, setUnlinkingId] = useState<string | null>(null);
  const [confirmActionId, setConfirmActionId] = useState<string | null>(null);
  const [confirmUnlinkId, setConfirmUnlinkId] = useState<string | null>(null);

  const queryKey = useMemo(
    () => [
      "workspace",
      "plugin-schema-settings",
      pluginId,
      endpointConfig.getPath,
    ],
    [pluginId, endpointConfig.getPath],
  );
  const statusQueryKey = useMemo(
    () => ["workspace", "plugin-schema-status", pluginId, statusPath],
    [pluginId, statusPath],
  );

  const settingsQuery = useQuery({
    queryKey,
    queryFn: async () => {
      const rpcUrl = `/api/v1/mailbox/plugins/${encodeURIComponent(pluginId)}/rpc${endpointConfig.getPath}`;
      try {
        const res = await mailboxRequest<unknown>(rpcUrl, { method: "GET" });
        return unwrapSettingsPayload(res, props);
      } catch (err) {
        const consent = extractPluginConsentRequired(err, {
          pluginId,
          pluginName,
        });
        if (consent) {
          setConsentRequest(consent);
        }
        throw err;
      }
    },
    retry: false,
  });

  const statusQuery = useQuery({
    queryKey: statusQueryKey,
    enabled: Boolean(statusPath),
    queryFn: async () => {
      const rpcUrl = `/api/v1/mailbox/plugins/${encodeURIComponent(pluginId)}/rpc${statusPath}`;
      const res = await mailboxRequest<PluginStatusPayload>(rpcUrl, {
        method: "GET",
      });
      if (
        res &&
        typeof res === "object" &&
        res.data &&
        typeof res.data === "object" &&
        res.configured === undefined &&
        res.links === undefined
      ) {
        return res.data;
      }
      return res ?? {};
    },
    retry: false,
  });

  const invalidateSettingsAndStatus = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey });
    if (statusPath) {
      void queryClient.invalidateQueries({ queryKey: statusQueryKey });
    }
  }, [queryClient, queryKey, statusPath, statusQueryKey]);

  useEffect(() => {
    if (settingsQuery.data) {
      setFormValues({
        ...defaults,
        ...settingsQuery.data,
      });
      setDirty(false);
    }
  }, [settingsQuery.data, defaults]);

  const saveMutation = useMutation({
    mutationFn: async (values: Record<string, unknown>) => {
      const rpcUrl = `/api/v1/mailbox/plugins/${encodeURIComponent(pluginId)}/rpc${endpointConfig.savePath}`;
      return mailboxRequest<unknown>(rpcUrl, {
        method: endpointConfig.saveMethod,
        body: values,
      });
    },
    onSuccess: (res) => {
      const unwrapped = unwrapSettingsPayload(res, props);
      if (Object.keys(unwrapped).length > 0) {
        setFormValues({
          ...defaults,
          ...unwrapped,
        });
      }
      setDirty(false);
      invalidateSettingsAndStatus();
      dispatchPluginStateChanged(pluginId);
      toast.success(
        t("workspace.settings.plugin_saved", {
          defaultValue: "Settings saved",
        }),
      );
    },
    onError: (err) => {
      const consent = extractPluginConsentRequired(err, {
        pluginId,
        pluginName,
      });
      if (consent) {
        setConsentRequest(consent);
        return;
      }
      toast.error(
        t("workspace.settings.plugin_save_error", {
          defaultValue: "Failed to save settings",
        }),
      );
    },
  });

  const executeAction = useCallback(
    async (action: SchemaActionDef) => {
      const actionPath = normalizeRpcPath(
        action.rpc_path ?? action.path,
        `/actions/${encodeURIComponent(action.id)}`,
      );
      const actionMethod = action.method ?? "POST";
      const rpcUrl = `/api/v1/mailbox/plugins/${encodeURIComponent(pluginId)}/rpc${actionPath}`;
      setRunningActionId(action.id);
      setCopiedCode(false);
      try {
        const res = await mailboxRequest<Record<string, unknown> | undefined>(
          rpcUrl,
          {
            method: actionMethod,
            body:
              actionMethod === "GET" ? undefined : (action.body ?? formValues),
          },
        );
        const payload = res && typeof res === "object" ? res : {};
        const openUrl =
          typeof payload.open_url === "string"
            ? payload.open_url.trim()
            : typeof payload.url === "string"
              ? payload.url.trim()
              : "";
        const copyCode =
          typeof payload.link_code === "string"
            ? payload.link_code
            : typeof payload.code === "string"
              ? payload.code
              : typeof payload.bind_code === "string"
                ? payload.bind_code
                : typeof payload.token === "string"
                  ? payload.token
                  : typeof payload.command === "string"
                    ? payload.command
                    : undefined;
        const msg =
          typeof payload.message_key === "string"
            ? String(
                t(payload.message_key, { defaultValue: payload.message_key }),
              )
            : typeof payload.message === "string"
              ? payload.message
              : undefined;

        if (openUrl) {
          openExternalSafe(openUrl, onAction);
        }

        if (copyCode || openUrl || msg) {
          setActionResult({
            actionId: action.id,
            code: copyCode,
            url: openUrl || undefined,
            message: msg,
          });
        }

        if (msg) {
          toast.success(msg);
        } else if (!copyCode && !openUrl) {
          toast.success(
            t("workspace.settings.plugin_action_success", {
              defaultValue: "Action completed",
            }),
          );
        }

        invalidateSettingsAndStatus();
        dispatchPluginStateChanged(pluginId);
      } catch (err) {
        const consent = extractPluginConsentRequired(err, {
          pluginId,
          pluginName,
        });
        if (consent) {
          setConsentRequest(consent);
          return;
        }
        toast.error(
          t("workspace.settings.plugin_action_error", {
            defaultValue: "Action failed",
          }),
        );
      } finally {
        setRunningActionId(null);
      }
    },
    [
      formValues,
      invalidateSettingsAndStatus,
      onAction,
      pluginId,
      pluginName,
      t,
    ],
  );

  const handleUnlink = useCallback(
    async (linkId: string) => {
      setUnlinkingId(linkId);
      try {
        await mailboxRequest<unknown>(
          `/api/v1/mailbox/plugins/${encodeURIComponent(pluginId)}/rpc/links/${encodeURIComponent(linkId)}`,
          { method: "DELETE" },
        );
        invalidateSettingsAndStatus();
        dispatchPluginStateChanged(pluginId);
        toast.success(
          t("workspace.settings.plugin_unlinked", {
            defaultValue: "Account unlinked",
          }),
        );
      } catch {
        toast.error(
          t("workspace.settings.plugin_unlink_error", {
            defaultValue: "Failed to unlink account",
          }),
        );
      } finally {
        setUnlinkingId(null);
      }
    },
    [invalidateSettingsAndStatus, pluginId, t],
  );

  const handleCopyCode = async (code: string) => {
    try {
      await navigator.clipboard.writeText(code);
      setCopiedCode(true);
      toast.success(
        t("workspace.settings.plugin_copied", {
          defaultValue: "Copied to clipboard",
        }),
      );
    } catch {
      toast.error(
        t("workspace.settings.plugin_copy_failed", {
          defaultValue: "Failed to copy",
        }),
      );
    }
  };

  const renderActionButtons = (actions?: SchemaActionDef[]) => {
    if (!actions || actions.length === 0) return null;
    return (
      <div className="flex flex-wrap items-center gap-2">
        {actions.map((action) => {
          const isRunning = runningActionId === action.id;
          const label = action.label_key
            ? t(action.label_key, { defaultValue: action.label ?? action.id })
            : (action.label ?? action.id);
          if (
            action.variant === "destructive" &&
            confirmActionId === action.id
          ) {
            return (
              <div key={action.id} className="inline-flex items-center gap-1.5">
                <Button
                  type="button"
                  size="sm"
                  variant="destructive"
                  className={dangerSoft}
                  disabled={isRunning || saveMutation.isPending}
                  onClick={() => {
                    setConfirmActionId(null);
                    void executeAction(action);
                  }}
                  data-testid={`plugin-schema-action-confirm-${action.id}`}
                >
                  {isRunning && (
                    <Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" />
                  )}
                  {t("workspace.settings.plugin_action_confirm", {
                    label,
                    defaultValue: `Confirm ${label}`,
                  })}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={isRunning}
                  onClick={() => setConfirmActionId(null)}
                  data-testid={`plugin-schema-action-cancel-${action.id}`}
                >
                  {t("common.cancel", { defaultValue: "Cancel" })}
                </Button>
              </div>
            );
          }
          return (
            <Button
              key={action.id}
              type="button"
              size="sm"
              variant={action.variant ?? "outline"}
              className={
                action.variant === "destructive" ? dangerSoft : undefined
              }
              disabled={isRunning || saveMutation.isPending}
              onClick={() => {
                if (action.variant === "destructive") {
                  setConfirmActionId(action.id);
                } else {
                  void executeAction(action);
                }
              }}
              data-testid={`plugin-schema-action-${action.id}`}
            >
              {isRunning && (
                <Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" />
              )}
              {label}
            </Button>
          );
        })}
      </div>
    );
  };

  const renderField = (key: string, prop: SchemaPropertyDef) => {
    if (!isFieldVisible(prop["x-visible-when"], formValues, defaults)) {
      return null;
    }
    const isReq = requiredSet.has(key);
    const currentVal = formValues[key] ?? prop.default;
    const fieldLabel = prop.title_key
      ? t(prop.title_key, { defaultValue: prop.title ?? key })
      : (prop.title ?? key);
    const fieldDesc = prop.description_key
      ? t(prop.description_key, { defaultValue: prop.description ?? "" }) ||
        undefined
      : prop.description;
    const fieldActions = prop["x-actions"];
    const fieldId = `plugin-setting-${pluginId}-${key}`;

    if (prop.type === "boolean") {
      return (
        <div key={key} className="space-y-2">
          <div className="flex items-center justify-between gap-4 rounded-lg bg-[var(--um-surface-subtle)] px-3 py-2.5">
            <div className="min-w-0 space-y-0.5">
              <Label
                htmlFor={fieldId}
                className="text-[13px] font-medium text-[var(--um-ink)]"
              >
                {fieldLabel}
                {isReq && (
                  <span className="ml-0.5 text-[var(--um-danger-text)]">*</span>
                )}
              </Label>
              {fieldDesc && (
                <p className="text-xs text-[var(--um-ink-muted)]">
                  {fieldDesc}
                </p>
              )}
            </div>
            <Switch
              id={fieldId}
              checked={Boolean(currentVal)}
              disabled={Boolean(prop.readOnly)}
              onCheckedChange={(checked) => {
                setFormValues((prev) => ({ ...prev, [key]: checked }));
                setDirty(true);
              }}
              data-testid={`plugin-schema-field-${key}`}
            />
          </div>
          {renderActionButtons(fieldActions)}
        </div>
      );
    }

    if (Array.isArray(prop.enum) && prop.enum.length > 0) {
      const EMPTY_SENTINEL = "__urmail_empty__";
      const toSelectValue = (raw: string) =>
        raw === "" ? EMPTY_SENTINEL : raw;
      const fromSelectValue = (sel: string) =>
        sel === EMPTY_SENTINEL ? "" : sel;
      const rawVal = String(currentVal ?? prop.enum[0] ?? "");
      return (
        <div key={key} className="space-y-1.5">
          <Label
            htmlFor={fieldId}
            className="text-[13px] font-medium text-[var(--um-ink)]"
          >
            {fieldLabel}
            {isReq && (
              <span className="ml-0.5 text-[var(--um-danger-text)]">*</span>
            )}
          </Label>
          <Select
            value={toSelectValue(rawVal)}
            disabled={Boolean(prop.readOnly)}
            onValueChange={(next) => {
              setFormValues((prev) => ({
                ...prev,
                [key]: fromSelectValue(next),
              }));
              setDirty(true);
            }}
          >
            <SelectTrigger
              id={fieldId}
              data-testid={`plugin-schema-field-${key}`}
              className="h-9 rounded-lg border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[13px]"
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {prop.enum.map((opt) => {
                const labelKey = prop["x-enum-label-keys"]?.[opt];
                const rawLabel = prop["x-enum-labels"]?.[opt] ?? (opt || "—");
                const optLabel = labelKey
                  ? String(t(labelKey, { defaultValue: rawLabel }))
                  : rawLabel;
                return (
                  <SelectItem
                    key={toSelectValue(opt)}
                    value={toSelectValue(opt)}
                  >
                    {optLabel}
                  </SelectItem>
                );
              })}
            </SelectContent>
          </Select>
          {fieldDesc && (
            <p className="text-xs text-[var(--um-ink-muted)]">{fieldDesc}</p>
          )}
          {renderActionButtons(fieldActions)}
        </div>
      );
    }

    const inputType =
      prop.type === "integer" || prop.type === "number"
        ? "number"
        : isSecretField(key, prop.format)
          ? "password"
          : "text";

    return (
      <div key={key} className="space-y-1.5">
        <Label
          htmlFor={fieldId}
          className="text-[13px] font-medium text-[var(--um-ink)]"
        >
          {fieldLabel}
          {isReq && (
            <span className="ml-0.5 text-[var(--um-danger-text)]">*</span>
          )}
        </Label>
        <Input
          id={fieldId}
          type={inputType}
          readOnly={Boolean(prop.readOnly)}
          placeholder={
            prop.placeholder_key
              ? String(
                  t(prop.placeholder_key, {
                    defaultValue: prop.placeholder ?? "",
                  }),
                ) || undefined
              : prop.placeholder
          }
          value={
            currentVal === undefined || currentVal === null
              ? ""
              : String(currentVal)
          }
          onChange={(e) => {
            const raw = e.target.value;
            let parsed: unknown = raw;
            if (prop.type === "integer" || prop.type === "number") {
              parsed = raw === "" ? undefined : Number(raw);
            }
            setFormValues((prev) => ({ ...prev, [key]: parsed }));
            setDirty(true);
          }}
          data-testid={`plugin-schema-field-${key}`}
          className="h-9 rounded-lg border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[13px]"
        />
        {fieldDesc && (
          <p className="text-xs text-[var(--um-ink-muted)]">{fieldDesc}</p>
        )}
        {renderActionButtons(fieldActions)}
      </div>
    );
  };

  if (settingsQuery.isLoading) {
    return (
      <div
        data-testid={`plugin-schema-settings-loading-${pluginId}`}
        className="space-y-4"
      >
        <Skeleton className="h-32 w-full" />
        <Skeleton className="h-24 w-full" />
      </div>
    );
  }

  if (settingsQuery.isError) {
    return (
      <>
        <Card
          className={vellumCard}
          data-testid={`plugin-schema-settings-error-${pluginId}`}
        >
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-sm tracking-[-0.01em]">
              <ShieldAlert className="h-4 w-4 text-[var(--um-danger-text)]" />
              {t("workspace.settings.plugin_load_error", {
                defaultValue: "Unable to load plugin settings",
              })}
            </CardTitle>
            <CardDescription>
              {t("workspace.settings.plugin_load_error_desc", {
                defaultValue:
                  "Verify the plugin is authorized and running, then try again.",
              })}
            </CardDescription>
          </CardHeader>
          <CardFooter>
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => void settingsQuery.refetch()}
            >
              <RefreshCw className="mr-1.5 h-3.5 w-3.5" />
              {t("workspace.apps.retry", { defaultValue: "Retry" })}
            </Button>
          </CardFooter>
        </Card>
        <PluginConsentDialog
          request={consentRequest}
          onClose={() => setConsentRequest(null)}
          onGranted={() => {
            void settingsQuery.refetch();
          }}
        />
      </>
    );
  }

  const rawSections = schema["x-sections"] as SchemaSectionDef[] | undefined;
  const rootActions = schema["x-actions"] as SchemaActionDef[] | undefined;
  const allEntries = props ? Object.entries(props) : [];
  const hasSections = Array.isArray(rawSections) && rawSections.length > 0;

  const assignedKeys = new Set<string>();
  const resolvedSections = hasSections
    ? rawSections
        .filter((sec) =>
          isFieldVisible(sec["x-visible-when"], formValues, defaults),
        )
        .map((sec, idx) => {
          const secId = sec.id ?? `section-${idx}`;
          const explicitFields = Array.isArray(sec.fields) ? sec.fields : [];
          const matchedKeys =
            explicitFields.length > 0
              ? explicitFields.filter((k) => Boolean(props && k in props))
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
            : (sec.title ?? secId);
          const secDesc = sec.description_key
            ? t(sec.description_key, { defaultValue: sec.description ?? "" }) ||
              undefined
            : sec.description;

          return {
            id: secId,
            title: secTitle,
            description: secDesc,
            keys: matchedKeys,
            actions: sec["x-actions"] ?? sec.actions,
          };
        })
    : [];

  const ungroupedKeys = allEntries
    .map(([k]) => k)
    .filter((k) => !assignedKeys.has(k));

  const statusData = statusQuery.data;
  const isConfigured = Boolean(statusData?.configured ?? statusData?.active);
  const statusSubtitle =
    typeof statusData?.display_name === "string"
      ? statusData.display_name.trim()
      : "";
  const statusLinks = Array.isArray(statusData?.links) ? statusData.links : [];

  return (
    <div
      data-testid={`plugin-schema-settings-${pluginId}`}
      className="space-y-4"
    >
      {statusPath && (
        <Card
          data-testid={`plugin-schema-status-${pluginId}`}
          className={vellumCard}
        >
          <CardHeader className="px-5 pb-3 pt-5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="space-y-0.5">
                <CardTitle className="text-sm font-semibold tracking-[-0.01em]">
                  {t("workspace.settings.plugin_status_title", {
                    defaultValue: "Connection & Linked Accounts",
                  })}
                </CardTitle>
                {statusSubtitle && (
                  <CardDescription className="font-mono text-xs">
                    {statusSubtitle}
                  </CardDescription>
                )}
              </div>
              {statusQuery.isLoading ? (
                <Skeleton className="h-5 w-20" />
              ) : (
                <Badge
                  variant={isConfigured ? "default" : "secondary"}
                  data-testid={`plugin-schema-status-badge-${pluginId}`}
                >
                  {isConfigured
                    ? t("workspace.settings.plugin_status_configured", {
                        defaultValue: "已配置运行中",
                      })
                    : t("workspace.settings.plugin_status_unconfigured", {
                        defaultValue: "未配置",
                      })}
                </Badge>
              )}
            </div>
          </CardHeader>
          {statusLinks.length > 0 && (
            <CardContent className="space-y-2 pt-0">
              <ul className="divide-y divide-[var(--um-border)] border-t border-[var(--um-border)]">
                {statusLinks.map((link, idx) => {
                  const rawId = link.id ?? link.external_subject;
                  const linkId =
                    rawId !== undefined && rawId !== null ? String(rawId) : "";
                  const rawUsername = link.username ?? link.external_username;
                  const username =
                    typeof rawUsername === "string" && rawUsername.trim()
                      ? `@${rawUsername.trim().replace(/^@/, "")}`
                      : "";
                  const subjectId = link.external_subject ?? "";
                  const displayLabel =
                    username ||
                    (typeof link.label === "string" && link.label.trim()) ||
                    (typeof link.display_name === "string" &&
                      link.display_name.trim()) ||
                    (typeof link.name === "string" && link.name.trim()) ||
                    subjectId ||
                    linkId ||
                    `#${idx + 1}`;

                  return (
                    <li
                      key={linkId || idx}
                      className="flex items-center justify-between gap-3 px-3 py-2 text-sm"
                    >
                      <div className="min-w-0">
                        <div className="truncate font-medium text-[var(--um-ink)]">
                          {displayLabel}
                        </div>
                        {username && subjectId && (
                          <div className="truncate font-mono text-xs text-[var(--um-ink-muted)]">
                            {subjectId}
                          </div>
                        )}
                      </div>
                      {linkId &&
                        (confirmUnlinkId === linkId ? (
                          <div className="inline-flex items-center gap-1.5">
                            <Button
                              type="button"
                              size="sm"
                              variant="destructive"
                              className={dangerSoft}
                              disabled={unlinkingId === linkId}
                              onClick={() => {
                                setConfirmUnlinkId(null);
                                void handleUnlink(linkId);
                              }}
                              data-testid={`plugin-schema-unlink-confirm-${linkId}`}
                            >
                              {unlinkingId === linkId ? (
                                <Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" />
                              ) : (
                                <Unlink className="mr-1.5 h-3.5 w-3.5" />
                              )}
                              {t("workspace.settings.plugin_confirm_unlink", {
                                defaultValue: "Confirm Unlink",
                              })}
                            </Button>
                            <Button
                              type="button"
                              size="sm"
                              variant="outline"
                              disabled={unlinkingId === linkId}
                              onClick={() => setConfirmUnlinkId(null)}
                              data-testid={`plugin-schema-unlink-cancel-${linkId}`}
                            >
                              {t("common.cancel", { defaultValue: "Cancel" })}
                            </Button>
                          </div>
                        ) : (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            disabled={unlinkingId === linkId}
                            onClick={() => setConfirmUnlinkId(linkId)}
                            data-testid={`plugin-schema-unlink-${linkId}`}
                          >
                            {unlinkingId === linkId ? (
                              <Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" />
                            ) : (
                              <Unlink className="mr-1.5 h-3.5 w-3.5" />
                            )}
                            {t("workspace.settings.plugin_unlink", {
                              defaultValue: "Unlink",
                            })}
                          </Button>
                        ))}
                    </li>
                  );
                })}
              </ul>
            </CardContent>
          )}
        </Card>
      )}

      {rootActions && rootActions.length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-2">
          {renderActionButtons(rootActions)}
        </div>
      )}

      {actionResult &&
        (actionResult.code || actionResult.url || actionResult.message) && (
          <Card
            data-testid="plugin-schema-action-result"
            className={cn(vellumCard, "bg-[var(--um-surface-subtle)]")}
          >
            <CardContent className="flex flex-wrap items-center justify-between gap-3 py-3">
              <div className="min-w-0 space-y-1">
                {actionResult.message && (
                  <p className="text-xs font-medium text-[var(--um-ink)]">
                    {actionResult.message}
                  </p>
                )}
                {actionResult.code && (
                  <div className="flex items-center gap-2">
                    <Badge variant="secondary" className="font-mono text-xs">
                      {actionResult.code}
                    </Badge>
                  </div>
                )}
              </div>
              <div className="flex items-center gap-2">
                {actionResult.code && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => void handleCopyCode(actionResult.code!)}
                    data-testid="plugin-schema-copy-code-btn"
                  >
                    {copiedCode ? (
                      <Check className="mr-1.5 h-3.5 w-3.5" />
                    ) : (
                      <Copy className="mr-1.5 h-3.5 w-3.5" />
                    )}
                    {copiedCode
                      ? t("workspace.settings.plugin_copied", {
                          defaultValue: "Copied",
                        })
                      : t("workspace.settings.plugin_copy", {
                          defaultValue: "Copy",
                        })}
                  </Button>
                )}
                {actionResult.url && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() =>
                      openExternalSafe(actionResult.url!, onAction)
                    }
                    data-testid="plugin-schema-open-url-btn"
                  >
                    <ExternalLink className="mr-1.5 h-3.5 w-3.5" />
                    {t("workspace.apps.open", { defaultValue: "Open" })}
                  </Button>
                )}
              </div>
            </CardContent>
          </Card>
        )}

      {resolvedSections.map((sec) => {
        const renderedFields = sec.keys
          .map((k) => (props?.[k] ? renderField(k, props[k]) : null))
          .filter(Boolean);
        if (
          renderedFields.length === 0 &&
          (!sec.actions || sec.actions.length === 0)
        ) {
          return null;
        }
        return (
          <Card key={sec.id} className={vellumCard}>
            <CardHeader className="px-5 pb-3 pt-5">
              <CardTitle className="text-sm font-semibold tracking-[-0.01em]">
                {sec.title}
              </CardTitle>
              {sec.description && (
                <CardDescription className="text-xs">
                  {sec.description}
                </CardDescription>
              )}
            </CardHeader>
            <CardContent className="space-y-4 px-5 pb-5">
              {renderedFields}
              {sec.actions && sec.actions.length > 0 && (
                <>
                  {renderedFields.length > 0 && (
                    <div
                      role="separator"
                      className="h-px w-full bg-[var(--um-border)]"
                    />
                  )}
                  {renderActionButtons(sec.actions)}
                </>
              )}
            </CardContent>
          </Card>
        );
      })}

      {ungroupedKeys.length > 0 && (
        <Card className={vellumCard}>
          <CardContent className="space-y-4 p-5">
            {ungroupedKeys.map((k) =>
              props?.[k] ? renderField(k, props[k]) : null,
            )}
          </CardContent>
        </Card>
      )}

      {allEntries.length > 0 && (
        <div className="flex items-center justify-end gap-2 pt-1">
          <Button
            type="button"
            size="sm"
            disabled={saveMutation.isPending || !dirty}
            onClick={() => saveMutation.mutate(formValues)}
            data-testid={`plugin-schema-save-${pluginId}`}
          >
            {saveMutation.isPending && (
              <Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" />
            )}
            {saveMutation.isPending
              ? t("workspace.settings.plugin_saving", {
                  defaultValue: "Saving...",
                })
              : t("workspace.settings.plugin_save", {
                  defaultValue: "Save Changes",
                })}
          </Button>
        </div>
      )}

      <PluginConsentDialog
        request={consentRequest}
        onClose={() => setConsentRequest(null)}
        onGranted={() => {
          void settingsQuery.refetch();
        }}
      />
    </div>
  );
}
