import {
  createContext,
  useCallback,
  useContext,
  useState,
  type ReactNode,
} from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { ShieldCheck } from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { toast } from "@/components/ui/toast";
import {
  getMailboxAddress,
  mailboxRequest,
} from "@/features/webmail/mailbox-api";
import { vellumTag } from "@/features/workspace/components/vellum";
import { ApiRequestError, clearApiEtagCache } from "@/lib/api/client";
import { workspaceKeys } from "@/lib/query/workspace-keys";
import { cn } from "@/lib/utils";

export interface PluginConsentRequest {
  pluginId: string;
  pluginName?: string;
  requiredScopes?: string[];
}

export interface PluginConsentDialogProps {
  request: PluginConsentRequest | null;
  onClose: () => void;
  onGranted?: () => void | Promise<void>;
}

const SCOPE_I18N_KEYS: Record<string, string> = {
  "mail:read": "workspace.apps.scopes.mail_read",
  "mail:write": "workspace.apps.scopes.mail_write",
  "mail:send": "workspace.apps.scopes.mail_send",
  "ai:summarize": "workspace.apps.scopes.ai_summarize",
  "auth:challenge:respond": "workspace.apps.scopes.auth_challenge_respond",
  "contacts:read": "workspace.apps.scopes.contacts_read",
  "contacts:write": "workspace.apps.scopes.contacts_write",
  "calendar:read": "workspace.apps.scopes.calendar_read",
  "calendar:write": "workspace.apps.scopes.calendar_write",
  "tasks:read": "workspace.apps.scopes.tasks_read",
  "tasks:write": "workspace.apps.scopes.tasks_write",
  "notes:read": "workspace.apps.scopes.notes_read",
  "notes:write": "workspace.apps.scopes.notes_write",
};

export function extractPluginConsentRequired(
  err: unknown,
  fallback?: Partial<PluginConsentRequest>,
): PluginConsentRequest | null {
  if (!err || typeof err !== "object") return null;
  const record = err as {
    code?: unknown;
    params?: Record<string, unknown>;
    plugin_id?: unknown;
    plugin_name?: unknown;
    required_scopes?: unknown;
  };
  const code =
    err instanceof ApiRequestError
      ? err.code
      : typeof record.code === "string"
        ? record.code
        : "";
  if (code !== "PLUGIN_CONSENT_REQUIRED") {
    return null;
  }
  const params =
    err instanceof ApiRequestError ? err.params : (record.params ?? {});
  const pluginId =
    (typeof params.plugin_id === "string" && params.plugin_id.trim()) ||
    (typeof record.plugin_id === "string" && record.plugin_id.trim()) ||
    fallback?.pluginId?.trim() ||
    "";
  if (!pluginId) {
    return null;
  }
  const pluginName =
    (typeof params.plugin_name === "string" && params.plugin_name.trim()) ||
    (typeof record.plugin_name === "string" && record.plugin_name.trim()) ||
    fallback?.pluginName ||
    pluginId;
  const rawScopes = Array.isArray(params.required_scopes)
    ? params.required_scopes
    : Array.isArray(record.required_scopes)
      ? record.required_scopes
      : fallback?.requiredScopes;
  const requiredScopes = Array.isArray(rawScopes)
    ? rawScopes.filter(
        (s): s is string => typeof s === "string" && s.trim().length > 0,
      )
    : [];

  return {
    pluginId,
    pluginName,
    requiredScopes,
  };
}

export function PluginConsentDialog({
  request,
  onClose,
  onGranted,
}: PluginConsentDialogProps) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();

  const grantMutation = useMutation({
    mutationFn: async (target: PluginConsentRequest) => {
      return mailboxRequest<{ granted?: boolean; connected?: boolean }>(
        `/api/v1/mailbox/workspace/apps/${encodeURIComponent(target.pluginId)}/grant`,
        {
          method: "POST",
          body: {
            scopes: target.requiredScopes ?? [],
          },
        },
      );
    },
    onSuccess: async (_res, target) => {
      clearApiEtagCache();
      const mailboxScope = (getMailboxAddress() || "").toLowerCase();
      await queryClient.invalidateQueries({
        queryKey: workspaceKeys.apps(mailboxScope),
      });
      await queryClient.invalidateQueries({
        queryKey: ["mailbox", "ai", "target"],
      });
      toast.success(
        t("workspace.apps.grant_success", {
          name: target.pluginName || target.pluginId,
        }),
      );
      onClose();
      if (onGranted) {
        await onGranted();
      }
    },
    onError: () => {
      toast.error(t("workspace.apps.grant_error"));
    },
  });

  const displayName = request?.pluginName || request?.pluginId || "";
  const scopes = request?.requiredScopes ?? [];

  return (
    <Dialog
      open={Boolean(request)}
      onOpenChange={(open) => {
        if (!open && !grantMutation.isPending) {
          onClose();
        }
      }}
    >
      <DialogContent
        data-testid="plugin-consent-dialog"
        className="gap-4 rounded-xl border-[var(--um-border)] bg-[var(--um-surface)] p-6 shadow-[var(--um-shadow-card)] sm:rounded-xl"
      >
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2 text-base font-semibold tracking-[-0.01em] text-[var(--um-ink)]">
            <ShieldCheck
              className="h-5 w-5 text-[var(--um-ink-secondary)]"
              aria-hidden="true"
            />
            {t("workspace.apps.consent_title", { name: displayName })}
          </DialogTitle>
          <DialogDescription className="text-[13px] text-[var(--um-ink-secondary)]">
            {t("workspace.apps.consent_desc", { name: displayName })}
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-2 border-t border-[var(--um-border)] pt-4">
          <p className="text-xs text-[var(--um-ink-muted)]">
            {t("workspace.apps.consent_scopes_label")}
          </p>
          {scopes.length > 0 ? (
            <div className="flex flex-wrap gap-1.5">
              {scopes.map((scope) => {
                const i18nKey = SCOPE_I18N_KEYS[scope];
                const label = i18nKey
                  ? String(t(i18nKey, { defaultValue: scope }))
                  : scope;
                return (
                  <span key={scope} className={cn(vellumTag, "text-xs")}>
                    {label}
                  </span>
                );
              })}
            </div>
          ) : (
            <p className="text-xs text-[var(--um-ink-muted)]">
              {t("workspace.apps.consent_no_scopes")}
            </p>
          )}
        </div>

        <DialogFooter className="gap-2 sm:gap-0">
          <Button
            type="button"
            variant="outline"
            className="h-[34px] rounded-lg border-[var(--um-border-strong)] bg-[var(--um-surface)] px-3 text-[13px] font-medium text-[var(--um-ink)] hover:bg-[var(--um-surface-subtle)]"
            onClick={onClose}
            disabled={grantMutation.isPending}
          >
            {t("action.cancel")}
          </Button>
          <Button
            type="button"
            className="h-[34px] rounded-lg px-3 text-[13px] font-medium"
            onClick={() => request && grantMutation.mutate(request)}
            disabled={!request || grantMutation.isPending}
            data-testid="plugin-consent-confirm-btn"
          >
            {t("workspace.apps.consent_confirm")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

interface PluginConsentContextValue {
  requestConsent: (
    req: PluginConsentRequest,
    onGranted?: () => void | Promise<void>,
  ) => void;
}

const PluginConsentContext = createContext<PluginConsentContextValue | null>(
  null,
);

export function usePluginConsent(): PluginConsentContextValue | null {
  return useContext(PluginConsentContext);
}

export function PluginConsentProvider({ children }: { children: ReactNode }) {
  const [activeRequest, setActiveRequest] =
    useState<PluginConsentRequest | null>(null);
  const [retryCallback, setRetryCallback] = useState<
    (() => void | Promise<void>) | undefined
  >(undefined);

  const requestConsent = useCallback(
    (req: PluginConsentRequest, onGranted?: () => void | Promise<void>) => {
      setActiveRequest(req);
      setRetryCallback(() => onGranted);
    },
    [],
  );

  return (
    <PluginConsentContext.Provider value={{ requestConsent }}>
      {children}
      <PluginConsentDialog
        request={activeRequest}
        onClose={() => {
          setActiveRequest(null);
          setRetryCallback(undefined);
        }}
        onGranted={retryCallback}
      />
    </PluginConsentContext.Provider>
  );
}
