import { useQuery } from "@tanstack/react-query";
import {
  getMailboxAddress,
  mailboxRequest,
} from "@/features/webmail/mailbox-api";
import { workspaceKeys } from "@/lib/query/workspace-keys";

export const MCP_CONFIRMATIONS_PATH =
  "/api/v1/mailbox/workspace/mcp-confirmations";

export type McpConfirmationStatus =
  "pending" | "approved" | "denied" | "executed" | "expired";

/** One destructive MCP tool call waiting for (or just given) the member's decision. */
export interface McpConfirmation {
  confirm_id: string;
  plugin_id: string;
  tool_id: string;
  risk: string;
  args_sha256?: string;
  /** Canonical JSON of the arguments exactly as the client sent them. */
  args?: unknown;
  summary?: string;
  /** Credential type of the MCP client that asked (oauth | pat | ""). */
  auth_type?: string;
  status: McpConfirmationStatus;
  expires_at: string;
  created_at: string;
  decided_at?: string | null;
}

interface McpConfirmationsResponse {
  confirmations?: McpConfirmation[] | null;
}

/** Open (pending / approved, unexpired) confirmations of the signed-in mailbox. */
export function useMcpConfirmationsQuery(options?: {
  refetchInterval?: number | false;
  enabled?: boolean;
}) {
  const scope = (getMailboxAddress() || "").toLowerCase();
  return useQuery({
    queryKey: workspaceKeys.mcpConfirmations(scope),
    queryFn: async ({ signal }) => {
      const res = await mailboxRequest<McpConfirmationsResponse | undefined>(
        MCP_CONFIRMATIONS_PATH,
        { signal },
      );
      return Array.isArray(res?.confirmations) ? res.confirmations : [];
    },
    enabled: options?.enabled ?? true,
    refetchInterval: options?.refetchInterval ?? false,
  });
}
