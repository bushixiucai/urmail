import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useInRouterContext, useNavigate } from "react-router-dom";
import {
  ExternalLink,
  MailPlus,
  Plug,
  Puzzle,
  Settings,
  Sparkles,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { toast } from "@/components/ui/toast";
import { mailboxRequest } from "@/features/webmail/mailbox-api";
import { cn } from "@/lib/utils";
import { PluginIframeHost } from "./plugin-iframe-host";

export type DeclarativeUISlotActionType =
  | "open_iframe_panel"
  | "call_plugin_rpc"
  | "open_route";

export interface DeclarativeUISlotAction {
  type: DeclarativeUISlotActionType;
  entry?: string;
  iframe_url?: string;
  title_key?: string;
  title?: string;
  method?: string;
  path?: string;
  body?: unknown;
  route?: string;
}

export interface DeclarativeUISlot {
  id?: string;
  plugin_id: string;
  slot: string;
  kind?: string;
  label_key?: string;
  label?: string;
  title_key?: string;
  title?: string;
  icon?: string;
  iframe_url?: string;
  entry?: string;
  path?: string;
  action?: DeclarativeUISlotAction;
  visible_when?: Record<string, unknown>;
}

export interface SlotRendererProps {
  slot: string;
  items: DeclarativeUISlot[];
  context?: Record<string, unknown>;
  onAction?: (type: string, payload?: unknown) => void | Promise<void>;
  className?: string;
  buttonVariant?: "default" | "outline" | "secondary" | "ghost";
  buttonSize?: "default" | "sm" | "lg" | "icon";
}

interface ActiveIframePanel {
  item: DeclarativeUISlot;
  entry: string;
  title: string;
}

function RouterNavigateSync({
  onReady,
}: {
  onReady: (navigate: (to: string) => void) => void;
}) {
  const navigate = useNavigate();
  useEffect(() => {
    onReady((to: string) => navigate(to));
  }, [navigate, onReady]);
  return null;
}

function resolveSlotAction(
  item: DeclarativeUISlot,
): DeclarativeUISlotAction | null {
  if (item.action?.type) return item.action;
  if (item.entry || item.iframe_url) {
    return {
      type: "open_iframe_panel",
      entry: item.entry ?? item.iframe_url,
    };
  }
  if (item.path) {
    return {
      type: "open_route",
      route: item.path,
    };
  }
  return null;
}

function sanitizeRpcSubpath(rawPath: string | undefined): string {
  const trimmed = (rawPath ?? "").trim();
  if (!trimmed) return "";
  if (trimmed.startsWith("//") || /^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(trimmed)) {
    throw new Error("Invalid plugin RPC path");
  }
  const clean = trimmed.replace(/^\/+/, "");
  const pathOnly = clean.split(/[?#]/, 1)[0] ?? "";
  if (pathOnly.split("/").some((segment) => segment === "..")) {
    throw new Error("Invalid plugin RPC path");
  }
  return clean;
}

type AllowedRpcMethod = "GET" | "POST" | "PUT" | "PATCH" | "DELETE";

const ALLOWED_RPC_METHODS = new Set<AllowedRpcMethod>([
  "GET",
  "POST",
  "PUT",
  "PATCH",
  "DELETE",
]);

function normalizeRpcMethod(raw: string | undefined): AllowedRpcMethod {
  const upper = (raw ?? "POST").trim().toUpperCase();
  if (ALLOWED_RPC_METHODS.has(upper as AllowedRpcMethod)) {
    return upper as AllowedRpcMethod;
  }
  throw new Error(`Unsupported RPC method: ${upper}`);
}

function isSafeInternalRoute(route: string): boolean {
  return route.startsWith("/") && !route.startsWith("//");
}

function SlotIcon({ name }: { name?: string }) {
  switch (name) {
    case "sparkles":
      return <Sparkles className="h-3.5 w-3.5 shrink-0" />;
    case "settings":
      return <Settings className="h-3.5 w-3.5 shrink-0" />;
    case "mail-plus":
      return <MailPlus className="h-3.5 w-3.5 shrink-0" />;
    case "plug":
      return <Plug className="h-3.5 w-3.5 shrink-0" />;
    case "external-link":
      return <ExternalLink className="h-3.5 w-3.5 shrink-0" />;
    default:
      return <Puzzle className="h-3.5 w-3.5 shrink-0" />;
  }
}

export function SlotRenderer({
  slot,
  items,
  context,
  onAction,
  className,
  buttonVariant = "outline",
  buttonSize = "sm",
}: SlotRendererProps) {
  const { t } = useTranslation();
  const inRouter = useInRouterContext();
  const navigateRef = useRef<((to: string) => void) | null>(null);
  const [activePanel, setActivePanel] = useState<ActiveIframePanel | null>(
    null,
  );
  const [pendingKey, setPendingKey] = useState<string | null>(null);

  const matchingItems = useMemo(
    () => items.filter((item) => item.slot === slot),
    [items, slot],
  );

  const handleRouterReady = useCallback((fn: (to: string) => void) => {
    navigateRef.current = fn;
  }, []);

  const resolveLabel = useCallback(
    (item: DeclarativeUISlot): string => {
      if (item.label_key) {
        return String(t(item.label_key, item.label ?? item.label_key));
      }
      return item.label || item.id || item.plugin_id;
    },
    [t],
  );

  const resolveTitle = useCallback(
    (item: DeclarativeUISlot, action: DeclarativeUISlotAction): string => {
      const titleKey = action.title_key ?? item.title_key ?? item.label_key;
      const fallback =
        action.title ?? item.title ?? item.label ?? item.id ?? item.plugin_id;
      if (titleKey) {
        return String(t(titleKey, fallback));
      }
      return fallback;
    },
    [t],
  );

  const handleItemClick = async (item: DeclarativeUISlot, key: string) => {
    const action = resolveSlotAction(item);
    if (!action) return;

    if (action.type === "open_iframe_panel") {
      const entry =
        action.entry ??
        action.iframe_url ??
        item.entry ??
        item.iframe_url ??
        "index.html";
      setActivePanel({
        item,
        entry,
        title: resolveTitle(item, action),
      });
      return;
    }

    if (action.type === "open_route") {
      const route = action.route ?? action.path ?? item.path ?? "";
      if (!isSafeInternalRoute(route)) return;
      if (navigateRef.current) {
        navigateRef.current(route);
      } else if (typeof window !== "undefined") {
        window.history.pushState({}, "", route);
        window.dispatchEvent(new PopStateEvent("popstate"));
      }
      await onAction?.("open_route", {
        pluginId: item.plugin_id,
        slot: item.slot,
        route,
      });
      return;
    }

    if (action.type === "call_plugin_rpc") {
      setPendingKey(key);
      try {
        const method = normalizeRpcMethod(action.method);
        const cleanPath = sanitizeRpcSubpath(action.path ?? item.path);
        const base = `/api/v1/mailbox/plugins/${encodeURIComponent(item.plugin_id)}/rpc`;
        const url = cleanPath ? `${base}/${cleanPath}` : base;
        const body =
          method === "GET"
            ? undefined
            : action.body !== undefined
              ? action.body
              : context;
        const result = await mailboxRequest<unknown>(url, { method, body });
        await onAction?.("call_plugin_rpc", {
          pluginId: item.plugin_id,
          slot: item.slot,
          path: cleanPath,
          result,
        });
      } catch (err) {
        const message =
          err instanceof Error ? err.message : t("error.INTERNAL_ERROR");
        toast.error(String(message));
      } finally {
        setPendingKey((prev) => (prev === key ? null : prev));
      }
    }
  };

  const handlePanelAction = useCallback(
    async (type: string, payload?: unknown) => {
      if (type === "close" || type === "close_panel") {
        setActivePanel(null);
      }
      await onAction?.(type, payload);
    },
    [onAction],
  );

  if (matchingItems.length === 0) {
    return null;
  }

  return (
    <>
      {inRouter ? <RouterNavigateSync onReady={handleRouterReady} /> : null}
      <div
        className={cn("inline-flex flex-wrap items-center gap-1.5", className)}
        data-testid={`slot-renderer-${slot}`}
      >
        {matchingItems.map((item, idx) => {
          const itemKey = `${item.plugin_id}:${item.id ?? idx}`;
          const label = resolveLabel(item);
          return (
            <Button
              key={itemKey}
              type="button"
              variant={buttonVariant}
              size={buttonSize}
              disabled={pendingKey === itemKey}
              onClick={() => void handleItemClick(item, itemKey)}
              data-testid={`slot-item-${item.plugin_id}-${item.id ?? idx}`}
            >
              <SlotIcon name={item.icon} />
              <span>{label}</span>
            </Button>
          );
        })}
      </div>

      <Dialog
        open={Boolean(activePanel)}
        onOpenChange={(open) => {
          if (!open) setActivePanel(null);
        }}
      >
        {activePanel ? (
          <DialogContent
            className="max-w-3xl"
            data-testid={`slot-iframe-dialog-${activePanel.item.plugin_id}`}
          >
            <DialogHeader>
              <DialogTitle>{activePanel.title}</DialogTitle>
              <DialogDescription className="sr-only">
                {activePanel.item.plugin_id}
              </DialogDescription>
            </DialogHeader>
            <PluginIframeHost
              pluginId={activePanel.item.plugin_id}
              entry={activePanel.entry}
              title={activePanel.title}
              context={context}
              onAction={handlePanelAction}
            />
          </DialogContent>
        ) : null}
      </Dialog>
    </>
  );
}
