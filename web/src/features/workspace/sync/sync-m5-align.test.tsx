import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiRequestError } from "@/lib/api/client";
import { buildSyncConsent, syncPreview } from "./sync-api";
import { SyncConfirmProvider } from "./sync-confirm-provider";
import {
  announceSyncApplied,
  extractNotification,
  hasSyncConfirmHost,
  registerSyncConfirmHost,
  runWithSyncConfirm,
} from "./sync-confirm-flow";
import { SYNC_REASON_KEYS } from "./sync-labels";
import { useSyncAwareApiError } from "./use-sync-api-error";

const h = vi.hoisted(() => ({ mailboxRequest: vi.fn() }));

vi.mock("@/features/webmail/mailbox-api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/features/webmail/mailbox-api")>()),
  mailboxRequest: h.mailboxRequest,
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

beforeEach(() => h.mailboxRequest.mockReset());
afterEach(() => cleanup());

describe("A4: consent digest is pinned to the server's m5-v1", () => {
  it("matches the digest the backend computes for m5-v1 (synctypes.ConsentDigest)", () => {
    expect(buildSyncConsent()).toEqual({
      version: "m5-v1",
      sha256:
        "644b6ca72110ce313d2ae550ab2ca2de8239ce3b0b3f2f08d84f1e2af9936b8c",
    });
  });
});

describe("A9: sync-preview rate limiting", () => {
  const limited = () =>
    new ApiRequestError(
      429,
      { error: { code: "SYNC_NOTIFY_RATE_LIMITED", message: "x" } },
      180_000,
    );

  it("the preview 429 reaches the caller with Retry-After intact", async () => {
    h.mailboxRequest.mockRejectedValueOnce(limited());
    await expect(
      syncPreview({
        kind: "event",
        id: 7,
        body: { op: "update", version: 1 },
      }),
    ).rejects.toMatchObject({
      status: 429,
      code: "SYNC_NOTIFY_RATE_LIMITED",
      retryAfterMs: 180_000,
    });
  });

  it("a 428 followed by a rate-limited preview surfaces the 429, not the 428", async () => {
    const unregister = registerSyncConfirmHost({
      confirm: vi.fn() as never,
      applied: vi.fn(),
    });
    h.mailboxRequest.mockRejectedValueOnce(limited());
    const apply = vi.fn().mockRejectedValueOnce(
      new ApiRequestError(428, {
        error: { code: "SYNC_CONFIRM_REQUIRED", message: "x" },
      }),
    );
    await expect(
      runWithSyncConfirm({
        preview: { kind: "event", id: 7, body: { op: "update", version: 1 } },
        apply,
      }),
    ).rejects.toMatchObject({ status: 429, retryAfterMs: 180_000 });
    unregister();
  });

  it("the error text tells the member when to retry", () => {
    const { result } = renderHook(() => useSyncAwareApiError());
    expect(result.current(limited())).toBe(
      'generic:SYNC_NOTIFY_RATE_LIMITED workspace.sync.retry_after|{"minutes":3}',
    );
  });
});

describe("A2: stable codes introduced by the backend are labelled", () => {
  it("maps ledger failures and the admin scheduling lock", () => {
    for (const code of ["NOTIFY_FAILED", "NOTIFY_UNCERTAIN", "ADMIN"]) {
      expect(SYNC_REASON_KEYS[code]).toBe(`workspace.sync.reason.${code}`);
    }
  });

  it("maps quarantine and thisandfuture split reason codes", () => {
    for (const code of [
      "UNPARSEABLE",
      "TOO_LARGE",
      "APPLY_FAILED",
      "SCOPE_UNSUPPORTED",
      "SPLIT_PREREQ",
      "SPLIT_ORPHAN",
    ]) {
      expect(SYNC_REASON_KEYS[code]).toBe(`workspace.sync.reason.${code}`);
    }
  });
});

describe("A7: delete responses carry the undo entry", () => {
  const until = () => new Date(Date.now() + 600_000).toISOString();

  it("synthesises an undo-only entry from top-level outbox_id / undo_until", () => {
    const u = until();
    expect(
      extractNotification({ deleted: true, outbox_id: 42, undo_until: u }),
    ).toEqual({
      status: "scheduled",
      mode: "none",
      kind: "undo_only",
      recipient_count: 0,
      outbox_id: 42,
      undo_until: u,
    });
  });

  it("merges the top-level entry into an existing notification block", () => {
    const u = until();
    expect(
      extractNotification({
        deleted: true,
        outbox_id: 42,
        undo_until: u,
        notification: {
          status: "scheduled",
          mode: "client",
          recipient_count: 2,
        },
      }),
    ).toMatchObject({ outbox_id: 42, undo_until: u, recipient_count: 2 });
  });

  it("ignores responses without an undo entry", () => {
    expect(extractNotification({ deleted: true })).toBeUndefined();
    expect(
      extractNotification({ outbox_id: 0, undo_until: "x" }),
    ).toBeUndefined();
  });

  it("shows the undo bar for a delete and undoes it through the outbox endpoint", async () => {
    const client = new QueryClient();
    render(
      <QueryClientProvider client={client}>
        <SyncConfirmProvider>{null}</SyncConfirmProvider>
      </QueryClientProvider>,
    );
    act(() =>
      announceSyncApplied({
        deleted: true,
        outbox_id: 42,
        undo_until: until(),
      }),
    );
    const bar = await screen.findByTestId("sync-undo-bar");
    expect(bar.textContent).toContain("workspace.sync.undo.counting_delete");
    h.mailboxRequest.mockResolvedValueOnce({ undone: true });
    fireEvent.click(screen.getByTestId("sync-undo-button"));
    await waitFor(() =>
      expect(h.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/workspace/sync/outbox/42/undo",
        expect.objectContaining({ method: "POST" }),
      ),
    );
    await waitFor(() =>
      expect(screen.getByTestId("sync-undo-bar").textContent).toContain(
        "workspace.sync.undo.undone_delete",
      ),
    );
  });
});

describe("A10: the confirm host is global", () => {
  it("a local host mounted on top of the global one restores it on unmount", () => {
    const global = { confirm: vi.fn() as never, applied: vi.fn() };
    const local = { confirm: vi.fn() as never, applied: vi.fn() };
    const off = registerSyncConfirmHost(global);
    const offLocal = registerSyncConfirmHost(local);
    announceSyncApplied({ outbox_id: 1, undo_until: new Date().toISOString() });
    expect(local.applied).toHaveBeenCalledTimes(1);
    expect(global.applied).not.toHaveBeenCalled();
    offLocal();
    expect(hasSyncConfirmHost()).toBe(true);
    announceSyncApplied({ outbox_id: 2, undo_until: new Date().toISOString() });
    expect(global.applied).toHaveBeenCalledTimes(1);
    off();
    expect(hasSyncConfirmHost()).toBe(false);
  });
});
