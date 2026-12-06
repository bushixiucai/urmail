import { useContext, useRef } from "react";
import {
  QueryClient,
  QueryClientContext,
  useQuery,
} from "@tanstack/react-query";
import {
  fetchMailboxAITarget,
  type MailboxAITarget,
} from "@/features/webmail/mailbox-api";

export interface MailboxAICapabilities {
  loading: boolean;
  pluginEnabled: boolean;
  allowed: boolean;
  canReadAssist: boolean;
  canWriteAssist: boolean;
  canPhishingCheck: boolean;
  consentRequired: boolean;
  isCloud: boolean;
  isCustom: boolean;
  personalByokMode: "disabled" | "approved" | "public";
  target: MailboxAITarget | null;
  refetch: () => void;
}

const DISABLED_TARGET: MailboxAITarget = {
  enabled: false,
  plugin_enabled: false,
  allowed: false,
  features: {
    reading_assist: false,
    writing_assist: false,
    phishing_check: false,
  },
};

export function useMailboxAICapabilities(
  enabled = true,
): MailboxAICapabilities {
  const contextClient = useContext(QueryClientContext);
  const fallbackClientRef = useRef<QueryClient | null>(null);
  if (!contextClient && !fallbackClientRef.current) {
    fallbackClientRef.current = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
  }
  const client = contextClient ?? fallbackClientRef.current!;

  const query = useQuery(
    {
      queryKey: ["mailbox", "ai", "target"],
      enabled,
      staleTime: 60_000,
      retry: false,
      queryFn: async ({ signal }) => {
        try {
          const res = await fetchMailboxAITarget(signal);
          if (!res || typeof res !== "object") {
            return DISABLED_TARGET;
          }
          return res;
        } catch {
          return DISABLED_TARGET;
        }
      },
    },
    client,
  );

  const target = query.data ?? null;
  const pluginEnabled = Boolean(
    target && target.enabled && target.plugin_enabled !== false,
  );
  const allowed = pluginEnabled && Boolean(target?.allowed);
  const features = target?.features;

  return {
    loading: query.isLoading,
    pluginEnabled,
    allowed,
    canReadAssist: pluginEnabled && (features?.reading_assist ?? true),
    canWriteAssist: pluginEnabled && (features?.writing_assist ?? true),
    canPhishingCheck: pluginEnabled && (features?.phishing_check ?? true),
    consentRequired: pluginEnabled && Boolean(target?.consent_required),
    isCloud: Boolean(target?.is_cloud),
    isCustom: Boolean(target?.is_custom),
    personalByokMode: target?.personal_byok_mode ?? "disabled",
    target,
    refetch: () => {
      void query.refetch();
    },
  };
}
