import { afterEach, describe, expect, it, vi } from "vitest";
import {
  ApiRequestError,
  clearAuth,
  clearEtagCacheForTests,
  getCSRFToken,
  getSessionToken,
  parseApiErrorPayload,
  request,
  setCSRFToken,
  setSessionToken,
} from "./client";

afterEach(() => {
  vi.unstubAllGlobals();
  clearEtagCacheForTests();
  window.sessionStorage.clear();
});

describe("ETag revalidation (M4①)", () => {
  it("stores a 200 ETag payload and reuses it on 304 without re-reading the body", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ hello: "world" }), {
          status: 200,
          headers: { ETag: '"v1"' },
        }),
      )
      .mockResolvedValueOnce(new Response(null, { status: 304 }));
    vi.stubGlobal("fetch", fetchMock);

    const first = await request<{ hello: string }>("/api/v1/thing");
    expect(first).toEqual({ hello: "world" });

    const second = await request<{ hello: string }>("/api/v1/thing");
    expect(second).toEqual({ hello: "world" });

    const revalidateInit = fetchMock.mock.calls[1][1] as RequestInit;
    expect(
      (revalidateInit.headers as Record<string, string>)["If-None-Match"],
    ).toBe('"v1"');
  });

  it("replaces the cached payload when the ETag changes", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ v: 1 }), {
          status: 200,
          headers: { ETag: '"v1"' },
        }),
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ v: 2 }), {
          status: 200,
          headers: { ETag: '"v2"' },
        }),
      )
      .mockResolvedValueOnce(new Response(null, { status: 304 }));
    vi.stubGlobal("fetch", fetchMock);

    await request<{ v: number }>("/api/v1/thing");
    const fresh = await request<{ v: number }>("/api/v1/thing");
    expect(fresh).toEqual({ v: 2 });

    const third = await request<{ v: number }>("/api/v1/thing");
    expect(third).toEqual({ v: 2 });
    const thirdInit = fetchMock.mock.calls[2][1] as RequestInit;
    expect((thirdInit.headers as Record<string, string>)["If-None-Match"]).toBe(
      '"v2"',
    );
  });

  it("does not attach If-None-Match to non-GET requests", async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { ETag: '"v1"' },
      }),
    );
    vi.stubGlobal("fetch", fetchMock);

    await request("/api/v1/thing", { method: "POST", body: { x: 1 } });
    const init = fetchMock.mock.calls[0][1] as RequestInit;
    expect(
      (init.headers as Record<string, string>)["If-None-Match"],
    ).toBeUndefined();
  });
});
describe("API error contracts", () => {
  it("preserves code-only business errors", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify({ error: { code: "INVALID_PARAMS" } }), {
          status: 400,
        }),
      ),
    );
    await expect(request("/api/v1/test")).rejects.toMatchObject({
      status: 400,
      code: "INVALID_PARAMS",
    });
  });
  it("retains key and interpolation parameters", () => {
    const body = parseApiErrorPayload({
      error: { code: "QUOTA", message: "quota.exceeded", params: { limit: 3 } },
    });
    expect(body).not.toBeNull();
    expect(new ApiRequestError(403, body!)).toMatchObject({
      messageKey: "quota.exceeded",
      params: { limit: 3 },
    });
  });
  it("parseApiErrorPayload accepts the documented envelope shapes", () => {
    expect(parseApiErrorPayload({ error: { code: "" } })).toMatchObject({
      error: { code: "" },
    });
    expect(
      parseApiErrorPayload({
        error: { code: "X", details: { any: "thing" }, extra: "dropped" },
      }),
    ).toMatchObject({ error: { code: "X", details: { any: "thing" } } });
    expect(
      parseApiErrorPayload({
        error: { code: "X", params: { a: 1 } },
      })?.error.params,
    ).toEqual({ a: 1 });
  });
  it("parseApiErrorPayload rejects malformed envelopes", () => {
    expect(parseApiErrorPayload(null)).toBeNull();
    expect(parseApiErrorPayload("<html>")).toBeNull();
    expect(parseApiErrorPayload({})).toBeNull();
    expect(parseApiErrorPayload({ error: {} })).toBeNull();
    expect(parseApiErrorPayload({ error: { code: 5 } })).toBeNull();
    expect(
      parseApiErrorPayload({ error: { code: "X", message: 9 } }),
    ).toBeNull();
    expect(
      parseApiErrorPayload({ error: { code: "X", params: "nope" } }),
    ).toBeNull();
  });
  it("normalizes malformed upstream errors without exposing HTML", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(new Response("<secret>", { status: 502 })),
    );
    await expect(request("/api/v1/test")).rejects.toMatchObject({
      code: "INTERNAL_ERROR",
      status: 502,
    });
  });
  describe("credential storage and unified logout", () => {
    it("keeps tokens in memory without persisting bearer tokens to localStorage or sessionStorage", () => {
      setSessionToken("tok-local");
      setCSRFToken("csrf-local");
      expect(window.localStorage.getItem("urmail.session-token")).toBeNull();
      expect(window.localStorage.getItem("urmail.csrf-token")).toBeNull();
      expect(window.sessionStorage.getItem("urmail.session-token")).toBeNull();
      expect(window.sessionStorage.getItem("urmail.csrf-token")).toBeNull();
      expect(getSessionToken()).toBe("tok-local");
      expect(getCSRFToken()).toBe("csrf-local");

      setSessionToken("tok-temp", false);
      setCSRFToken("csrf-temp", false);
      expect(getSessionToken()).toBe("tok-temp");
      expect(getCSRFToken()).toBe("csrf-temp");
      expect(window.localStorage.getItem("urmail.session-token")).toBeNull();
      expect(window.sessionStorage.getItem("urmail.session-token")).toBeNull();
    });

    it("reads urmail_csrf cookie, injects X-CSRF-Token on non-GET, and uses credentials: include", async () => {
      document.cookie = "urmail_csrf=cookie-csrf-token; path=/";
      const fetchMock = vi
        .fn()
        .mockResolvedValue(
          new Response(JSON.stringify({ ok: true }), { status: 200 }),
        );
      vi.stubGlobal("fetch", fetchMock);

      await request("/api/v1/thing", { method: "POST", body: { a: 1 } });
      const init = fetchMock.mock.calls[0][1] as RequestInit;
      expect(init.credentials).toBe("include");
      expect((init.headers as Record<string, string>)["X-CSRF-Token"]).toBe(
        "cookie-csrf-token",
      );

      document.cookie =
        "urmail_csrf=; expires=Thu, 01 Jan 1970 00:00:00 GMT; path=/";
    });

    it("keeps the independent mailbox session when panel validation expires", () => {
      setSessionToken("expired");
      setCSRFToken("csrf");
      sessionStorage.setItem("urmail.mailbox-address", "user@example.test");
      clearAuth({ keepMailbox: true });
      expect(getSessionToken()).toBeNull();
      expect(sessionStorage.getItem("urmail.mailbox-address")).toBe(
        "user@example.test",
      );
    });

    it("clearAuth cleans in-memory tokens and any legacy storage keys", () => {
      setSessionToken("tok1");
      setCSRFToken("csrf1");
      window.localStorage.setItem("urmail.session-token", "tok1");
      window.localStorage.setItem("urmail.csrf-token", "csrf1");
      window.localStorage.setItem("urmail.mailbox-token", "mbox1");
      window.sessionStorage.setItem("urmail.session-token", "tok2");
      window.sessionStorage.setItem("urmail.csrf-token", "csrf2");
      window.sessionStorage.setItem("urmail.mailbox-token", "mbox2");

      clearAuth();

      expect(getSessionToken()).toBeNull();
      expect(getCSRFToken()).toBeNull();
      expect(window.localStorage.getItem("urmail.session-token")).toBeNull();
      expect(window.localStorage.getItem("urmail.csrf-token")).toBeNull();
      expect(window.localStorage.getItem("urmail.mailbox-token")).toBeNull();
      expect(window.sessionStorage.getItem("urmail.session-token")).toBeNull();
      expect(window.sessionStorage.getItem("urmail.csrf-token")).toBeNull();
      expect(window.sessionStorage.getItem("urmail.mailbox-token")).toBeNull();
    });
  });
});

describe("request timeout (FE-006)", () => {
  it("aborts a hung request at the default 30s cap", async () => {
    vi.useFakeTimers();
    try {
      const fetchMock = vi.fn(
        (_path: string, init?: RequestInit) =>
          new Promise<Response>((_resolve, reject) => {
            init?.signal?.addEventListener("abort", () =>
              reject(new DOMException("Aborted", "AbortError")),
            );
          }),
      );
      vi.stubGlobal("fetch", fetchMock);
      const pending = request("/api/v1/thing");
      const assertion = expect(pending).rejects.toMatchObject({
        name: "AbortError",
      });
      await vi.advanceTimersByTimeAsync(31_000);
      await assertion;
    } finally {
      vi.useRealTimers();
    }
  });

  it("honors timeoutMs: 0 to disable the cap and a caller abort wins", async () => {
    vi.useFakeTimers();
    try {
      const holder: { release?: () => void } = {};
      const fetchMock = vi.fn(
        (_path: string) =>
          new Promise<Response>((resolve) => {
            holder.release = () =>
              resolve(new Response(JSON.stringify({ ok: 1 })));
          }),
      );
      vi.stubGlobal("fetch", fetchMock);

      const noCap = request("/api/v1/thing", { timeoutMs: 0 });
      await vi.advanceTimersByTimeAsync(60_000);
      holder.release?.();
      await expect(noCap).resolves.toEqual({ ok: 1 });

      const controller = new AbortController();
      const fetchAbort = vi.fn(
        (_path: string, init?: RequestInit) =>
          new Promise<Response>((_resolve, reject) => {
            init?.signal?.addEventListener("abort", () =>
              reject(new DOMException("Aborted", "AbortError")),
            );
          }),
      );
      vi.stubGlobal("fetch", fetchAbort);
      const callerAbort = request("/api/v1/thing", {
        timeoutMs: 60_000,
        signal: controller.signal,
      });
      const assertion = expect(callerAbort).rejects.toMatchObject({
        name: "AbortError",
      });
      controller.abort();
      await assertion;
    } finally {
      vi.useRealTimers();
    }
  });

  it("emits urmail:admin-session-expired on 401 except for login/mfa endpoints", async () => {
    const expiredEvents: Event[] = [];
    const listener = (ev: Event) => expiredEvents.push(ev);
    window.addEventListener("urmail:admin-session-expired", listener);
    try {
      vi.stubGlobal(
        "fetch",
        vi.fn(
          async () =>
            new Response(JSON.stringify({ error: { code: "UNAUTHORIZED" } }), {
              status: 401,
            }),
        ),
      );

      await expect(request("/api/v1/domains")).rejects.toThrow();
      expect(expiredEvents).toHaveLength(1);

      await expect(
        request("/api/v1/auth/login", { method: "POST" }),
      ).rejects.toThrow();
      await expect(
        request("/api/v1/auth/unified-login", { method: "POST" }),
      ).rejects.toThrow();
      await expect(
        request("/api/v1/auth/mfa/verify", { method: "POST" }),
      ).rejects.toThrow();
      expect(expiredEvents).toHaveLength(1);
    } finally {
      window.removeEventListener("urmail:admin-session-expired", listener);
    }
  });

  it("does not treat a 401 STEP_UP_REQUIRED (Open API) as an expired session", async () => {
    const expiredEvents: Event[] = [];
    const listener = (ev: Event) => expiredEvents.push(ev);
    window.addEventListener("urmail:admin-session-expired", listener);
    try {
      vi.stubGlobal(
        "fetch",
        vi.fn(
          async () =>
            new Response(
              JSON.stringify({ error: { code: "STEP_UP_REQUIRED" } }),
              { status: 401 },
            ),
        ),
      );

      await expect(
        request("/api/open/v1/themes", { method: "POST" }),
      ).rejects.toMatchObject({ status: 401, code: "STEP_UP_REQUIRED" });
      expect(expiredEvents).toHaveLength(0);

      // A plain 401 (and an unparseable 401 body) still signals expiry.
      vi.stubGlobal(
        "fetch",
        vi.fn(async () => new Response("not json", { status: 401 })),
      );
      await expect(request("/api/open/v1/themes")).rejects.toThrow();
      expect(expiredEvents).toHaveLength(1);
    } finally {
      window.removeEventListener("urmail:admin-session-expired", listener);
    }
  });
});
