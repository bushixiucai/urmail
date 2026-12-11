import { getCSRFToken } from "@/lib/api/client";
import { getMailboxToken } from "@/features/webmail/mailbox-session";

export interface WorkspaceSearchGroup {
  source: string;
  status: "ok" | "unavailable" | "timeout";
  items: Array<{ id: string; type: string; title: string; link: string }>;
}

export async function searchWorkspace(
  query: string,
  signal: AbortSignal,
  receive: (group: WorkspaceSearchGroup) => void,
  safeMode = false,
) {
  const headers = new Headers({
    Accept: "application/x-ndjson",
    "Content-Type": "application/json",
  });
  const token = getMailboxToken();
  const csrf = getCSRFToken();
  if (token) headers.set("Authorization", `Bearer ${token}`);
  if (csrf) headers.set("X-CSRF-Token", csrf);
  const url = safeMode
    ? "/api/v1/workspace/search?safe_mode=1"
    : "/api/v1/workspace/search";
  const response = await fetch(url, {
    method: "POST",
    credentials: "include",
    headers,
    signal,
    body: JSON.stringify({ query }),
    cache: "no-store",
  });
  if (!response.ok || !response.body)
    throw new Error("Workspace search unavailable");
  const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
  let pending = "";
  try {
    while (!signal.aborted) {
      const { done, value } = await reader.read();
      pending += value ?? "";
      const lines = pending.split("\n");
      pending = lines.pop() ?? "";
      for (const line of lines)
        if (line.trim()) receive(JSON.parse(line) as WorkspaceSearchGroup);
      if (done) {
        if (pending.trim())
          receive(JSON.parse(pending) as WorkspaceSearchGroup);
        break;
      }
    }
  } finally {
    reader.releaseLock();
  }
}
