import { cleanup, fireEvent, render, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";
import { ApiRequestError } from "@/lib/api/client";
import { registerSyncConfirmHost } from "@/features/workspace/sync/sync-confirm-flow";
import {
  MailboxInvitationPanel,
  type CalendarMailInvitation,
} from "./mailbox-invitation-panel";

const state = vi.hoisted(() => ({ request: vi.fn() }));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: "en", exists: () => false },
  }),
}));

vi.mock("./mailbox-api", async (original) => ({
  ...(await original<typeof import("./mailbox-api")>()),
  getMailboxToken: () => "test-mailbox",
  mailboxRequest: state.request,
}));

let invitation: CalendarMailInvitation;

beforeEach(() => {
  vi.clearAllMocks();
  invitation = {
    source_digest: "source-digest",
    verification: "verified",
    verification_reason: "DKIM_VERIFIED",
    method: "REQUEST",
    uid: "meeting@host",
    sequence: 1,
    organizer: "host@example.test",
    from: "host@example.test",
    recipient: "owner@example.test",
    recurrence_id: "",
    event: {
      summary: "Verified calendar meeting",
      description: "",
      location: "",
      starts_at: "2026-11-01T09:00:00Z",
      ends_at: "2026-11-01T10:00:00Z",
      timezone: "UTC",
      all_day: false,
      rrule: "",
    },
    linked_event: null,
    actions: ["accept", "decline", "tentative"],
  };
  state.request.mockImplementation(
    async (_path: string, options?: { method?: string }) =>
      options?.method === "POST"
        ? { applied: true, notification_status: "sent" }
        : invitation,
  );
});

afterEach(cleanup);

function mount() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const wrap = (uid: number) => (
    <MemoryRouter>
      <QueryClientProvider client={client}>
        <MailboxInvitationPanel
          folderEnc="b64.SU5CT1g"
          uid={uid}
          uidValidity={9}
        />
      </QueryClientProvider>
    </MemoryRouter>
  );
  const view = render(wrap(10));
  return { ...view, client, source: (uid: number) => view.rerender(wrap(uid)) };
}

it("submits 1-click invitation action directly with confirmed: true and original message identity", async () => {
  const view = mount();
  const calendar = ["people-events", { start: "2026-11-01" }];
  view.client.setQueryData(calendar, { events: [] });
  await view.findByText("Verified calendar meeting");
  expect(
    view
      .getByRole("link", { name: "webmail_next.app_calendar" })
      .getAttribute("href"),
  ).toBe("/workspace/calendar");
  expect(view.queryByRole("checkbox")).toBeNull();
  const acceptBtn = view.getByRole("button", {
    name: "invitation.action.accept",
  });
  expect(acceptBtn).toHaveProperty("disabled", false);

  fireEvent.click(acceptBtn);

  await view.findByRole("status");
  expect(view.client.getQueryState(calendar)?.isInvalidated).toBe(true);
  const call = state.request.mock.calls.find(
    (call) => call[1]?.method === "POST",
  );
  expect(call?.[1].body).toEqual({
    source: { folder_enc: "b64.SU5CT1g", uid: 10, uid_validity: 9 },
    source_digest: "source-digest",
    action: "accept",
    expected_version: 0,
    confirmed: true,
  });
  expect(JSON.stringify(call?.[1].body)).not.toContain("BEGIN:VCALENDAR");
});

it("disables action buttons while submitting", async () => {
  let resolvePost: (val: unknown) => void = () => {};
  state.request.mockImplementation(
    async (_path: string, options?: { method?: string }) => {
      if (options?.method === "POST") {
        return new Promise((resolve) => {
          resolvePost = resolve;
        });
      }
      return invitation;
    },
  );
  const view = mount();
  const acceptBtn = await view.findByRole("button", {
    name: "invitation.action.accept",
  });
  const declineBtn = view.getByRole("button", {
    name: "invitation.action.decline",
  });
  fireEvent.click(acceptBtn);
  expect(acceptBtn).toHaveProperty("disabled", true);
  expect(declineBtn).toHaveProperty("disabled", true);

  resolvePost({ applied: true, notification_status: "sent" });
  await view.findByRole("status");
});

it("never presents accept for an unverified source", async () => {
  invitation.verification = "unverified";
  invitation.actions = ["copy_personal"];
  const view = mount();
  await view.findByText("invitation.unverified");
  expect(
    view.queryByRole("button", { name: "invitation.action.accept" }),
  ).toBeNull();
  expect(
    view.getByRole("button", { name: "invitation.action.copy_personal" }),
  ).toBeTruthy();
});

it("resets completed state when switching to a different message", async () => {
  const view = mount();
  const acceptBtn = await view.findByRole("button", {
    name: "invitation.action.accept",
  });
  fireEvent.click(acceptBtn);
  await view.findByRole("status");

  view.source(11);
  await waitFor(() =>
    expect(
      view.getByRole("button", { name: "invitation.action.accept" }),
    ).toHaveProperty("disabled", false),
  );
});

it("keeps an unknown response disabled after reloading its durable state", async () => {
  invitation.notification_status = "uncertain";
  invitation.actions = [];
  const view = mount();
  await view.findByText("invitation.uncertain");
  expect(view.queryByRole("button")).toBeNull();
  expect(view.queryByText("invitation.no_action")).toBeNull();
});

it("does not hide source failures as an empty invitation", async () => {
  state.request.mockRejectedValue(
    new ApiRequestError(409, { error: { code: "CALENDAR_SOURCE_CHANGED" } }),
  );
  const view = mount();
  await view.findByRole("alert");
  expect(view.queryByText("invitation.no_action")).toBeNull();
});

it("falls back cleanly when an imported invitation has an unsupported timezone", async () => {
  invitation.event!.timezone = "Invalid/Bogus_Zone";
  const view = mount();
  await view.findByText("Verified calendar meeting");
});

it("falls back to a confirmed RSVP when the event's calendar is governed by a writable link", async () => {
  invitation = {
    ...invitation,
    linked_event: { id: 7, version: 3, response: "needs-action" },
  };
  const confirm = vi.fn(
    async (req: { submit: (g: unknown) => Promise<unknown> }) =>
      req.submit({ token: "tok", ack: { flags: ["external"] } }),
  );
  const off = registerSyncConfirmHost({
    confirm: confirm as never,
    applied: vi.fn(),
  });
  state.request.mockImplementation(
    async (
      path: string,
      options?: { method?: string; headers?: Record<string, string> },
    ) => {
      if (path.startsWith("/api/v1/mailbox/calendars/invitations")) {
        if (options?.method === "POST") {
          throw new ApiRequestError(409, {
            error: { code: "SYNC_SCHEDULING_MANAGED", message: "x" },
          });
        }
        return invitation;
      }
      if (
        path.endsWith("/rsvp") &&
        !options?.headers?.["X-Urmail-Sync-Confirm"]
      ) {
        throw new ApiRequestError(428, {
          error: { code: "SYNC_CONFIRM_REQUIRED", message: "x" },
        });
      }
      if (path.endsWith("/sync-preview")) {
        return { plan: { required: true }, confirm: { token: "tok" } };
      }
      return { id: 7, version: 4 };
    },
  );
  const view = mount();
  fireEvent.click(
    await view.findByRole("button", { name: "invitation.action.accept" }),
  );
  await view.findByRole("status");
  expect(confirm).toHaveBeenCalledTimes(1);
  const rsvp = state.request.mock.calls.filter(([p]) =>
    String(p).endsWith("/events/7/rsvp"),
  );
  expect(rsvp).toHaveLength(2);
  expect(rsvp[1][1].headers).toEqual({ "X-Urmail-Sync-Confirm": "tok" });
  expect(rsvp[1][1].body).toMatchObject({ partstat: "accepted" });
  off();
});

it("keeps showing the server's message when there is no linked event to RSVP to", async () => {
  state.request.mockImplementation(
    async (_path: string, options?: { method?: string }) => {
      if (options?.method === "POST") {
        throw new ApiRequestError(409, {
          error: { code: "SYNC_SCHEDULING_MANAGED", message: "x" },
        });
      }
      return invitation;
    },
  );
  const view = mount();
  fireEvent.click(
    await view.findByRole("button", { name: "invitation.action.accept" }),
  );
  await waitFor(() => expect(view.queryByRole("alert")).not.toBeNull());
});
