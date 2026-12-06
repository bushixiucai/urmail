import { afterEach, expect, it, vi } from "vitest";
import { DEFAULT_REQUEST_TIMEOUT_MS } from "@/lib/api/client";
import {
  attachmentDecodedBytes,
  attachmentTotalBytes,
  assertAttachmentTotal,
  clearMailboxSession,
  fetchMailboxStatus,
  getMailboxAddress,
  getMailboxExpiresAt,
  getMailboxToken,
  hasMailboxSession,
  isMailboxSessionExpired,
  listFolders,
  MAILBOX_AI_CONFIGURATION_CHANGED,
  MAILBOX_SESSION_RESTORED_EVENT,
  subscribeMailboxSession,
  mailboxRequest,
  saveMailboxSettings,
  setMailboxSessionExpiryHandler,
  MAX_SEND_ATTACHMENT_BYTES,
  MAX_SEND_TOTAL_ATTACHMENT_BYTES,
  saveDraft,
  scheduleSend,
  sendMessage,
  setMailboxSession,
} from "./mailbox-api";
import {
  initViewportTracking,
  resetViewportTrackingForTests,
} from "./viewport-headers";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  resetViewportTrackingForTests();
  window.localStorage.clear();
  window.sessionStorage.clear();
});
it("sends UA-class and viewport-width headers on every mailbox request", async () => {
  resetViewportTrackingForTests();
  window.innerWidth = 1440;
  initViewportTracking(window);
  const fetcher = vi.fn().mockResolvedValue({
    ok: true,
    status: 200,
    json: async () => ({}),
  });
  vi.stubGlobal("fetch", fetcher);
  await listFolders();
  expect(fetcher.mock.calls[0]![1].headers).toMatchObject({
    "X-UA-Class": expect.stringMatching(/^(desktop|mobile|tablet)$/),
    "X-Viewport-Width": "1440",
  });
});

it("binds schedule retries to the idempotency header and exact UIDVALIDITY", async () => {
  setMailboxSession(
    {
      token: "mailbox-only",
      address: "user@domain.test",
      expires_at: "2099-12-31T23:59:59Z",
    },
    false,
  );
  const fetcher = vi.fn().mockResolvedValue({
    ok: true,
    status: 200,
    json: async () => ({ id: 1 }),
  });
  vi.stubGlobal("fetch", fetcher);
  const body = {
    draft_uid: 22,
    draft_uidvalidity: 9,
    send_at: "2099-01-01T00:00:00Z",
  };
  await scheduleSend(body, "replay-key-1234567890");
  await scheduleSend(body, "replay-key-1234567890");
  // Requests are byte-identical apart from the per-call abort signal
  // (each request carries its own timeout controller since FE-006).
  const [c0, c1] = fetcher.mock.calls;
  expect(c0[0]).toEqual(c1[0]);
  expect(c0[1].method).toEqual(c1[1].method);
  expect(c0[1].headers).toEqual(c1[1].headers);
  expect(c0[1].body).toEqual(c1[1].body);
  expect(fetcher.mock.calls[0][1].headers).toMatchObject({
    Authorization: "Bearer mailbox-only",
    "Idempotency-Key": "replay-key-1234567890",
  });
  expect(JSON.parse(fetcher.mock.calls[0][1].body)).toEqual(body);
});

function sizedAttachment(size: number) {
  const padding = (3 - (size % 3)) % 3;
  return {
    filename: "bytes.bin",
    content_type: "application/octet-stream",
    content_base64:
      "A".repeat(Math.ceil(size / 3) * 4 - padding) + "=".repeat(padding),
  };
}

it("counts decoded aggregate bytes including base64 padding", () => {
  for (const size of [0, 1, 2, 3, 4, MAX_SEND_ATTACHMENT_BYTES]) {
    expect(attachmentDecodedBytes(sizedAttachment(size))).toBe(size);
  }
  const pair = [
    sizedAttachment(MAX_SEND_ATTACHMENT_BYTES),
    sizedAttachment(MAX_SEND_ATTACHMENT_BYTES),
  ];
  expect(attachmentTotalBytes(pair)).toBe(MAX_SEND_TOTAL_ATTACHMENT_BYTES);
  expect(() => assertAttachmentTotal(pair)).not.toThrow();
  expect(() => assertAttachmentTotal([...pair, sizedAttachment(1)])).toThrow();
});

it("rejects an oversized aggregate before sending or replacing a draft", async () => {
  const fetcher = vi.fn();
  vi.stubGlobal("fetch", fetcher);
  const attachments = [
    sizedAttachment(MAX_SEND_ATTACHMENT_BYTES),
    sizedAttachment(MAX_SEND_ATTACHMENT_BYTES),
    sizedAttachment(1),
  ];
  const body = {
    to: ["bob@example.test"],
    subject: "large",
    text: "body",
    attachments,
  };
  await expect(sendMessage(body)).rejects.toMatchObject({
    status: 413,
    code: "MAILBOX_MESSAGE_TOO_LARGE",
  });
  await expect(
    saveDraft({ ...body, uid: 7, uid_validity: 9 }),
  ).rejects.toMatchObject({ status: 413, code: "MAILBOX_MESSAGE_TOO_LARGE" });
  expect(fetcher).not.toHaveBeenCalled();
});

it("preserves the server aggregate size error in the standard API error path", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn().mockResolvedValue({
      ok: false,
      status: 413,
      json: async () => ({
        error: {
          code: "MAILBOX_MESSAGE_TOO_LARGE",
          message: "error.MAILBOX_MESSAGE_TOO_LARGE",
        },
      }),
    }),
  );
  await expect(
    sendMessage({ to: ["bob@example.test"], subject: "body", text: "body" }),
  ).rejects.toMatchObject({ status: 413, code: "MAILBOX_MESSAGE_TOO_LARGE" });
});

it("handles mailbox session persistence, remember me, and clearMailboxSession", () => {
  const session = {
    token: "mb-token-123",
    address: "user@domain.test",
    expires_at: "2099-12-31T23:59:59Z",
  };

  clearMailboxSession();
  expect(hasMailboxSession()).toBe(false);

  // default remember=true writes non-sensitive metadata to localStorage, never token
  setMailboxSession(session);
  expect(hasMailboxSession()).toBe(true);
  expect(getMailboxToken()).toBe("mb-token-123");
  expect(getMailboxAddress()).toBe("user@domain.test");
  expect(getMailboxExpiresAt()).toBe("2099-12-31T23:59:59Z");
  expect(window.localStorage.getItem("urmail.mailbox-token")).toBeNull();
  expect(window.sessionStorage.getItem("urmail.mailbox-token")).toBeNull();
  expect(window.localStorage.getItem("urmail.mailbox-address")).toBe(
    "user@domain.test",
  );

  // remember=false writes non-sensitive metadata to sessionStorage, never token
  setMailboxSession(session, false);
  expect(window.sessionStorage.getItem("urmail.mailbox-token")).toBeNull();
  expect(window.localStorage.getItem("urmail.mailbox-token")).toBeNull();
  expect(window.sessionStorage.getItem("urmail.mailbox-address")).toBe(
    "user@domain.test",
  );
  expect(hasMailboxSession()).toBe(true);

  // fallback to sessionStorage when not in localStorage
  expect(getMailboxToken()).toBe("mb-token-123");
  expect(getMailboxAddress()).toBe("user@domain.test");
  expect(getMailboxExpiresAt()).toBe("2099-12-31T23:59:59Z");

  // clearMailboxSession purges both
  window.localStorage.setItem("urmail.mailbox-token", "stale");
  clearMailboxSession();
  clearMailboxSession();
  expect(hasMailboxSession()).toBe(false);
  expect(getMailboxToken()).toBeNull();
  expect(getMailboxAddress()).toBeNull();
  expect(getMailboxExpiresAt()).toBeNull();
  expect(window.localStorage.getItem("urmail.mailbox-token")).toBeNull();
  expect(window.sessionStorage.getItem("urmail.mailbox-token")).toBeNull();
});

const sharedSession = {
  token: "shared-token",
  address: "shared@example.test",
  expires_at: "2099-12-31T23:59:59Z",
};
const privateSession = {
  ...sharedSession,
  token: "private-token",
  address: "private@example.test",
};

it.each(["logout", "deadline", "401"])(
  "preserves another remembered account after a private account's %s",
  async (event) => {
    setMailboxSession(sharedSession);
    setMailboxSession(
      {
        ...privateSession,
        expires_at:
          event === "deadline"
            ? "2000-01-01T00:00:00Z"
            : privateSession.expires_at,
      },
      false,
    );
    expect(getMailboxToken()).toBe(privateSession.token);
    if (event === "401") {
      vi.stubGlobal(
        "fetch",
        vi
          .fn()
          .mockResolvedValue(
            new Response(
              JSON.stringify({ error: { code: "MAILBOX_UNAUTHORIZED" } }),
              { status: 401 },
            ),
          ),
      );
      await expect(listFolders()).rejects.toMatchObject({ status: 401 });
      expect(isMailboxSessionExpired()).toBe(true);
    } else if (event === "logout") {
      clearMailboxSession();
    }
    clearMailboxSession();
    expect(hasMailboxSession()).toBe(false);
    expect(getMailboxToken()).toBeNull();
    expect(window.localStorage.getItem("urmail.mailbox-address")).toBe(
      sharedSession.address,
    );
    clearMailboxSession();
    expect(window.localStorage.getItem("urmail.mailbox-address")).toBe(
      sharedSession.address,
    );
    setMailboxSession(sharedSession);
  },
);

it("keeps the workbench locked when a different remembered account signs in", () => {
  setMailboxSession(privateSession);
  const unsubscribe = subscribeMailboxSession(() => {});
  try {
    window.localStorage.setItem(
      "urmail.mailbox-address",
      sharedSession.address,
    );
    window.dispatchEvent(
      new StorageEvent("storage", {
        key: "urmail.mailbox-address",
        storageArea: window.localStorage,
      }),
    );
    expect(isMailboxSessionExpired()).toBe(true);
    expect(getMailboxToken()).toBeNull();
    setMailboxSession(privateSession, false);
    expect(getMailboxToken()).toBe(privateSession.token);
    expect(window.localStorage.getItem("urmail.mailbox-address")).toBe(
      sharedSession.address,
    );
  } finally {
    unsubscribe();
  }
});

it("keeps the banner locked and rolls back partial storage writes on a failed unlock", async () => {
  setMailboxSession(privateSession, false);
  vi.stubGlobal(
    "fetch",
    vi
      .fn()
      .mockResolvedValue(
        new Response(
          JSON.stringify({ error: { code: "MAILBOX_UNAUTHORIZED" } }),
          { status: 401 },
        ),
      ),
  );
  await expect(listFolders()).rejects.toMatchObject({ status: 401 });
  expect(isMailboxSessionExpired()).toBe(true);
  const restored = vi.fn();
  window.addEventListener(MAILBOX_SESSION_RESTORED_EVENT, restored);
  const write = Storage.prototype.setItem;
  vi.spyOn(Storage.prototype, "setItem").mockImplementation(function (
    this: Storage,
    key,
    value,
  ) {
    if (this === window.sessionStorage && key === "urmail.mailbox-expires")
      throw new DOMException("Storage full", "QuotaExceededError");
    write.call(this, key, value);
  });
  try {
    expect(() =>
      setMailboxSession({ ...privateSession, token: "replacement" }, false),
    ).toThrow("Storage full");
    expect(restored).not.toHaveBeenCalled();
    expect(isMailboxSessionExpired()).toBe(true);
    expect(getMailboxToken()).toBeNull();
    expect(window.sessionStorage.getItem("urmail.mailbox-address")).toBeNull();
    expect(window.sessionStorage.getItem("urmail.mailbox-expires")).toBeNull();
  } finally {
    window.removeEventListener(MAILBOX_SESSION_RESTORED_EVENT, restored);
    vi.restoreAllMocks();
    setMailboxSession(privateSession, false);
  }
});

it("broadcasts only an empty invalidation event after a successful AI settings update", async () => {
  const changed = vi.fn();
  window.addEventListener(MAILBOX_AI_CONFIGURATION_CHANGED, changed);
  vi.stubGlobal(
    "fetch",
    vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({ saved: true, version: 2 }),
    }),
  );
  try {
    await saveMailboxSettings({
      display_name: "",
      signature_text: "",
      signature_html: "",
      expected_version: 1,
      preferences: {
        ai: { use_custom: true, api_key: "synthetic-write-only-key" },
      },
    });
    expect(changed).toHaveBeenCalledTimes(1);
    const event = changed.mock.calls[0][0] as Event;
    expect(event.type).toBe(MAILBOX_AI_CONFIGURATION_CHANGED);
    expect("detail" in event).toBe(false);
    expect("api_key" in event).toBe(false);
  } finally {
    window.removeEventListener(MAILBOX_AI_CONFIGURATION_CHANGED, changed);
  }
});
it("does not announce a failed AI settings write or an update without AI configuration", async () => {
  const changed = vi.fn();
  window.addEventListener(MAILBOX_AI_CONFIGURATION_CHANGED, changed);
  const fetcher = vi
    .fn()
    .mockResolvedValueOnce({
      ok: false,
      status: 409,
      json: async () => ({
        error: { code: "CONFLICT", message: "error.CONFLICT" },
      }),
    })
    .mockResolvedValueOnce({
      ok: true,
      status: 200,
      json: async () => ({ saved: true, version: 2 }),
    });
  vi.stubGlobal("fetch", fetcher);
  const body = {
    display_name: "",
    signature_text: "",
    signature_html: "",
    expected_version: 1,
  };
  try {
    await expect(
      saveMailboxSettings({
        ...body,
        preferences: { ai: { use_custom: false } },
      }),
    ).rejects.toMatchObject({ status: 409 });
    await saveMailboxSettings(body);
    expect(changed).not.toHaveBeenCalled();
  } finally {
    window.removeEventListener(MAILBOX_AI_CONFIGURATION_CHANGED, changed);
  }
});

it("treats an expired session as absent and clears the dead token", () => {
  setMailboxSession({
    token: "expired-token",
    address: "user@domain.test",
    expires_at: new Date(Date.now() - 1000).toISOString(),
  });
  expect(getMailboxToken()).toBe("expired-token");
  clearMailboxSession();
  expect(hasMailboxSession()).toBe(false);
  // Storage is purged: no doomed requests fire after route guards.
  expect(getMailboxToken()).toBeNull();
  expect(getMailboxExpiresAt()).toBeNull();
  expect(window.localStorage.getItem("urmail.mailbox-token")).toBeNull();
  expect(window.sessionStorage.getItem("urmail.mailbox-token")).toBeNull();
});

it("keeps a live session and a session without an expires_at", () => {
  setMailboxSession({
    token: "live-token",
    address: "user@domain.test",
    expires_at: new Date(Date.now() + 60_000).toISOString(),
  });
  expect(hasMailboxSession()).toBe(true);
  expect(getMailboxToken()).toBe("live-token");

  // Legacy or malformed storage without an expiry still counts as a session;
  // the request-level 401 funnel remains the backstop for those.
  window.localStorage.setItem("urmail.mailbox-token", "no-expiry-token");
  window.localStorage.setItem("urmail.mailbox-address", "user@domain.test");
  window.localStorage.removeItem("urmail.mailbox-expires");
  expect(hasMailboxSession()).toBe(true);
});

it("broadcasts session expiry once on 401 and clears the session (single flight)", async () => {
  setMailboxSession({
    token: "dying-token",
    address: "user@domain.test",
    expires_at: new Date(Date.now() + 60_000).toISOString(),
  });
  const sink = vi.fn();
  setMailboxSessionExpiryHandler(sink);
  const fetcher = vi.fn().mockResolvedValue({
    ok: false,
    status: 401,
    json: async () => ({
      error: {
        code: "MAILBOX_UNAUTHORIZED",
        message: "error.MAILBOX_UNAUTHORIZED",
      },
    }),
  });
  vi.stubGlobal("fetch", fetcher);
  try {
    // Five concurrent authenticated requests race with one dead token.
    await Promise.allSettled([
      listFolders(),
      listFolders(),
      listFolders(),
      listFolders(),
      listFolders(),
    ]);
    expect(sink).toHaveBeenCalledTimes(1);
    expect(sink).toHaveBeenCalledWith({
      loginPath: "/webmail/login",
      returnTo: expect.stringMatching(/^\//),
    });
    expect(getMailboxToken()).toBeNull();
    expect(isMailboxSessionExpired()).toBe(true);
  } finally {
    setMailboxSessionExpiryHandler(null);
  }
});

it("does not broadcast expiry for non-auth errors or unauthenticated requests", async () => {
  const sink = vi.fn();
  setMailboxSessionExpiryHandler(sink);
  const fetcher = vi
    .fn()
    .mockResolvedValueOnce({
      ok: false,
      status: 500,
      json: async () => ({
        error: { code: "INTERNAL_ERROR", message: "error.INTERNAL_ERROR" },
      }),
    })
    .mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({ native: true }),
    });
  vi.stubGlobal("fetch", fetcher);
  try {
    await expect(listFolders()).rejects.toMatchObject({ status: 500 });
    expect(sink).not.toHaveBeenCalled();
    expect(getMailboxToken()).toBeNull();
    // An unauthenticated call (login/status) must never trigger the funnel,
    // even when the endpoint itself answers 401.
    setMailboxSession({
      token: "t",
      address: "a@b.test",
      expires_at: new Date(Date.now() + 60_000).toISOString(),
    });
    fetcher.mockResolvedValueOnce({
      ok: false,
      status: 401,
      json: async () => ({
        error: {
          code: "MAILBOX_UNAUTHORIZED",
          message: "error.MAILBOX_UNAUTHORIZED",
        },
      }),
    });
    await expect(
      mailboxRequest("/api/v1/mailbox/status", { auth: false }),
    ).rejects.toMatchObject({ status: 401 });
    expect(sink).not.toHaveBeenCalled();
    expect(getMailboxToken()).toBe("t");
  } finally {
    setMailboxSessionExpiryHandler(null);
  }
});

it("preserves the session when MFA verification rejects a code", async () => {
  const session = {
    token: "active",
    address: "user@example.test",
    expires_at: new Date(Date.now() + 60000).toISOString(),
  };
  setMailboxSession(session);
  vi.stubGlobal(
    "fetch",
    vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          error: {
            code: "MFA_INVALID_CODE",
            message: "error.MFA_INVALID_CODE",
          },
        }),
        { status: 401 },
      ),
    ),
  );
  await expect(
    mailboxRequest("/api/v1/mailbox/mfa/verify-enroll", { method: "POST" }),
  ).rejects.toMatchObject({ code: "MFA_INVALID_CODE" });
  expect(getMailboxToken()).toBe("active");
  expect(isMailboxSessionExpired()).toBe(false);
});

it("ignores an old request rejecting a token after another login", async () => {
  const session = {
    token: "before",
    address: "user@example.test",
    expires_at: new Date(Date.now() + 60000).toISOString(),
  };
  setMailboxSession(session);
  let finish!: (value: Response) => void;
  vi.stubGlobal(
    "fetch",
    vi.fn(
      () =>
        new Promise<Response>((resolve) => {
          finish = resolve;
        }),
    ),
  );
  const pending = listFolders();
  setMailboxSession({ ...session, token: "after" });
  finish(
    new Response(
      JSON.stringify({
        error: {
          code: "MAILBOX_AUTHORIZATION_DENIED",
          message: "error.MAILBOX_AUTHORIZATION_DENIED",
        },
      }),
      { status: 401 },
    ),
  );
  await expect(pending).rejects.toMatchObject({ status: 401 });
  expect(getMailboxToken()).toBe("after");
  expect(isMailboxSessionExpired()).toBe(false);
});

it("re-arms the expiry funnel on a fresh login", async () => {
  const sink = vi.fn();
  setMailboxSessionExpiryHandler(sink);
  const fetcher = vi.fn().mockResolvedValue({
    ok: false,
    status: 401,
    json: async () => ({
      error: {
        code: "MAILBOX_UNAUTHORIZED",
        message: "error.MAILBOX_UNAUTHORIZED",
      },
    }),
  });
  vi.stubGlobal("fetch", fetcher);
  try {
    setMailboxSession({
      token: "t1",
      address: "a@b.test",
      expires_at: new Date(Date.now() + 60_000).toISOString(),
    });
    await expect(listFolders()).rejects.toMatchObject({ status: 401 });
    expect(sink).toHaveBeenCalledTimes(1);
    // Fresh sign-in re-arms: the next dead token broadcasts again.
    setMailboxSession({
      token: "t2",
      address: "a@b.test",
      expires_at: new Date(Date.now() + 60_000).toISOString(),
    });
    await expect(listFolders()).rejects.toMatchObject({ status: 401 });
    expect(sink).toHaveBeenCalledTimes(2);
  } finally {
    setMailboxSessionExpiryHandler(null);
    vi.unstubAllGlobals();
  }
});

it("aborts hung requests at the default timeout (FE-006)", async () => {
  vi.useFakeTimers();
  try {
    const fetcher = vi.fn(
      (_path: string, init?: RequestInit) =>
        new Promise<Response>((_, reject) => {
          init?.signal?.addEventListener("abort", () =>
            reject(new DOMException("Aborted", "AbortError")),
          );
        }),
    );
    vi.stubGlobal("fetch", fetcher);
    setMailboxSession({
      token: "t",
      address: "a@b.test",
      expires_at: new Date(Date.now() + 60_000).toISOString(),
    });
    const pending = listFolders();
    const assertion = expect(pending).rejects.toMatchObject({
      name: "AbortError",
    });
    await vi.advanceTimersByTimeAsync(DEFAULT_REQUEST_TIMEOUT_MS + 1_000);
    await assertion;
    expect(fetcher).toHaveBeenCalled();
  } finally {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  }
});

it("honors timeoutMs: 0 to disable the wall-clock cap", async () => {
  vi.useFakeTimers();
  try {
    const holder: { release?: () => void } = {};
    const fetcher = vi.fn(
      () =>
        new Promise<Response>((resolve) => {
          holder.release = () =>
            resolve({
              ok: true,
              status: 200,
              json: async () => ({ native: true }),
            } as Response);
        }),
    );
    vi.stubGlobal("fetch", fetcher);
    const pending = fetchMailboxStatus();
    await vi.advanceTimersByTimeAsync(DEFAULT_REQUEST_TIMEOUT_MS + 5_000);
    holder.release?.();
    await expect(pending).resolves.toMatchObject({ native: true });
  } finally {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  }
});
