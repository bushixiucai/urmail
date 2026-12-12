import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiRequestError } from "@/lib/api/client";
import { SyncConfirmProvider } from "./sync-confirm-provider";
import {
  isSyncConfirmCancelled,
  runWithSyncConfirm,
} from "./sync-confirm-flow";
import { grantHeaders, withSyncAck } from "./sync-api";
import type { SyncPlan } from "./sync-types";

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

function apiError(code: string, status: number, details?: unknown) {
  return new ApiRequestError(status, {
    error: {
      code,
      message: `error.${code}`,
      ...(details !== undefined ? { details } : {}),
    },
  });
}

function plan(overrides: Partial<SyncPlan> = {}): SyncPlan {
  return {
    required: true,
    class: "organizer",
    mode: "client",
    sender: { kind: "mailbox", label: "me@example.com" },
    scope: "all",
    recipient_count: 2,
    recipients: [
      { address: "a@example.com", origin: "existing", method: "UPDATE" },
      {
        address: "<b>evil</b>@outside.test",
        external: true,
        origin: "added",
        method: "REQUEST",
      },
    ],
    changes: [{ field: "summary", from: "Old", to: "<i>New</i>" }],
    required_ack: ["external"],
    undo_window_seconds: 120,
    ...overrides,
  };
}

function previewResponse(
  p: SyncPlan = plan(),
  token = "tok-1",
): { plan: SyncPlan; confirm: { token: string } } {
  return { plan: p, confirm: { token } };
}

function Harness({
  onResult,
  onError,
  apply,
}: {
  onResult: (value: unknown) => void;
  onError: (err: unknown) => void;
  apply: (grant?: { token: string; ack?: unknown }) => Promise<unknown>;
}) {
  return (
    <button
      type="button"
      onClick={() =>
        void runWithSyncConfirm({
          preview: {
            kind: "event",
            id: 7,
            body: { op: "update", version: 3, changes: { summary: "x" } },
          },
          apply: apply as never,
        }).then(onResult, onError)
      }
    >
      go
    </button>
  );
}

function renderHarness(
  apply: (grant?: { token: string; ack?: unknown }) => Promise<unknown>,
) {
  const onResult = vi.fn();
  const onError = vi.fn();
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  render(
    <QueryClientProvider client={client}>
      <SyncConfirmProvider>
        <Harness onResult={onResult} onError={onError} apply={apply} />
      </SyncConfirmProvider>
    </QueryClientProvider>,
  );
  return { onResult, onError };
}

beforeEach(() => {
  h.mailboxRequest.mockReset();
});
afterEach(() => cleanup());

describe("runWithSyncConfirm", () => {
  it("direct apply: no preview and no dialog when the server does not ask", async () => {
    const apply = vi.fn().mockResolvedValue({ id: 7 });
    const { onResult } = renderHarness(apply);
    fireEvent.click(screen.getByText("go"));
    await waitFor(() => expect(onResult).toHaveBeenCalledWith({ id: 7 }));
    expect(apply).toHaveBeenCalledWith(undefined);
    expect(h.mailboxRequest).not.toHaveBeenCalled();
    expect(screen.queryByTestId("sync-confirm-submit")).toBeNull();
  });

  it("428 → preview → dialog gates the submit on the required acks, then sends the token in the grant", async () => {
    const apply = vi
      .fn()
      .mockRejectedValueOnce(apiError("SYNC_CONFIRM_REQUIRED", 428))
      .mockResolvedValueOnce({ id: 7, version: 4 });
    h.mailboxRequest.mockResolvedValue(previewResponse());
    const { onResult } = renderHarness(apply);
    fireEvent.click(screen.getByText("go"));

    const submit = await screen.findByTestId("sync-confirm-submit");
    // preview 请求的路径与体
    expect(h.mailboxRequest).toHaveBeenCalledWith(
      "/api/v1/mailbox/calendars/events/7/sync-preview",
      expect.objectContaining({
        method: "POST",
        body: { op: "update", version: 3, changes: { summary: "x" } },
      }),
    );
    // 外部收件人必须显式确认；邮箱地址与标题以文本渲染（不会变成 DOM 节点）
    expect(screen.getByText("<b>evil</b>@outside.test")).toBeTruthy();
    expect(document.querySelector("b")).toBeNull();
    expect(screen.getByText(/<i>New<\/i>/)).toBeTruthy();
    expect(submit).toHaveProperty("disabled", true);

    // 回车不会提交
    fireEvent.keyDown(submit, { key: "Enter" });
    expect(apply).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByTestId("sync-ack-external"));
    await waitFor(() => expect(submit).toHaveProperty("disabled", false));
    fireEvent.click(submit);

    await waitFor(() =>
      expect(onResult).toHaveBeenCalledWith({ id: 7, version: 4 }),
    );
    expect(apply).toHaveBeenLastCalledWith({
      token: "tok-1",
      ack: { flags: ["external"] },
    });
    expect(screen.queryByTestId("sync-confirm-submit")).toBeNull();
  });

  it("retyped_count + reauth are enforced before the submit enables", async () => {
    const apply = vi
      .fn()
      .mockRejectedValueOnce(apiError("SYNC_CONFIRM_REQUIRED", 428))
      .mockResolvedValueOnce({ ok: true });
    h.mailboxRequest.mockResolvedValue(
      previewResponse(plan({ required_ack: ["retyped_count", "reauth"] })),
    );
    const { onResult } = renderHarness(apply);
    fireEvent.click(screen.getByText("go"));

    const submit = await screen.findByTestId("sync-confirm-submit");
    const typed = document.getElementById(
      "sync-confirm-typed-count",
    ) as HTMLInputElement;
    const pw = document.getElementById(
      "sync-confirm-reauth",
    ) as HTMLInputElement;
    expect(pw.type).toBe("password");

    fireEvent.change(typed, { target: { value: "3" } });
    fireEvent.change(pw, { target: { value: "s3cret" } });
    expect(submit).toHaveProperty("disabled", true);
    fireEvent.change(typed, { target: { value: "2" } });
    await waitFor(() => expect(submit).toHaveProperty("disabled", false));
    fireEvent.click(submit);

    await waitFor(() => expect(onResult).toHaveBeenCalled());
    expect(apply).toHaveBeenLastCalledWith({
      token: "tok-1",
      ack: {
        flags: ["retyped_count", "reauth"],
        typed_count: 2,
        reauth_password: "s3cret",
      },
    });
  });

  it("stale token → re-preview with a notice and a fresh token", async () => {
    const apply = vi
      .fn()
      .mockRejectedValueOnce(apiError("SYNC_CONFIRM_REQUIRED", 428))
      .mockRejectedValueOnce(apiError("SYNC_CONFIRM_STALE", 409))
      .mockResolvedValueOnce({ id: 7 });
    h.mailboxRequest
      .mockResolvedValueOnce(previewResponse(plan({ required_ack: [] }), "t1"))
      .mockResolvedValueOnce(previewResponse(plan({ required_ack: [] }), "t2"));
    const { onResult } = renderHarness(apply);
    fireEvent.click(screen.getByText("go"));

    fireEvent.click(await screen.findByTestId("sync-confirm-submit"));
    expect(
      await screen.findByText("workspace.sync.confirm.notice_stale"),
    ).toBeTruthy();
    expect(h.mailboxRequest).toHaveBeenCalledTimes(2);

    fireEvent.click(screen.getByTestId("sync-confirm-submit"));
    await waitFor(() => expect(onResult).toHaveBeenCalledWith({ id: 7 }));
    expect(apply).toHaveBeenLastCalledWith({ token: "t2", ack: { flags: [] } });
  });

  it("server answers ACK_REQUIRED → the missing item is added to the dialog", async () => {
    const apply = vi
      .fn()
      .mockRejectedValueOnce(apiError("SYNC_CONFIRM_REQUIRED", 428))
      .mockRejectedValueOnce(
        apiError("SYNC_CONFIRM_ACK_REQUIRED", 422, {
          required_ack: ["unverified"],
        }),
      );
    h.mailboxRequest.mockResolvedValue(
      previewResponse(plan({ required_ack: [] })),
    );
    renderHarness(apply);
    fireEvent.click(screen.getByText("go"));
    fireEvent.click(await screen.findByTestId("sync-confirm-submit"));
    expect(await screen.findByTestId("sync-ack-unverified")).toBeTruthy();
    expect(screen.getByText("workspace.sync.confirm.notice_ack")).toBeTruthy();
  });

  it("cancel rejects with a cancellation error the caller can ignore", async () => {
    const apply = vi
      .fn()
      .mockRejectedValueOnce(apiError("SYNC_CONFIRM_REQUIRED", 428));
    h.mailboxRequest.mockResolvedValue(previewResponse());
    const { onError, onResult } = renderHarness(apply);
    fireEvent.click(screen.getByText("go"));
    fireEvent.click(await screen.findByTestId("sync-confirm-cancel"));
    await waitFor(() => expect(onError).toHaveBeenCalled());
    expect(isSyncConfirmCancelled(onError.mock.calls[0][0])).toBe(true);
    expect(onResult).not.toHaveBeenCalled();
    expect(apply).toHaveBeenCalledTimes(1);
  });

  it("other errors surface unchanged (never swallowed as a confirmation)", async () => {
    const apply = vi
      .fn()
      .mockRejectedValue(
        apiError("SYNC_ITEM_LOCKED", 403, { lock_reason: "DELEGATED" }),
      );
    const { onError } = renderHarness(apply);
    fireEvent.click(screen.getByText("go"));
    await waitFor(() => expect(onError).toHaveBeenCalled());
    expect((onError.mock.calls[0][0] as ApiRequestError).code).toBe(
      "SYNC_ITEM_LOCKED",
    );
    expect(h.mailboxRequest).not.toHaveBeenCalled();
  });

  it("schedules an undo bar from the response and calls the undo endpoint", async () => {
    const until = new Date(Date.now() + 120_000).toISOString();
    const apply = vi.fn().mockResolvedValue({
      id: 7,
      notification: {
        status: "scheduled",
        mode: "client",
        recipient_count: 2,
        outbox_id: 55,
        undo_until: until,
      },
    });
    h.mailboxRequest.mockResolvedValue({ undone: true });
    renderHarness(apply);
    fireEvent.click(screen.getByText("go"));
    const undo = await screen.findByTestId("sync-undo-button");
    fireEvent.click(undo);
    await waitFor(() =>
      expect(h.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/workspace/sync/outbox/55/undo",
        expect.objectContaining({ method: "POST" }),
      ),
    );
    expect(await screen.findByText("workspace.sync.undo.undone")).toBeTruthy();
  });
});

describe("grant helpers", () => {
  it("puts the token only in the header and the ack in the body", () => {
    const grant = { token: "abc", ack: { flags: ["external" as const] } };
    expect(grantHeaders(grant)).toEqual({ "X-Urmail-Sync-Confirm": "abc" });
    expect(grantHeaders(undefined)).toEqual({});
    expect(withSyncAck({ a: 1 }, grant)).toEqual({
      a: 1,
      sync_ack: { flags: ["external"] },
    });
    expect(withSyncAck({ a: 1 }, undefined)).toEqual({ a: 1 });
  });
});
