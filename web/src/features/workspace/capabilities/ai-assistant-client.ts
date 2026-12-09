import { useCallback, useEffect, useMemo, useState } from "react";
import { useWorkspaceTheme } from "@/features/workspace/workspace-shell";
import { callCapability, getCapabilityProviders } from "./capability-client";

const AI_ASSISTANT_CAP = "ai.assistant@1";

export interface AITargetInfo {
  provider?: string;
  model?: string;
  is_cloud?: boolean;
  consent_required?: boolean;
  consent_granted?: boolean;
  enable_reading_assist?: boolean;
  enable_writing_assist?: boolean;
  enable_phishing_check?: boolean;
  ui_labels?: Record<string, string>;
}

export interface AIAssistResult {
  text?: string;
  summary?: string;
  action_items?: string[];
  tasks?: Array<{ title: string; priority?: string; description?: string }>;
  consent_required?: boolean;
}

export interface AIPhishingResult {
  risk_level?: "low" | "medium" | "high" | string;
  score?: number;
  reasons?: string[];
  summary?: string;
  consent_required?: boolean;
}

export function useAIAssistant() {
  const workspaceTheme = useWorkspaceTheme();
  const providers = getCapabilityProviders(
    workspaceTheme?.capabilities,
    AI_ASSISTANT_CAP,
  );
  const available = providers.length > 0;
  const primaryProvider = providers[0] ?? "";
  const [uiLabels, setUiLabels] = useState<Record<string, string>>({});

  useEffect(() => {
    if (!available) return;
    let cancelled = false;
    void callCapability<AITargetInfo>(AI_ASSISTANT_CAP, "/target")
      .then((res) => {
        if (!cancelled && res?.ui_labels && typeof res.ui_labels === "object") {
          setUiLabels(res.ui_labels);
        }
      })
      .catch(() => {
        // Ignore target fetch failure so UI stays resilient.
      });
    return () => {
      cancelled = true;
    };
  }, [available, primaryProvider]);

  const getTarget = useCallback(
    () => callCapability<AITargetInfo>(AI_ASSISTANT_CAP, "/target"),
    [],
  );

  const grantCloudConsent = useCallback(
    () =>
      callCapability<{ ok: boolean }>(AI_ASSISTANT_CAP, "/consent", {
        method: "POST",
        body: { allow_cloud: true },
      }),
    [],
  );

  const assist = useCallback(
    async (payload: {
      action: string;
      subject?: string;
      body?: string;
      text?: string;
      prompt?: string;
      tone?: string;
      language?: string;
    }): Promise<AIAssistResult> => {
      const raw = await callCapability<
        AIAssistResult & {
          result?: {
            summary?: string;
            revised_text?: string;
            draft?: string;
            result?: string;
            todos?: Array<string | { title?: string }>;
          };
        }
      >(AI_ASSISTANT_CAP, "/assist", {
        method: "POST",
        body: payload,
      });
      const r = raw?.result;
      const derivedText =
        raw?.text ||
        r?.revised_text ||
        r?.draft ||
        r?.result ||
        (Array.isArray(r?.todos)
          ? r.todos
              .map((item) =>
                typeof item === "string"
                  ? `- ${item}`
                  : `- ${item.title ?? ""}`,
              )
              .join("\n")
          : undefined);
      const derivedSummary = raw?.summary || r?.summary;
      return {
        ...raw,
        ...(derivedText ? { text: derivedText } : {}),
        ...(derivedSummary ? { summary: derivedSummary } : {}),
      };
    },
    [],
  );

  const summarize = useCallback(
    (payload: { subject?: string; text?: string; html?: string }) =>
      callCapability<AIAssistResult>(AI_ASSISTANT_CAP, "/summarize", {
        method: "POST",
        body: payload,
      }),
    [],
  );

  const checkPhishing = useCallback(
    (params: {
      folderEnc?: string;
      uid?: number;
      subject?: string;
      from?: string;
      body?: string;
    }) => {
      if (params.folderEnc && params.uid) {
        return callCapability<AIPhishingResult>(AI_ASSISTANT_CAP, "/phishing", {
          query: { folder_enc: params.folderEnc, uid: params.uid },
        });
      }
      return callCapability<AIPhishingResult>(AI_ASSISTANT_CAP, "/phishing", {
        query: { subject: params.subject, from: params.from },
      });
    },
    [],
  );

  return useMemo(
    () => ({
      available,
      providerId: primaryProvider,
      uiLabels,
      getTarget,
      grantCloudConsent,
      assist,
      summarize,
      checkPhishing,
    }),
    [
      available,
      primaryProvider,
      uiLabels,
      getTarget,
      grantCloudConsent,
      assist,
      summarize,
      checkPhishing,
    ],
  );
}
