import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Routes, Route, useLocation } from "react-router-dom";
import { MailboxLoginPage } from "./mailbox-login-page";
import {
  clearMailboxSession,
  getMailboxToken,
  setMailboxSession,
} from "./mailbox-api";

// Probe route exposing the exact query the login hop landed with, so the
// #174 O1 brand-carry tests can assert the merged target precisely.
function InboxProbe() {
  const loc = useLocation();
  return <div data-testid="inbox-landing" data-search={loc.search} />;
}

function landingSearch(): string {
  const el = document.querySelector('[data-testid="inbox-landing"]');
  return el?.getAttribute("data-search") ?? "<landing not mounted>";
}

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (k: string) => k }),
}));

vi.mock("./use-mailbox-native", () => ({
  useMailboxNative: () => ({ native: true, loaded: true }),
}));

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  clearMailboxSession();
  window.localStorage.clear();
  window.sessionStorage.clear();
});

describe("mailbox login", () => {
  it("posts email+password to mailbox session and stores the bearer", async () => {
    const fetcher = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({
        token: "mbox-token",
        expires_at: "2099-01-01T00:00:00Z",
        address: "user@example.test",
      }),
    });
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter>
        <MailboxLoginPage />
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByLabelText("page.webmail.field_email"), {
      target: { value: "user@example.test" },
    });
    fireEvent.change(screen.getByLabelText("page.webmail.field_password"), {
      target: { value: "secret-pass" },
    });
    fireEvent.click(
      screen.getByRole("button", { name: "page.webmail.login_submit" }),
    );

    await waitFor(() =>
      expect(fetcher).toHaveBeenCalledWith(
        "/api/v1/mailbox/session",
        expect.objectContaining({
          method: "POST",
          credentials: "include",
        }),
      ),
    );
    // The mounted page fires its branding GET first (usePublicBrand), so the
    // real login call is identified by method+target, not by call order.
    const loginCall = fetcher.mock.calls.find(
      ([url, init]) =>
        url === "/api/v1/mailbox/session" && init?.method === "POST",
    );
    if (!loginCall) throw new Error("mailbox session POST was not issued");
    const body = JSON.parse(loginCall[1].body as string);
    expect(body).toEqual({
      email: "user@example.test",
      password: "secret-pass",
      remember: false,
    });
    expect(getMailboxToken()).toBe("mbox-token");
    expect(window.sessionStorage.getItem("urmail.mailbox-token")).toBeNull();
    expect(window.localStorage.getItem("urmail.mailbox-token")).toBeNull();
    expect(window.sessionStorage.getItem("urmail.mailbox-address")).toBe(
      "user@example.test",
    );
  });

  it("renders switch to admin link and remembers login when checkbox checked", async () => {
    const fetcher = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({
        token: "mbox-token-remembered",
        expires_at: "2099-01-01T00:00:00Z",
        address: "user@example.test",
      }),
    });
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter>
        <MailboxLoginPage />
      </MemoryRouter>,
    );

    const adminLink = screen.getByRole("link", {
      name: "page.webmail.switch_to_admin",
    });
    expect(adminLink.getAttribute("href")).toBe("/console/login");

    const rememberCheck = screen.getByLabelText("login.remember_me");
    expect(rememberCheck).not.toBeNull();
    fireEvent.click(rememberCheck);

    fireEvent.change(screen.getByLabelText("page.webmail.field_email"), {
      target: { value: "user@example.test" },
    });
    fireEvent.change(screen.getByLabelText("page.webmail.field_password"), {
      target: { value: "secret-pass" },
    });
    fireEvent.click(
      screen.getByRole("button", { name: "page.webmail.login_submit" }),
    );

    await waitFor(() => {
      expect(getMailboxToken()).toBe("mbox-token-remembered");
    });
    expect(window.localStorage.getItem("urmail.mailbox-token")).toBeNull();
    expect(window.localStorage.getItem("urmail.mailbox-address")).toBe(
      "user@example.test",
    );
    // Remember also reaches the API so the backend can extend the TTL.
    // Same method+target selection: the branding GET owns calls[0].
    const loginCall = fetcher.mock.calls.find(
      ([url, init]) =>
        url === "/api/v1/mailbox/session" && init?.method === "POST",
    );
    if (!loginCall) throw new Error("mailbox session POST was not issued");
    const body = JSON.parse(loginCall[1].body as string);
    expect(body).toMatchObject({ remember: true });
  });

  it("returns to the ?next= webmail route after sign-in", async () => {
    const fetcher = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({
        token: "mbox-token-next",
        expires_at: "2099-01-01T00:00:00Z",
        address: "user@example.test",
      }),
    });
    vi.stubGlobal("fetch", fetcher);
    const target = "/webmail/inbox?folder=b64.SU5CT1g";

    render(
      <MemoryRouter
        initialEntries={[`/webmail/login?next=${encodeURIComponent(target)}`]}
      >
        <Routes>
          <Route path="/webmail/login" element={<MailboxLoginPage />} />
          <Route
            path="/webmail/inbox"
            element={<div data-testid="inbox-landing" />}
          />
        </Routes>
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByLabelText("page.webmail.field_email"), {
      target: { value: "user@example.test" },
    });
    fireEvent.change(screen.getByLabelText("page.webmail.field_password"), {
      target: { value: "secret-pass" },
    });
    fireEvent.click(
      screen.getByRole("button", { name: "page.webmail.login_submit" }),
    );

    await waitFor(() =>
      expect(screen.getByTestId("inbox-landing")).toBeTruthy(),
    );
  });

  it("ignores off-app ?next= targets (open-redirect guard)", async () => {
    const fetcher = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({
        token: "mbox-token-next",
        expires_at: "2099-01-01T00:00:00Z",
        address: "user@example.test",
      }),
    });
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter
        initialEntries={[
          `/webmail/login?next=${encodeURIComponent("https://evil.example.test/steal")}`,
        ]}
      >
        <Routes>
          <Route path="/webmail/login" element={<MailboxLoginPage />} />
          <Route
            path="/webmail/inbox"
            element={<div data-testid="inbox-landing" />}
          />
        </Routes>
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByLabelText("page.webmail.field_email"), {
      target: { value: "user@example.test" },
    });
    fireEvent.change(screen.getByLabelText("page.webmail.field_password"), {
      target: { value: "secret-pass" },
    });
    fireEvent.click(
      screen.getByRole("button", { name: "page.webmail.login_submit" }),
    );

    await waitFor(() =>
      expect(screen.getByTestId("inbox-landing")).toBeTruthy(),
    );
  });

  // #174 O1: a brand link opened from the logged-out state must land the
  // freshly signed-in user on the SAME brand (default path keeps ?brand=).
  it("carries ?brand= into the default landing after sign-in (#174 O1)", async () => {
    const fetcher = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({
        token: "mbox-token-o1",
        expires_at: "2099-01-01T00:00:00Z",
        address: "user@example.test",
      }),
    });
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter initialEntries={["/webmail/login?brand=pixel174"]}>
        <Routes>
          <Route path="/webmail/login" element={<MailboxLoginPage />} />
          <Route path="/webmail/inbox" element={<InboxProbe />} />
        </Routes>
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByLabelText("page.webmail.field_email"), {
      target: { value: "user@example.test" },
    });
    fireEvent.change(screen.getByLabelText("page.webmail.field_password"), {
      target: { value: "secret-pass" },
    });
    fireEvent.click(
      screen.getByRole("button", { name: "page.webmail.login_submit" }),
    );

    await waitFor(() => expect(landingSearch()).toBe("?brand=pixel174"));
  });

  // #174 O1 + REVIEW-FE-008 combined: a legal in-app ?next= keeps its own
  // query parameters and gains the current brand; nothing else changes.
  it("merges ?brand= into a legal ?next= target preserving its other params", async () => {
    const fetcher = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({
        token: "mbox-token-o1-next",
        expires_at: "2099-01-01T00:00:00Z",
        address: "user@example.test",
      }),
    });
    vi.stubGlobal("fetch", fetcher);
    const target = "/webmail/inbox?folder=b64.SU5CT1g&x=1";

    render(
      <MemoryRouter
        initialEntries={[
          `/webmail/login?next=${encodeURIComponent(target)}&brand=pixel174`,
        ]}
      >
        <Routes>
          <Route path="/webmail/login" element={<MailboxLoginPage />} />
          <Route path="/webmail/inbox" element={<InboxProbe />} />
        </Routes>
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByLabelText("page.webmail.field_email"), {
      target: { value: "user@example.test" },
    });
    fireEvent.change(screen.getByLabelText("page.webmail.field_password"), {
      target: { value: "secret-pass" },
    });
    fireEvent.click(
      screen.getByRole("button", { name: "page.webmail.login_submit" }),
    );

    await waitFor(() => {
      const params = new URLSearchParams(landingSearch());
      expect(params.get("folder")).toBe("b64.SU5CT1g");
      expect(params.get("x")).toBe("1");
      expect(params.get("brand")).toBe("pixel174");
    });
  });

  // No brand in play → the landing must stay exactly the pre-O1 default.
  it("keeps the brandless default landing when no brand is present", async () => {
    const fetcher = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({
        token: "mbox-token-o1-plain",
        expires_at: "2099-01-01T00:00:00Z",
        address: "user@example.test",
      }),
    });
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter initialEntries={["/webmail/login"]}>
        <Routes>
          <Route path="/webmail/login" element={<MailboxLoginPage />} />
          <Route path="/webmail/inbox" element={<InboxProbe />} />
        </Routes>
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByLabelText("page.webmail.field_email"), {
      target: { value: "user@example.test" },
    });
    fireEvent.change(screen.getByLabelText("page.webmail.field_password"), {
      target: { value: "secret-pass" },
    });
    fireEvent.click(
      screen.getByRole("button", { name: "page.webmail.login_submit" }),
    );

    await waitFor(() => expect(landingSearch()).toBe(""));
  });

  // The open-redirect guard must keep holding while the brand still applies.
  it("rejects an off-app ?next= yet still lands branded via the default path", async () => {
    const fetcher = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({
        token: "mbox-token-o1-guard",
        expires_at: "2099-01-01T00:00:00Z",
        address: "user@example.test",
      }),
    });
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter
        initialEntries={[
          `/webmail/login?next=${encodeURIComponent("https://evil.example.test/steal")}&brand=pixel174`,
        ]}
      >
        <Routes>
          <Route path="/webmail/login" element={<MailboxLoginPage />} />
          <Route path="/webmail/inbox" element={<InboxProbe />} />
        </Routes>
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByLabelText("page.webmail.field_email"), {
      target: { value: "user@example.test" },
    });
    fireEvent.change(screen.getByLabelText("page.webmail.field_password"), {
      target: { value: "secret-pass" },
    });
    fireEvent.click(
      screen.getByRole("button", { name: "page.webmail.login_submit" }),
    );

    await waitFor(() => expect(landingSearch()).toBe("?brand=pixel174"));
  });

  // The session-present <Navigate> hop honours the brand link too.
  it("keeps ?brand= on the session-present redirect without any login call", async () => {
    // The mounted page still fires its branding GET; answer it so the
    // render settles — the assertion is that no mailbox session POST
    // happens (no re-login) on this hop.
    const fetcher = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({ brand: null }),
    });
    vi.stubGlobal("fetch", fetcher);
    setMailboxSession({
      token: "pre-existing",
      address: "existing@example.test",
      expires_at: "2099-01-01T00:00:00Z",
    });
    window.sessionStorage.setItem(
      "urmail.mailbox-address",
      "user@example.test",
    );

    render(
      <MemoryRouter initialEntries={["/webmail/login?brand=pixel174"]}>
        <Routes>
          <Route path="/webmail/login" element={<MailboxLoginPage />} />
          <Route path="/webmail/inbox" element={<InboxProbe />} />
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => expect(landingSearch()).toBe("?brand=pixel174"));
    expect(
      fetcher.mock.calls.some((c) =>
        String(c[0]).includes("/api/v1/mailbox/session"),
      ),
    ).toBe(false);
  });

  it("applies login skin tokens from /api/v1/themes/public/login-skin and cleans up on unmount", async () => {
    const fetcher = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.startsWith("/api/v1/themes/public/login-skin")) {
        return {
          ok: true,
          status: 200,
          json: async () => ({
            skin: { theme_type: "skin" },
            tokens: {
              light: { "--vellum-ground": "#fdfbf7" },
              dark: { "--vellum-ground": "#141416" },
            },
          }),
        };
      }
      return {
        ok: true,
        status: 200,
        json: async () => ({ brand: null }),
      };
    });
    vi.stubGlobal("fetch", fetcher);

    const { unmount } = render(
      <MemoryRouter initialEntries={["/webmail/login?domain=example.test"]}>
        <MailboxLoginPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      const styleEl = document.getElementById("urmail-login-skin-tokens");
      expect(styleEl).not.toBeNull();
      expect(styleEl?.textContent).toContain("--vellum-ground: #fdfbf7;");
      expect(styleEl?.textContent).toContain("--vellum-ground: #141416;");
    });

    expect(fetcher.mock.calls[0]?.[0]).toBe("/api/v1/branding");
    expect(fetcher).toHaveBeenCalledWith(
      "/api/v1/themes/public/login-skin?domain=example.test",
      expect.objectContaining({ method: "GET" }),
    );

    unmount();
    expect(document.getElementById("urmail-login-skin-tokens")).toBeNull();
  });
});
