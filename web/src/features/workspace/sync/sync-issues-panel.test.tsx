import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { DAVSource } from "../dav-sources";
import { SyncIssuesPanel } from "./sync-issues-panel";

const h = vi.hoisted(() => ({ mailboxRequest: vi.fn() }));

vi.mock("@/features/webmail/mailbox-api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/features/webmail/mailbox-api")>()),
  mailboxRequest: h.mailboxRequest,
  getMailboxAddress: () => "me@example.com",
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    `generic:${(err as { code?: string }).code ?? "unknown"}`,
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: Record<string, unknown>) =>
      opts && Object.keys(opts).length > 0
        ? `${key}|${JSON.stringify(opts)}`
        : key,
    i18n: { language: "en" },
  }),
}));

const sources = [
  {
    id: 5,
    name: "Work",
    kind: "calendar",
    endpoint: "provider://acme/cal",
    collection_id: 9,
    sync: {
      direction: "both",
      conflict_policy: "lww",
      delete_policy: "propagate",
      state: "active",
      counts: { pending: 0, failed: 1, held: 1, conflicts: 1 },
    },
  },
] as unknown as DAVSource[];

const NOW = new Date().toISOString();
const items = {
  failed: [
    {
      id: "o12",
      kind: "failed",
      source_id: 5,
      local_id: 70,
      title: "<img src=x onerror=alert(1)>",
      reason: "PUSH_FAILED",
      detected_at: NOW,
    },
    {
      id: "q42",
      kind: "failed",
      source_id: 5,
      title: "Broken remote item",
      reason: "UNPARSEABLE",
      detected_at: NOW,
    },
  ],
  conflict: [
    {
      id: "c3",
      kind: "conflict",
      source_id: 5,
      local_id: 71,
      title: "Standup",
      reason: "lww_lost_local",
      detected_at: NOW,
      expires_at: new Date(Date.now() + 5 * 86_400_000).toISOString(),
      loser: "local",
      snapshot: { summary: "My <b>version</b>", location: "Room 1" },
    },
  ],
  held: [
    {
      id: "o9",
      kind: "held",
      source_id: 5,
      local_id: 72,
      title: "Old event",
      reason: "MASS_DELETE_HOLD",
      detected_at: NOW,
    },
  ],
} as const;

function renderPanel() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={client}>
      <SyncIssuesPanel sources={sources} />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  h.mailboxRequest.mockReset();
  h.mailboxRequest.mockImplementation(async (path: string) => {
    const m = /issues\?kind=(\w+)/.exec(path);
    if (m) return { items: items[m[1] as keyof typeof items] ?? [] };
    return { ok: true };
  });
});
afterEach(() => cleanup());

describe("SyncIssuesPanel", () => {
  it("lists failed items as escaped text and retries via the issue action endpoint", async () => {
    renderPanel();
    expect(
      await screen.findByText("<img src=x onerror=alert(1)>"),
    ).toBeTruthy();
    expect(document.querySelector("img")).toBeNull();

    const row = await screen.findByTestId("sync-issue-o12");
    const retry = Array.from(row.querySelectorAll("button")).find(
      (b) => b.textContent === "workspace.sync.issues.retry",
    );
    fireEvent.click(retry!);
    await waitFor(() =>
      expect(h.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/workspace/sync/issues/o12/retry",
        expect.objectContaining({ method: "POST" }),
      ),
    );
  });

  it("discard needs a second click", async () => {
    renderPanel();
    const row = await screen.findByTestId("sync-issue-o12");
    const discard = Array.from(row.querySelectorAll("button")).find(
      (b) => b.textContent === "workspace.sync.issues.discard",
    );
    fireEvent.click(discard!);
    expect(
      h.mailboxRequest.mock.calls.some(([p]) => String(p).includes("/discard")),
    ).toBe(false);
    fireEvent.click(
      Array.from(row.querySelectorAll("button")).find(
        (b) => b.textContent === "workspace.sync.issues.discard_confirm",
      )!,
    );
    await waitFor(() =>
      expect(h.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/workspace/sync/issues/o12/discard",
        expect.objectContaining({ method: "POST" }),
      ),
    );
  });

  it("conflict tab shows the loser version and restores it in one click", async () => {
    renderPanel();
    await screen.findByTestId("sync-issue-o12");
    fireEvent.click(screen.getByRole("tab", { name: /tab_conflict/ }));
    const row = await screen.findByTestId("sync-issue-c3");
    expect(row.textContent).toContain("workspace.sync.issues.loser_local");
    expect(row.textContent).toContain("workspace.sync.conflict.lww_lost_local");
    // 只展示白名单字段，且按文本渲染
    expect(row.textContent).toContain("My <b>version</b>");
    expect(row.querySelector("b")).toBeNull();
    expect(row.textContent).toContain("Room 1");
    fireEvent.click(screen.getByText("workspace.sync.issues.restore"));
    await waitFor(() =>
      expect(h.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/workspace/sync/issues/c3/restore",
        expect.objectContaining({ method: "POST" }),
      ),
    );
  });

  it("held deletions require the password dialog before confirming", async () => {
    renderPanel();
    await screen.findByTestId("sync-issue-o12");
    fireEvent.click(screen.getByRole("tab", { name: /tab_held/ }));
    await screen.findByTestId("sync-issue-o9");
    fireEvent.click(screen.getByText("workspace.sync.issues.confirm_delete"));
    const pw = document.getElementById(
      "sync-held-password",
    ) as HTMLInputElement;
    expect(pw.type).toBe("password");
    fireEvent.change(pw, { target: { value: "hunter2" } });
    fireEvent.click(
      screen
        .getAllByText("workspace.sync.issues.confirm_delete")
        .find((el) => el.closest("[data-testid=sync-held-dialog]"))!,
    );
    await waitFor(() =>
      expect(h.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/workspace/sync/issues/o9/confirm",
        expect.objectContaining({
          method: "POST",
          body: { reauth_password: "hunter2" },
        }),
      ),
    );
  });

  it("shows an empty state when nothing needs attention", async () => {
    h.mailboxRequest.mockImplementation(async () => ({ items: [] }));
    renderPanel();
    expect(
      await screen.findByText("workspace.sync.issues.empty_failed"),
    ).toBeTruthy();
  });

  it("quarantine issues (id prefix q) show labelled reasons and retry/dismiss/discard", async () => {
    renderPanel();
    const row = await screen.findByTestId("sync-issue-q42");
    expect(row.textContent).toContain("workspace.sync.reason.UNPARSEABLE");
    const retry = Array.from(row.querySelectorAll("button")).find(
      (b) => b.textContent === "workspace.sync.issues.retry",
    );
    expect(retry).toBeTruthy();
    fireEvent.click(retry!);
    await waitFor(() =>
      expect(h.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/workspace/sync/issues/q42/retry",
        expect.objectContaining({ method: "POST" }),
      ),
    );
  });

  it("USER_REVIEW held items call release and keep-upstream endpoints", async () => {
    h.mailboxRequest.mockImplementation(async (path: string) => {
      if (path.includes("kind=held")) {
        return {
          items: [
            {
              id: "o77",
              kind: "held",
              source_id: 2,
              title: "Alice Contact",
              reason: "USER_REVIEW",
              detected_at: "2026-12-12T00:00:00Z",
            },
          ],
        };
      }
      return { items: [], released: true, kept_upstream: true };
    });
    renderPanel();
    fireEvent.click(screen.getByRole("tab", { name: /tab_held/ }));
    const row = await screen.findByTestId("sync-issue-o77");
    const releaseBtn = Array.from(row.querySelectorAll("button")).find(
      (b) => b.textContent === "workspace.sync.issues.release_user_review",
    );
    const keepBtn = Array.from(row.querySelectorAll("button")).find(
      (b) => b.textContent === "workspace.sync.issues.keep_upstream",
    );
    expect(releaseBtn).toBeTruthy();
    expect(keepBtn).toBeTruthy();

    fireEvent.click(releaseBtn!);
    await waitFor(() =>
      expect(h.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/workspace/sync/outbox/77/release",
        expect.objectContaining({ method: "POST" }),
      ),
    );

    fireEvent.click(keepBtn!);
    await waitFor(() =>
      expect(h.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/workspace/sync/outbox/77/keep-upstream",
        expect.objectContaining({ method: "POST" }),
      ),
    );
  });
});
