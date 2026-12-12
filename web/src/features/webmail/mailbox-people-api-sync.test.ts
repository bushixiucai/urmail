import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiRequestError } from "@/lib/api/client";
import { registerSyncConfirmHost } from "@/features/workspace/sync/sync-confirm-flow";
import {
  deletePeopleEvent,
  rsvpPeopleEvent,
  savePeopleEvent,
  type EventDraft,
  type PeopleEvent,
} from "./mailbox-people-api";

const h = vi.hoisted(() => ({ mailboxRequest: vi.fn() }));

vi.mock("./mailbox-api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("./mailbox-api")>()),
  mailboxRequest: h.mailboxRequest,
}));

const required = () =>
  new ApiRequestError(428, {
    error: { code: "SYNC_CONFIRM_REQUIRED", message: "x" },
  });

const existing = { id: 7, version: 3 } as unknown as PeopleEvent;
const draft = {
  summary: "Standup",
  calendar_id: 9,
  attendees: [],
} as unknown as EventDraft;

let unregister: () => void;
const confirm = vi.fn();

beforeEach(() => {
  h.mailboxRequest.mockReset();
  confirm.mockReset();
  // 模拟确认对话框：用户确认后以令牌与确认项重新提交。
  confirm.mockImplementation(
    async (req: { submit: (g: unknown) => Promise<unknown> }) =>
      req.submit({ token: "tok", ack: { flags: ["external"] } }),
  );
  unregister = registerSyncConfirmHost({
    confirm: confirm as never,
    applied: vi.fn(),
  });
});
afterEach(() => unregister());

describe("calendar writes go through the scheduling confirmation flow", () => {
  it("update: plain PUT first, then preview + token header + sync_ack on 428", async () => {
    h.mailboxRequest
      .mockRejectedValueOnce(required())
      .mockResolvedValueOnce({
        plan: { required: true, recipients: [] },
        confirm: { token: "tok" },
      })
      .mockResolvedValueOnce({ id: 7, version: 4 });

    const saved = await savePeopleEvent(draft, existing);
    expect(saved).toEqual({ id: 7, version: 4 });

    const [first, preview, final] = h.mailboxRequest.mock.calls;
    expect(first[0]).toBe("/api/v1/mailbox/calendars/events/7");
    expect(first[1].method).toBe("PUT");
    expect(first[1].headers).toEqual({});
    expect(first[1].body).toEqual({ ...draft, version: 3 });

    expect(preview[0]).toBe("/api/v1/mailbox/calendars/events/7/sync-preview");
    expect(preview[1].body).toMatchObject({
      op: "update",
      version: 3,
      scope: "all",
      changes: { summary: "Standup" },
    });

    expect(final[1].headers).toEqual({ "X-Urmail-Sync-Confirm": "tok" });
    expect(final[1].body.sync_ack).toEqual({ flags: ["external"] });
    expect(final[1].body.version).toBe(3);
    // 令牌不出现在 URL / 请求体里
    expect(JSON.stringify(final[1].body)).not.toContain('tok"');
    expect(final[0]).not.toContain("tok");
  });

  it("create previews against the create endpoint", async () => {
    h.mailboxRequest
      .mockRejectedValueOnce(required())
      .mockResolvedValueOnce({
        plan: { required: true },
        confirm: { token: "tok" },
      })
      .mockResolvedValueOnce({ id: 1 });
    await savePeopleEvent(draft);
    expect(h.mailboxRequest.mock.calls[0][0]).toBe(
      "/api/v1/mailbox/calendars/events",
    );
    expect(h.mailboxRequest.mock.calls[0][1].method).toBe("POST");
    expect(h.mailboxRequest.mock.calls[1][0]).toBe(
      "/api/v1/mailbox/calendars/events/sync-preview",
    );
    expect(h.mailboxRequest.mock.calls[1][1].body).toMatchObject({
      op: "create",
      calendar_id: 9,
    });
  });

  it("delete: scope follows the recurrence id and the ack travels in the body", async () => {
    h.mailboxRequest
      .mockRejectedValueOnce(required())
      .mockResolvedValueOnce({
        plan: { required: true },
        confirm: { token: "tok" },
      })
      .mockResolvedValueOnce({});
    await deletePeopleEvent(existing, "2026-12-20T09:00:00Z");
    const [first, preview, final] = h.mailboxRequest.mock.calls;
    expect(first[1].method).toBe("DELETE");
    expect(first[1].body).toBeUndefined();
    expect(String(first[0])).toContain("version=3");
    expect(preview[1].body).toMatchObject({
      op: "delete",
      scope: "this",
      recurrence_id: "2026-12-20T09:00:00Z",
    });
    expect(final[1].body).toEqual({ sync_ack: { flags: ["external"] } });
    expect(final[1].headers).toEqual({ "X-Urmail-Sync-Confirm": "tok" });
  });

  it("rsvp previews with the partstat and the known version", async () => {
    h.mailboxRequest
      .mockRejectedValueOnce(required())
      .mockResolvedValueOnce({
        plan: { required: true },
        confirm: { token: "tok" },
      })
      .mockResolvedValueOnce({ id: 7 });
    await rsvpPeopleEvent(7, "accepted", 3);
    expect(h.mailboxRequest.mock.calls[1][1].body).toEqual({
      op: "rsvp",
      partstat: "accepted",
      version: 3,
    });
    expect(h.mailboxRequest.mock.calls[2][1].body.partstat).toBe("accepted");
  });

  it("writes to calendars that need no confirmation never open the dialog", async () => {
    h.mailboxRequest.mockResolvedValueOnce({ id: 7, version: 4 });
    await savePeopleEvent(draft, existing);
    expect(h.mailboxRequest).toHaveBeenCalledTimes(1);
    expect(confirm).not.toHaveBeenCalled();
  });

  it("surfaces item-locked errors unchanged (details carry the lock reason)", async () => {
    h.mailboxRequest.mockRejectedValueOnce(
      new ApiRequestError(403, {
        error: {
          code: "SYNC_ITEM_LOCKED",
          details: { lock_reason: "RESOURCE_ATTENDEE" },
        },
      }),
    );
    await expect(savePeopleEvent(draft, existing)).rejects.toMatchObject({
      code: "SYNC_ITEM_LOCKED",
      details: { lock_reason: "RESOURCE_ATTENDEE" },
    });
    expect(confirm).not.toHaveBeenCalled();
  });
  it("thisandfuture: one request with scope + recurrence_id and no recurrence_overrides", async () => {
    h.mailboxRequest
      .mockRejectedValueOnce(required())
      .mockResolvedValueOnce({
        plan: { required: true, recipients: [] },
        confirm: { token: "tok" },
      })
      .mockResolvedValueOnce({ id: 7, version: 4 });
    const series = {
      ...draft,
      rrule: "FREQ=WEEKLY",
      recurrence_id: "2027-02-08T09:00:00Z",
      scope: "thisandfuture",
      recurrence_overrides: [{ recurrence_id: "2027-02-15T09:00:00Z" }],
    } as unknown as EventDraft;
    await savePeopleEvent(series, existing);

    const [first, preview, final] = h.mailboxRequest.mock.calls;
    expect(first[1].body.scope).toBe("thisandfuture");
    expect(first[1].body.recurrence_id).toBe("2027-02-08T09:00:00Z");
    expect(first[1].body).not.toHaveProperty("recurrence_overrides");
    expect(preview[1].body).toMatchObject({
      op: "update",
      scope: "thisandfuture",
      recurrence_id: "2027-02-08T09:00:00Z",
    });
    expect(preview[1].body.changes).not.toHaveProperty("recurrence_overrides");
    expect(final[1].body).not.toHaveProperty("recurrence_overrides");
    expect(h.mailboxRequest).toHaveBeenCalledTimes(3);
  });

  it("all-scope saves keep recurrence_overrides", async () => {
    h.mailboxRequest.mockResolvedValueOnce({ id: 7, version: 4 });
    await savePeopleEvent(
      {
        ...draft,
        recurrence_overrides: [{ recurrence_id: "2027-02-15T09:00:00Z" }],
      } as unknown as EventDraft,
      existing,
    );
    expect(h.mailboxRequest.mock.calls[0][1].body.recurrence_overrides).toEqual(
      [{ recurrence_id: "2027-02-15T09:00:00Z" }],
    );
  });
});
