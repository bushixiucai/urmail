import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  executeWorkspaceFrameAction,
  WorkspaceAppFrame,
} from "./workspace-app-frame";
import {
  BRIDGE_MAX_PAYLOAD_BYTES,
  BRIDGE_QUERY_PER_MINUTE,
  BRIDGE_WRITE_PER_MINUTE,
  composerQueryFromParams,
  createBridgeRateLimiter,
  messagePathFromParams,
} from "./workspace-bridge-data";

const mocks = vi.hoisted(() => ({
  mailboxRequest: vi.fn(),
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: Record<string, unknown>) =>
      (opts?.defaultValue as string | undefined) ?? key,
    i18n: { language: "en" },
  }),
}));

vi.mock("@/features/webmail/mailbox-api", () => ({
  mailboxRequest: mocks.mailboxRequest,
  getMailboxAddress: () => "alice@acme.test",
}));

const CHANNEL = "urmail:plugin-ui-bridge";
const BRIDGE_URL = "/api/v1/mailbox/plugins/crm/bridge";

function setUserActivation(isActive: boolean | undefined) {
  Object.defineProperty(navigator, "userActivation", {
    value: isActive === undefined ? undefined : { isActive },
    configurable: true,
  });
}

function mountFrame(onAction = vi.fn()) {
  render(
    <WorkspaceAppFrame
      pluginId="crm"
      entry="ui/index.html"
      title="CRM"
      onAction={onAction}
    />,
  );
  const iframe = screen.getByTestId(
    "workspace-app-iframe-crm",
  ) as HTMLIFrameElement;
  const postMessage = vi.fn();
  const contentWindow = { postMessage } as unknown as Window;
  Object.defineProperty(iframe, "contentWindow", {
    value: contentWindow,
    configurable: true,
  });
  let id = 0;
  const send = (
    method: string,
    params: Record<string, unknown> = {},
    opts: { source?: unknown; origin?: string } = {},
  ) => {
    const reqId = `req-${(id += 1)}`;
    act(() => {
      window.dispatchEvent(
        new MessageEvent("message", {
          origin: opts.origin ?? "null",
          source: (opts.source ?? contentWindow) as MessageEventSource,
          data: { channel: CHANNEL, id: reqId, method, params },
        }),
      );
    });
    return reqId;
  };
  const reply = async (reqId: string) => {
    await waitFor(() => {
      expect(
        postMessage.mock.calls.some(
          ([m]) => (m as { id?: string }).id === reqId,
        ),
      ).toBe(true);
    });
    return postMessage.mock.calls
      .map(
        ([m]) =>
          m as {
            id: string;
            result?: unknown;
            error?: { code?: string; message: string };
          },
      )
      .find((m) => m.id === reqId)!;
  };
  return { iframe, postMessage, contentWindow, send, reply, onAction };
}

function focusFrame(iframe: HTMLIFrameElement) {
  iframe.focus();
  if (document.activeElement !== iframe) {
    Object.defineProperty(document, "activeElement", {
      get: () => iframe,
      configurable: true,
    });
  }
}

beforeEach(() => {
  mocks.mailboxRequest.mockReset();
  setUserActivation(undefined);
});

afterEach(() => {
  cleanup();
  setUserActivation(undefined);
  // Drop a possible activeElement override from focusFrame().
  delete (document as unknown as { activeElement?: unknown }).activeElement;
});

describe("Host Bridge data.query / data.write", () => {
  it("forwards data.query to the member-session bridge route and returns data", async () => {
    mocks.mailboxRequest.mockResolvedValue({ data: { items: [1, 2] } });
    const { send, reply } = mountFrame();
    const id = send("data.query", {
      target: "collections",
      op: "query",
      payload: { collection: "deals", limit: 10 },
    });
    const res = await reply(id);
    expect(res.result).toEqual({ items: [1, 2] });
    expect(mocks.mailboxRequest).toHaveBeenCalledWith(
      `${BRIDGE_URL}/data.query`,
      {
        method: "POST",
        body: {
          target: "collections",
          op: "query",
          payload: { collection: "deals", limit: 10 },
        },
      },
    );
  });

  it("never sends a token, mailbox or tenant from the iframe", async () => {
    mocks.mailboxRequest.mockResolvedValue({ data: {} });
    const { send, reply } = mountFrame();
    const id = send("data.query", {
      target: "workspace",
      op: "tasks.list",
      mailbox: "victim@acme.test",
      token: "x",
    });
    await reply(id);
    const body = mocks.mailboxRequest.mock.calls[0][1].body as Record<
      string,
      unknown
    >;
    expect(Object.keys(body).sort()).toEqual(["op", "payload", "target"]);
  });

  it("rejects data.write without user activation and sends nothing", async () => {
    const { send, reply, iframe } = mountFrame();
    focusFrame(iframe);
    setUserActivation(false);
    const res = await reply(
      send("data.write", { target: "collections", op: "insert", payload: {} }),
    );
    expect(res.error?.code).toBe("USER_ACTIVATION_REQUIRED");
    expect(mocks.mailboxRequest).not.toHaveBeenCalled();
  });

  it("rejects data.write when the gesture did not happen inside the iframe", async () => {
    const { send, reply } = mountFrame();
    setUserActivation(true); // active, but focus is not in the iframe
    const res = await reply(
      send("data.write", { target: "collections", op: "insert", payload: {} }),
    );
    expect(res.error?.code).toBe("USER_ACTIVATION_REQUIRED");
    expect(mocks.mailboxRequest).not.toHaveBeenCalled();
  });

  it("sends data.write with user_activation and a request_id", async () => {
    mocks.mailboxRequest.mockResolvedValue({ data: { id: "r1" } });
    const { send, reply, iframe } = mountFrame();
    focusFrame(iframe);
    setUserActivation(true);
    const res = await reply(
      send("data.write", {
        target: "collections",
        op: "insert",
        request_id: "abc-123",
        payload: { collection: "deals", data: { a: 1 } },
      }),
    );
    expect(res.result).toEqual({ id: "r1" });
    const [url, init] = mocks.mailboxRequest.mock.calls[0];
    expect(url).toBe(`${BRIDGE_URL}/data.write`);
    expect(init.body).toMatchObject({
      target: "collections",
      op: "insert",
      request_id: "abc-123",
      user_activation: true,
    });
    expect(init.body.confirmed).toBeUndefined();
  });

  it("asks the user to confirm a high-risk write, then resends with confirmed", async () => {
    mocks.mailboxRequest
      .mockRejectedValueOnce(
        Object.assign(new Error("confirm"), {
          status: 428,
          code: "CONFIRMATION_REQUIRED",
        }),
      )
      .mockResolvedValueOnce({ data: { deleted: true } });
    const { send, reply, iframe } = mountFrame();
    focusFrame(iframe);
    setUserActivation(true);
    const id = send("data.write", {
      target: "collections",
      op: "delete",
      payload: { collection: "deals", id: "1" },
    });
    const confirm = await screen.findByRole("button", { name: "Continue" });
    expect(mocks.mailboxRequest).toHaveBeenCalledTimes(1);
    fireEvent.click(confirm);
    const res = await reply(id);
    expect(res.result).toEqual({ deleted: true });
    expect(mocks.mailboxRequest).toHaveBeenCalledTimes(2);
    expect(mocks.mailboxRequest.mock.calls[1][1].body).toMatchObject({
      op: "delete",
      confirmed: true,
      user_activation: true,
    });
  });

  it("fails with CONFIRMATION_DECLINED when the user cancels the dialog", async () => {
    mocks.mailboxRequest.mockRejectedValueOnce(
      Object.assign(new Error("confirm"), {
        status: 428,
        code: "CONFIRMATION_REQUIRED",
      }),
    );
    const { send, reply, iframe } = mountFrame();
    focusFrame(iframe);
    setUserActivation(true);
    const id = send("data.write", {
      target: "collections",
      op: "delete",
      payload: { collection: "deals", id: "1" },
    });
    fireEvent.click(await screen.findByRole("button", { name: "Cancel" }));
    const res = await reply(id);
    expect(res.error?.code).toBe("CONFIRMATION_DECLINED");
    expect(mocks.mailboxRequest).toHaveBeenCalledTimes(1);
  });

  it("surfaces server error codes (scope denied) to the iframe", async () => {
    mocks.mailboxRequest.mockRejectedValue(
      Object.assign(new Error("denied"), { status: 403, code: "SCOPE_DENIED" }),
    );
    const { send, reply } = mountFrame();
    const res = await reply(
      send("data.query", { target: "workspace", op: "mail.list" }),
    );
    expect(res.error?.code).toBe("SCOPE_DENIED");
  });

  it("validates target, op, payload shape and size before any request", async () => {
    const { send, reply } = mountFrame();
    for (const params of [
      { target: "admin", op: "query" },
      { target: "collections", op: "Bad Op!" },
      { target: "collections", op: "query", payload: [1] },
      { target: "collections", op: "query", request_id: "x".repeat(200) },
    ]) {
      const res = await reply(send("data.query", params));
      expect(res.error?.code).toBe("INVALID_ARGUMENT");
    }
    const huge = await reply(
      send("data.query", {
        target: "collections",
        op: "query",
        payload: { blob: "x".repeat(BRIDGE_MAX_PAYLOAD_BYTES + 1) },
      }),
    );
    expect(huge.error?.code).toBe("PAYLOAD_TOO_LARGE");
    expect(mocks.mailboxRequest).not.toHaveBeenCalled();
  });

  it("answers only the iframe's own window with an opaque origin", async () => {
    mocks.mailboxRequest.mockResolvedValue({ data: {} });
    const { send, postMessage } = mountFrame();
    send(
      "data.query",
      { target: "workspace", op: "x.y" },
      {
        source: { postMessage: vi.fn() },
      },
    );
    send(
      "data.query",
      { target: "workspace", op: "x.y" },
      {
        origin: "https://evil.example",
      },
    );
    await new Promise((r) => setTimeout(r, 20));
    expect(mocks.mailboxRequest).not.toHaveBeenCalled();
    expect(postMessage).not.toHaveBeenCalled();
  });

  it("rate limits bursts per minute", () => {
    const limiter = createBridgeRateLimiter();
    const t0 = 1_000_000;
    for (let i = 0; i < BRIDGE_QUERY_PER_MINUTE; i += 1) {
      expect(limiter.take("query", t0)).toBe(true);
    }
    expect(limiter.take("query", t0 + 1000)).toBe(false);
    // The write budget is independent and smaller.
    for (let i = 0; i < BRIDGE_WRITE_PER_MINUTE; i += 1) {
      expect(limiter.take("write", t0)).toBe(true);
    }
    expect(limiter.take("write", t0)).toBe(false);
    // The window slides.
    expect(limiter.take("query", t0 + 61_000)).toBe(true);
  });

  it("returns RATE_LIMITED through the bridge once the budget is spent", async () => {
    mocks.mailboxRequest.mockResolvedValue({ data: {} });
    const { send, reply } = mountFrame();
    let last = "";
    for (let i = 0; i <= BRIDGE_QUERY_PER_MINUTE; i += 1) {
      last = send("data.query", { target: "workspace", op: "x.y" });
    }
    const res = await reply(last);
    expect(res.error?.code).toBe("RATE_LIMITED");
  });
});

describe("Host Bridge openMessage / openComposer / navigate", () => {
  it("hands them to the host onAction and acknowledges", async () => {
    const { send, reply, onAction } = mountFrame();
    for (const [method, params] of [
      ["openMessage", { folder: "INBOX", uid: 7 }],
      ["openComposer", { to: "bob@acme.test", subject: "Hi" }],
      ["navigate", { path: "/workspace/tasks" }],
    ] as const) {
      const res = await reply(send(method, params));
      expect(res.result).toEqual({ ok: true });
      expect(onAction).toHaveBeenLastCalledWith(method, params);
    }
  });

  it("opens a message by folder and uid", () => {
    const navigate = vi.fn();
    executeWorkspaceFrameAction(
      "openMessage",
      { folder: "INBOX/Sub folder", uid: 42 },
      navigate,
    );
    expect(navigate).toHaveBeenCalledTimes(1);
    const url = new URL(navigate.mock.calls[0][0], "https://x.test");
    expect(url.pathname).toBe("/workspace/mail/read");
    expect(url.searchParams.get("folder")).toBe("INBOX/Sub folder");
    expect(url.searchParams.get("uid")).toBe("42");
  });

  it("ignores openMessage with a bad uid or folder", () => {
    const navigate = vi.fn();
    for (const payload of [
      { folder: "INBOX", uid: -1 },
      { folder: "INBOX", uid: "x" },
      { folder: "", uid: 1 },
      { uid: 1 },
    ]) {
      executeWorkspaceFrameAction("openMessage", payload, navigate);
    }
    expect(navigate).not.toHaveBeenCalled();
    expect(
      messagePathFromParams({ folder: "A".repeat(300), uid: 1 }),
    ).toBeNull();
  });

  it("prefills the composer (to/cc/bcc/subject/body) and never sends", () => {
    const navigate = vi.fn();
    executeWorkspaceFrameAction(
      "openComposer",
      {
        to: "a@x.test",
        cc: "b@x.test",
        bcc: "c@x.test",
        subject: "S",
        body: "B",
        send: true,
        attachments: ["x"],
      },
      navigate,
    );
    const url = new URL(navigate.mock.calls[0][0], "https://x.test");
    expect(url.pathname).toBe("/workspace/mail/compose");
    expect([...url.searchParams.keys()].sort()).toEqual([
      "bcc",
      "body",
      "cc",
      "subject",
      "to",
    ]);
  });

  it("caps composer field lengths", () => {
    const params = composerQueryFromParams({
      to: "a".repeat(5000),
      subject: "s".repeat(5000),
      body: "b".repeat(50_000),
    });
    expect(params.get("to")!.length).toBe(2048);
    expect(params.get("subject")!.length).toBe(998);
    expect(params.get("body")!.length).toBe(16_000);
  });

  it("only navigates inside /workspace", () => {
    const navigate = vi.fn();
    for (const to of [
      "https://evil.example",
      "//evil.example",
      "/console",
      "javascript:alert(1)",
    ]) {
      executeWorkspaceFrameAction("navigate", { path: to }, navigate);
    }
    expect(navigate).not.toHaveBeenCalled();
    executeWorkspaceFrameAction(
      "navigate",
      { path: "/workspace/notes" },
      navigate,
    );
    expect(navigate).toHaveBeenCalledWith("/workspace/notes");
  });
});
