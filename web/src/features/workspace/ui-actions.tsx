import { workspaceKeys } from "@/lib/query/workspace-keys";
import { useContext, useState } from "react";
import {
  QueryClient,
  QueryClientContext,
  useQuery,
} from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { useInRouterContext, useNavigate } from "react-router-dom";
import { loadTextdomain } from "@urmail/i18n";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { toast } from "@/components/ui/toast";
import {
  getMailboxAddress,
  mailboxRequest,
} from "@/features/webmail/mailbox-api";
import {
  executeWorkspaceFrameAction,
  WorkspaceAppFrame,
} from "./apps/workspace-app-frame";
import { useWorkspaceTheme } from "./workspace-theme-context";

export interface WorkspaceUIAction {
  plugin_id: string;
  id: string;
  point: string;
  label_key: string;
  label: string;
  page?: string;
  granted_scopes?: string[];
}

const fallbackClient = new QueryClient();
const noActions: WorkspaceUIAction[] = [];

export function useWorkspaceUIActionList(point: string) {
  const theme = useWorkspaceTheme();
  const client = useContext(QueryClientContext);
  const { i18n } = useTranslation();
  const locale = i18n?.resolvedLanguage || i18n?.language || "en";
  const address = getMailboxAddress();
  const query = useQuery(
    {
      queryKey: [
        ...workspaceKeys.appContributions(address || ""),
        "ui-actions",
        locale,
      ],
      queryFn: async ({ signal }) => {
        const { actions } = await mailboxRequest<{
          actions: WorkspaceUIAction[];
        }>("/api/v1/workspace/ui-actions", { signal });
        const bundles = new Map(
          await Promise.all(
            [...new Set(actions.map((a) => a.plugin_id))].map(
              async (id) =>
                [
                  id,
                  await loadTextdomain(`plugin:${id}`, locale).catch(
                    () => ({}) as Record<string, string>,
                  ),
                ] as const,
            ),
          ),
        );
        return actions.map((a) => ({
          ...a,
          label: bundles.get(a.plugin_id)?.[a.label_key] || a.id,
        }));
      },
      enabled: Boolean(client && address && !theme?.safeMode?.active),
      staleTime: 10_000,
      retry: false,
    },
    client || fallbackClient,
  );
  return !address || theme?.safeMode?.active || query.isError
    ? noActions
    : (query.data ?? noActions).filter((a) => a.point === point);
}

export function invokeWorkspaceUIAction(
  action: WorkspaceUIAction,
  context: object,
) {
  return mailboxRequest<void>(
    `/api/v1/workspace/ui-actions/${encodeURIComponent(action.plugin_id)}/${encodeURIComponent(action.id)}`,
    { method: "POST", body: context },
  );
}

function WorkspaceActionPanelWithRouter({
  action,
  context,
}: {
  action: WorkspaceUIAction;
  context: object;
}) {
  const navigate = useNavigate();
  return (
    <WorkspaceAppFrame
      pluginId={action.plugin_id}
      entry={action.page}
      actionContext={context}
      grantedScopes={action.granted_scopes}
      title={action.label}
      onAction={(type, payload) =>
        executeWorkspaceFrameAction(type, payload, navigate)
      }
    />
  );
}

export function WorkspaceActionPanel({
  action,
  context,
}: {
  action: WorkspaceUIAction;
  context: object;
}) {
  const inRouter = useInRouterContext();
  if (inRouter) {
    return <WorkspaceActionPanelWithRouter action={action} context={context} />;
  }
  return (
    <WorkspaceAppFrame
      pluginId={action.plugin_id}
      entry={action.page}
      actionContext={context}
      grantedScopes={action.granted_scopes}
      title={action.label}
      onAction={(type, payload) =>
        executeWorkspaceFrameAction(type, payload, (to) => {
          window.location.assign(to);
        })
      }
    />
  );
}

export function WorkspaceUIActions({
  point,
  context,
  only,
  plugin,
}: {
  point: string;
  context: object;
  only?: string;
  plugin?: string;
}) {
  const actions = useWorkspaceUIActionList(point).filter(
    (a) => (!only || a.id === only) && (!plugin || a.plugin_id === plugin),
  );
  const [open, setOpen] = useState<string>();
  const [pending, setPending] = useState<string>();
  const { t } = useTranslation();
  const key = (a: WorkspaceUIAction) => a.plugin_id + "/" + a.id;
  const selected = actions.find((a) => key(a) === open);
  if (!actions.length) return null;
  return (
    <>
      {actions.map((a) => (
        <Button
          key={key(a)}
          type="button"
          size="sm"
          variant="outline"
          disabled={pending === key(a)}
          onClick={async () => {
            if (a.page) {
              setOpen(key(a));
              return;
            }
            setPending(key(a));
            try {
              await invokeWorkspaceUIAction(a, context);
            } catch {
              toast.error(t("error.PLUGIN_REQUEST_FAILED"));
            } finally {
              setPending(undefined);
            }
          }}
        >
          {a.label}
        </Button>
      ))}
      {selected && (
        <Dialog
          open
          onOpenChange={(v) => {
            if (!v) setOpen(undefined);
          }}
        >
          <DialogContent>
            <DialogHeader>
              <DialogTitle>{selected.label}</DialogTitle>
            </DialogHeader>
            <WorkspaceActionPanel action={selected} context={context} />
          </DialogContent>
        </Dialog>
      )}
    </>
  );
}
