import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  CheckCircle2,
  Info,
  Loader2,
  XCircle,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { toast } from "@/components/ui/toast";
import { mailboxRequest } from "@/features/webmail/mailbox-api";
import {
  extractPluginConsentRequired,
  type PluginConsentRequest,
} from "@/features/workspace/apps/plugin-consent-dialog";
import type { WorkspaceThemeUISlot } from "@/features/workspace/workspace-shell";
import { cn } from "@/lib/utils";

export interface DeclarativeActionSpec {
  id: string;
  label?: string;
  label_key?: string;
  variant?: "default" | "primary" | "outline" | "destructive" | "ghost";
  type: "call_plugin_rpc" | "open_iframe_panel" | "open_route" | string;
  method?: string;
  path?: string;
  body?: unknown;
  entry?: string;
  route?: string;
}

export interface DeclarativeBlockSpec {
  type: "banner" | "badge" | "button" | "card" | "kv_list" | "action_menu";
  tone?: "info" | "success" | "warning" | "danger";
  title?: string;
  title_key?: string;
  description?: string;
  description_key?: string;
  label?: string;
  label_key?: string;
  items?: Array<{ label: string; value: string }>;
  actions?: DeclarativeActionSpec[];
}

function toneClasses(tone: DeclarativeBlockSpec["tone"]): string {
  switch (tone) {
    case "danger":
      return "border-destructive/40 bg-destructive/10 text-destructive";
    case "warning":
      return "border-[var(--vellum-warning-border)] bg-[var(--vellum-warning-fill)] text-[var(--vellum-warning-text)]";
    case "success":
      return "border-[var(--vellum-success-border)] bg-[var(--vellum-success-fill)] text-[var(--vellum-success-text)]";
    default:
      return "border-border bg-muted/40 text-foreground";
  }
}

function ToneIcon({ tone }: { tone: DeclarativeBlockSpec["tone"] }) {
  switch (tone) {
    case "danger":
      return <XCircle className="h-4 w-4 shrink-0" />;
    case "warning":
      return <AlertTriangle className="h-4 w-4 shrink-0" />;
    case "success":
      return <CheckCircle2 className="h-4 w-4 shrink-0" />;
    default:
      return <Info className="h-4 w-4 shrink-0" />;
  }
}

export function DeclarativeSlotRenderer({
  item,
  context,
  bannerStyle = "inline",
  onNavigate,
  onOpenIframe,
  onConsentRequired,
}: {
  item: WorkspaceThemeUISlot;
  context?: Record<string, unknown>;
  bannerStyle?: "inline" | "card" | string;
  onNavigate: (to: string) => void;
  onOpenIframe: (item: WorkspaceThemeUISlot, entryOverride?: string) => void;
  onConsentRequired: (req: PluginConsentRequest, retry: () => void) => void;
}) {
  const { t } = useTranslation();
  const [rpcBlocks, setRpcBlocks] = useState<DeclarativeBlockSpec[] | null>(
    null,
  );
  const [loadingRpc, setLoadingRpc] = useState(false);
  const [busyAction, setBusyAction] = useState<string | null>(null);

  const staticBlocks = Array.isArray(item.blocks)
    ? (item.blocks as DeclarativeBlockSpec[])
    : null;

  useEffect(() => {
    if (item.kind !== "declarative_rpc" || !item.rpc_path) return;
    if (item.consent_required && item.granted === false) return;
    let cancelled = false;
    const cleanPath = item.rpc_path.replace(/^\/+/, "");
    const url = `/api/v1/mailbox/plugins/${encodeURIComponent(item.plugin_id)}/rpc/${cleanPath}`;
    setLoadingRpc(true);
    void mailboxRequest<{ blocks?: DeclarativeBlockSpec[] }>(url, {
      method: "POST",
      body: { context: context ?? {} },
    })
      .then((res) => {
        if (cancelled) return;
        setRpcBlocks(Array.isArray(res?.blocks) ? res.blocks : []);
      })
      .catch(() => {
        if (!cancelled) setRpcBlocks([]);
      })
      .finally(() => {
        if (!cancelled) setLoadingRpc(false);
      });
    return () => {
      cancelled = true;
    };
  }, [
    item.kind,
    item.rpc_path,
    item.plugin_id,
    item.consent_required,
    item.granted,
    context,
  ]);

  const runAction = async (act: DeclarativeActionSpec) => {
    if (act.type === "open_route" && act.route?.startsWith("/")) {
      onNavigate(act.route);
      return;
    }
    if (act.type === "open_iframe_panel" && act.entry) {
      onOpenIframe(item, act.entry);
      return;
    }
    if (act.type === "call_plugin_rpc") {
      const method = (act.method ?? "POST").toUpperCase();
      const rawPath = (act.path ?? "/").replace(/^\/+/, "");
      const url = rawPath
        ? `/api/v1/mailbox/plugins/${encodeURIComponent(item.plugin_id)}/rpc/${rawPath}`
        : `/api/v1/mailbox/plugins/${encodeURIComponent(item.plugin_id)}/rpc`;
      setBusyAction(act.id);
      try {
        await mailboxRequest(url, {
          method: method as "GET" | "POST" | "PUT" | "PATCH" | "DELETE",
          body:
            method === "GET"
              ? undefined
              : {
                  ...(act.body && typeof act.body === "object"
                    ? (act.body as Record<string, unknown>)
                    : {}),
                  context,
                },
        });
        toast.success(
          act.label_key
            ? t(act.label_key, { defaultValue: act.label ?? act.id })
            : (act.label ?? act.id),
        );
      } catch (err) {
        const consent = extractPluginConsentRequired(err, {
          pluginId: item.plugin_id,
          pluginName: item.label ?? item.plugin_id,
        });
        if (consent) {
          onConsentRequired(consent, () => void runAction(act));
          return;
        }
        toast.error(
          err instanceof Error ? err.message : t("error.INTERNAL_ERROR"),
        );
      } finally {
        setBusyAction(null);
      }
    }
  };

  if (loadingRpc) {
    return (
      <div className="inline-flex items-center gap-1.5 text-xs text-muted-foreground py-1">
        <Loader2 className="h-3.5 w-3.5 animate-spin" />
      </div>
    );
  }

  const blocks = rpcBlocks ?? staticBlocks;
  if (!blocks || blocks.length === 0) {
    return null;
  }

  const renderActions = (actions?: DeclarativeActionSpec[]) => {
    if (!actions || actions.length === 0) return null;
    return (
      <div className="flex flex-wrap items-center gap-1.5">
        {actions.map((act) => {
          const text = act.label_key
            ? t(act.label_key, { defaultValue: act.label ?? act.id })
            : (act.label ?? act.id);
          return (
            <Button
              key={act.id}
              type="button"
              size="sm"
              variant={
                act.variant === "primary"
                  ? "default"
                  : act.variant === "destructive"
                    ? "destructive"
                    : act.variant === "outline"
                      ? "outline"
                      : "ghost"
              }
              disabled={busyAction === act.id}
              onClick={() => void runAction(act)}
              className="h-7 text-xs"
            >
              {busyAction === act.id && (
                <Loader2 className="h-3 w-3 mr-1 animate-spin" />
              )}
              {text}
            </Button>
          );
        })}
      </div>
    );
  };

  return (
    <div className="space-y-2 w-full">
      {blocks.map((block, idx) => {
        const title = block.title_key
          ? t(block.title_key, { defaultValue: block.title ?? "" })
          : (block.title ?? "");
        const desc = block.description_key
          ? t(block.description_key, { defaultValue: block.description ?? "" })
          : (block.description ?? "");
        const label = block.label_key
          ? t(block.label_key, { defaultValue: block.label ?? "" })
          : (block.label ?? "");

        if (block.type === "badge") {
          return (
            <Badge
              key={idx}
              variant={block.tone === "danger" ? "destructive" : "secondary"}
              className="text-xs"
            >
              {label || title}
            </Badge>
          );
        }

        if (block.type === "button" || block.type === "action_menu") {
          return <div key={idx}>{renderActions(block.actions)}</div>;
        }

        if (block.type === "kv_list") {
          return (
            <div
              key={idx}
              className="rounded-md border border-border bg-card p-3 space-y-1.5 text-xs"
            >
              {title && (
                <div className="font-semibold text-foreground">{title}</div>
              )}
              {(block.items ?? []).map((kv, i) => (
                <div
                  key={i}
                  className="flex items-center justify-between gap-2"
                >
                  <span className="text-muted-foreground">{kv.label}</span>
                  <span className="font-medium text-foreground">
                    {kv.value}
                  </span>
                </div>
              ))}
              {renderActions(block.actions)}
            </div>
          );
        }

        if (block.type === "card") {
          return (
            <div
              key={idx}
              className="rounded-lg border border-border bg-card p-3 space-y-2 shadow-xs"
            >
              {title && <div className="text-sm font-semibold">{title}</div>}
              {desc && <p className="text-xs text-muted-foreground">{desc}</p>}
              {renderActions(block.actions)}
            </div>
          );
        }

        // Default: banner
        return (
          <div
            key={idx}
            data-ext-banner-style={bannerStyle}
            className={cn(
              "flex flex-wrap items-center justify-between gap-2 border px-3 py-2 text-xs",
              bannerStyle === "card" ? "rounded-lg shadow-xs" : "rounded-md",
              toneClasses(block.tone),
            )}
          >
            <div className="flex items-center gap-2 min-w-0">
              <ToneIcon tone={block.tone} />
              <div className="min-w-0">
                {title && <span className="font-semibold mr-1.5">{title}</span>}
                {desc && <span className="opacity-90">{desc}</span>}
              </div>
            </div>
            {renderActions(block.actions)}
          </div>
        );
      })}
    </div>
  );
}
