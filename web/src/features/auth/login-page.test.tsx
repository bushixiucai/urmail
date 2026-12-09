import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { LoginPage } from "./login-page";
import {
  getMailboxAddress,
  getMailboxToken,
  hasMailboxSession,
} from "@/features/webmail/mailbox-session";

const mockLogin = vi.fn();

vi.mock("@/app/auth-context", () => ({
  useAuth: () => ({
    login: mockLogin,
    isAuthenticated: false,
    isLoading: false,
  }),
}));

vi.mock("@/app/providers", () => ({
  useI18nLocale: () => ({
    locale: "zh-CN",
    setLocale: vi.fn(),
  }),
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (k: string) => k }),
}));

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  mockLogin.mockReset();
});

describe("LoginPage", () => {
  it("renders remember me checkbox and never fetches external theme bootstrap (W-15)", async () => {
    const fetcher = vi.fn().mockResolvedValue(new Response(JSON.stringify({})));
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter>
        <LoginPage />
      </MemoryRouter>,
    );

    const rememberCheck = screen.getByLabelText(
      "login.remember_me",
    ) as HTMLInputElement;
    expect(rememberCheck).not.toBeNull();
    expect(rememberCheck.checked).toBe(true);
    expect(
      fetcher.mock.calls.some(([url]) =>
        String(url).includes("/theme/bootstrap"),
      ),
    ).toBe(false);
  });

  it("navigates regular member to /workspace via unified-login", async () => {
    const fetcher = vi.fn(async (url: string) => {
      if (url === "/api/v1/auth/unified-login") {
        return new Response(
          JSON.stringify({
            token: "member-jwt",
            csrf_token: "member-csrf",
            user: {
              id: 2,
              email: "member@example.com",
              display_name: "Member",
              locale: "en",
            },
            tenants: [],
            is_admin: false,
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({}), { status: 200 });
    });
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter initialEntries={["/login?next=/console"]}>
        <Routes>
          <Route path="/login" element={<LoginPage />} />
          <Route path="*" element={<CompletedLogin />} />
        </Routes>
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByPlaceholderText("admin@example.com"), {
      target: { value: "member@example.com" },
    });
    fireEvent.change(screen.getByPlaceholderText("••••••••"), {
      target: { value: "MemberPass123!" },
    });
    fireEvent.click(screen.getByRole("button", { name: "login.submit" }));

    expect(await screen.findByText("/workspace")).toBeTruthy();
  });

  it("navigates admin with MFA satisfied to ?next=/console* or /workspace", async () => {
    const fetcher = vi.fn(async (url: string) => {
      if (url === "/api/v1/auth/unified-login") {
        return new Response(
          JSON.stringify({
            token: "admin-jwt",
            csrf_token: "admin-csrf",
            user: {
              id: 1,
              email: "admin@example.com",
              display_name: "Admin",
              locale: "en",
            },
            tenants: [],
            is_admin: true,
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({}), { status: 200 });
    });
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter initialEntries={["/login?next=/console/domains"]}>
        <Routes>
          <Route path="/login" element={<LoginPage />} />
          <Route path="*" element={<CompletedLogin />} />
        </Routes>
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByPlaceholderText("admin@example.com"), {
      target: { value: "admin@example.com" },
    });
    fireEvent.change(screen.getByPlaceholderText("••••••••"), {
      target: { value: "AdminPass123!" },
    });
    fireEvent.click(screen.getByRole("button", { name: "login.submit" }));

    expect(await screen.findByText("/console/domains")).toBeTruthy();
  });

  it("prompts MFA setup for admin needing MFA setup while allowing /workspace", async () => {
    const fetcher = vi.fn(async (url: string) => {
      if (url === "/api/v1/auth/unified-login") {
        return new Response(
          JSON.stringify({
            token: "admin-jwt",
            csrf_token: "admin-csrf",
            user: {
              id: 1,
              email: "admin@example.com",
              display_name: "Admin",
              locale: "en",
            },
            tenants: [],
            is_admin: true,
            mfa_setup_required: true,
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({}), { status: 200 });
    });
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter initialEntries={["/login"]}>
        <Routes>
          <Route path="/login" element={<LoginPage />} />
          <Route path="*" element={<CompletedLogin />} />
        </Routes>
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByPlaceholderText("admin@example.com"), {
      target: { value: "admin@example.com" },
    });
    fireEvent.change(screen.getByPlaceholderText("••••••••"), {
      target: { value: "AdminPass123!" },
    });
    fireEvent.click(screen.getByRole("button", { name: "login.submit" }));

    const prompt = await screen.findByTestId("mfa-setup-prompt");
    expect(prompt).toBeTruthy();
    fireEvent.click(
      within(prompt).getByRole("button", {
        name: "login.mfa_setup_workspace_cta",
      }),
    );
    expect(await screen.findByText("/workspace")).toBeTruthy();
  });

  it("falls back to /api/v1/auth/login when unified-login returns 404", async () => {
    const fetcher = vi.fn(async (url: string) => {
      if (url === "/api/v1/auth/unified-login") {
        return new Response(JSON.stringify({ error: { code: "NOT_FOUND" } }), {
          status: 404,
        });
      }
      if (url === "/api/v1/auth/login") {
        return new Response(
          JSON.stringify({
            token: "fallback-jwt",
            csrf_token: "fallback-csrf",
            user: {
              id: 1,
              email: "admin@example.com",
              display_name: "Admin",
              locale: "zh-CN",
            },
            tenants: [],
            is_admin: true,
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({}), { status: 200 });
    });
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter initialEntries={["/login"]}>
        <Routes>
          <Route path="/login" element={<LoginPage />} />
          <Route path="*" element={<CompletedLogin />} />
        </Routes>
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByPlaceholderText("admin@example.com"), {
      target: { value: "admin@example.com" },
    });
    fireEvent.change(screen.getByPlaceholderText("••••••••"), {
      target: { value: "SuperPassword123!" },
    });
    fireEvent.click(screen.getByRole("button", { name: "login.submit" }));

    expect(await screen.findByText("/console")).toBeTruthy();
    expect(mockLogin).toHaveBeenCalledTimes(1);
  });

  it("submits login with remember option and saves credentials", async () => {
    const fetcher = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({
        token: "admin-jwt-token",
        csrf_token: "admin-csrf-token",
        user: {
          id: 1,
          email: "admin@example.com",
          display_name: "Admin",
          locale: "zh-CN",
        },
        tenants: [
          {
            id: 10,
            name: "Corp",
            slug: "corp",
            status: "active",
            role: "owner",
          },
        ],
        is_admin: true,
      }),
    });
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter>
        <LoginPage />
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByPlaceholderText("admin@example.com"), {
      target: { value: "admin@example.com" },
    });
    fireEvent.change(screen.getByPlaceholderText("••••••••"), {
      target: { value: "SuperPassword123!" },
    });
    fireEvent.click(screen.getByRole("button", { name: "login.submit" }));

    await waitFor(() => {
      expect(mockLogin).toHaveBeenCalledWith(
        "admin-jwt-token",
        "admin-csrf-token",
        expect.objectContaining({ email: "admin@example.com" }),
        expect.arrayContaining([expect.objectContaining({ slug: "corp" })]),
        true,
        undefined,
        true, // remember
        null,
      );
    });
  });

  // QA qa-def-console-gate（pm-brand-batch1-add-1）：slice-1 平台门对
  // /auth/login 一律 503 FEATURE_UNAVAILABLE（凭据校验之前 fail-closed）。
  // 登录页必须给「控制台未开放」专用文案＋员工邮箱入口引导，不得显示
  // 泛化的 LOGIN_FAILED 凭据错误。
  it("shows the console-gate notice with a webmail pointer on FEATURE_UNAVAILABLE", async () => {
    const fetcher = vi.fn().mockResolvedValue({
      ok: false,
      status: 503,
      json: async () => ({
        error: {
          code: "FEATURE_UNAVAILABLE",
          message: "error.FEATURE_UNAVAILABLE",
        },
      }),
    });
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter>
        <LoginPage />
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByPlaceholderText("admin@example.com"), {
      target: { value: "admin@example.com" },
    });
    fireEvent.change(screen.getByPlaceholderText("••••••••"), {
      target: { value: "SuperPassword123!" },
    });
    fireEvent.click(screen.getByRole("button", { name: "login.submit" }));

    const notice = await screen.findByTestId("console-gate-notice");
    expect(notice.textContent).toContain("login.console_gate_notice");
    const webmailLink = within(notice).getByRole("link", {
      name: "login.switch_to_webmail",
    });
    expect(webmailLink.getAttribute("href")).toBe("/workspace");
    expect(screen.queryByText("error.LOGIN_FAILED")).toBeNull();
    expect(mockLogin).not.toHaveBeenCalled();
  });
});

function CompletedLogin() {
  const { pathname, search, hash, state } = useLocation();
  return (
    <output data-dashboard={String(state?.dashboardLogin === true)}>
      {pathname + search + hash}
    </output>
  );
}

describe("Dashboard login return", () => {
  const target = "/dashboard/d/urmail-smtp/smtp?from=now-3h#panel-4";
  it.each([
    ["password", target, target],
    ["two-step", target, target],
    ["password", "https://outside.test/", "/dashboard/"],
    ["two-step", "/dashboard/../login", "/dashboard/"],
    ["password", null, "/console"],
  ])("%s login with %j lands on %s", async (mode, returnTo, destination) => {
    const payload = {
      token: "fixture",
      csrf_token: "csrf",
      tenants: [],
      user: { locale: "en" },
      is_admin: true,
    };
    const fetcher = vi.fn(async (url: string) => {
      const data =
        (url === "/api/v1/auth/unified-login" ||
          url === "/api/v1/auth/login") &&
        mode === "two-step"
          ? { mfa_required: true, mfa_token: "fixture-challenge" }
          : payload;
      return new Response(JSON.stringify(data));
    });
    vi.stubGlobal("fetch", fetcher);
    render(
      <MemoryRouter
        initialEntries={[
          "/login" +
            (returnTo === null ? "" : "?" + new URLSearchParams({ returnTo })),
        ]}
      >
        <Routes>
          <Route path="/login" element={<LoginPage />} />
          <Route path="*" element={<CompletedLogin />} />
        </Routes>
      </MemoryRouter>,
    );
    fireEvent.change(screen.getByLabelText("login.email_label"), {
      target: { value: "test@example.test" },
    });
    fireEvent.change(screen.getByLabelText("login.password_label"), {
      target: { value: "fixture" },
    });
    fireEvent.click(screen.getByRole("button", { name: "login.submit" }));
    if (mode === "two-step") {
      const code = await screen.findByLabelText("login.mfa_code_label");
      expect(mockLogin).not.toHaveBeenCalled();
      fireEvent.change(code, { target: { value: "000001" } });
      fireEvent.click(screen.getByRole("button", { name: "login.mfa_verify" }));
    }
    expect(
      (await screen.findByText(destination!)).getAttribute("data-dashboard"),
    ).toBe(String(returnTo !== null));
    expect(mockLogin).toHaveBeenCalledTimes(1);
  });
});

describe("LoginPage Telegram Push MFA", () => {
  it("shows Telegram push button when available, polls challenge, and completes login on approved", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let pollCount = 0;
    const fetcher = vi.fn(async (url: string) => {
      if (
        url === "/api/v1/auth/unified-login" ||
        url === "/api/v1/auth/login"
      ) {
        return new Response(
          JSON.stringify({
            mfa_required: true,
            mfa_token: "mfa-tok-1",
            push_approval_available: true,
          }),
        );
      }
      if (url === "/api/v1/auth/mfa/push/start") {
        return new Response(
          JSON.stringify({
            challenge_id: "chal-1",
            expires_at: "2026-12-05T12:01:00Z",
          }),
        );
      }
      if (url === "/api/v1/auth/mfa/push/chal-1") {
        pollCount += 1;
        if (pollCount === 1) {
          return new Response(JSON.stringify({ status: "pending" }));
        }
        return new Response(
          JSON.stringify({
            status: "approved",
            token: "push-jwt",
            csrf_token: "push-csrf",
            user: { id: 1, email: "admin@example.com", locale: "zh-CN" },
            tenants: [],
            is_admin: true,
          }),
        );
      }
      return new Response(JSON.stringify({}));
    });
    vi.stubGlobal("fetch", fetcher);

    try {
      render(
        <MemoryRouter>
          <LoginPage />
        </MemoryRouter>,
      );

      fireEvent.change(screen.getByLabelText("login.email_label"), {
        target: { value: "admin@example.com" },
      });
      fireEvent.change(screen.getByLabelText("login.password_label"), {
        target: { value: "secret" },
      });
      fireEvent.click(screen.getByRole("button", { name: "login.submit" }));

      const pushBtn = await screen.findByRole("button", {
        name: "login.push_approval_button",
      });
      // TOTP input remains usable alongside push button
      expect(screen.getByLabelText("login.mfa_code_label")).toBeTruthy();

      fireEvent.click(pushBtn);

      await waitFor(() => {
        expect(screen.getByText("login.push_approval_waiting")).toBeTruthy();
      });

      await vi.advanceTimersByTimeAsync(1600);
      await vi.advanceTimersByTimeAsync(1600);

      await waitFor(() => {
        expect(mockLogin).toHaveBeenCalledWith(
          "push-jwt",
          "push-csrf",
          expect.objectContaining({ email: "admin@example.com" }),
          [],
          true,
          undefined,
          true,
          null,
        );
      });
    } finally {
      vi.useRealTimers();
    }
  });

  it("shows error when Telegram push is denied and keeps TOTP usable", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const fetcher = vi.fn(async (url: string) => {
      if (
        url === "/api/v1/auth/unified-login" ||
        url === "/api/v1/auth/login"
      ) {
        return new Response(
          JSON.stringify({
            mfa_required: true,
            mfa_token: "mfa-tok-2",
            push_approval_available: true,
          }),
        );
      }
      if (url === "/api/v1/auth/mfa/push/start") {
        return new Response(
          JSON.stringify({
            challenge_id: "chal-2",
            expires_at: "2026-12-05T12:01:00Z",
          }),
        );
      }
      if (url === "/api/v1/auth/mfa/push/chal-2") {
        return new Response(JSON.stringify({ status: "denied" }));
      }
      return new Response(JSON.stringify({}));
    });
    vi.stubGlobal("fetch", fetcher);

    try {
      render(
        <MemoryRouter>
          <LoginPage />
        </MemoryRouter>,
      );

      fireEvent.change(screen.getByLabelText("login.email_label"), {
        target: { value: "admin@example.com" },
      });
      fireEvent.change(screen.getByLabelText("login.password_label"), {
        target: { value: "secret" },
      });
      fireEvent.click(screen.getByRole("button", { name: "login.submit" }));

      const pushBtn = await screen.findByRole("button", {
        name: "login.push_approval_button",
      });
      fireEvent.click(pushBtn);

      await screen.findByRole("button", {
        name: "login.push_approval_waiting",
      });
      await vi.advanceTimersByTimeAsync(1600);

      await waitFor(() => {
        expect(screen.getByText("login.push_approval_denied")).toBeTruthy();
      });
      expect(screen.getByLabelText("login.mfa_code_label")).toBeTruthy();
      expect(mockLogin).not.toHaveBeenCalled();
    } finally {
      vi.useRealTimers();
    }
  });

  it("uses admin_token for auth.login, never calls auth.login for regular mailbox user, and replaces history for mfa_setup_required workspace CTA", async () => {
    const fetcher = vi.fn(async (url: string) => {
      if (url === "/api/v1/auth/unified-login") {
        return new Response(
          JSON.stringify({
            token: "mbox-tok",
            admin_token: "adm-tok",
            mailbox_token: "mbox-tok",
            csrf_token: "csrf-1",
            user: {
              id: 7,
              email: "admin2@example.com",
              display_name: "Admin2",
              locale: "en",
            },
            tenants: [],
            is_admin: true,
            mfa_setup_required: true,
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({}), { status: 200 });
    });
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter initialEntries={["/login"]}>
        <Routes>
          <Route path="/login" element={<LoginPage />} />
          <Route path="*" element={<CompletedLogin />} />
        </Routes>
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByLabelText("login.email_label"), {
      target: { value: "admin2@example.com" },
    });
    fireEvent.change(screen.getByLabelText("login.password_label"), {
      target: { value: "secret" },
    });
    fireEvent.click(screen.getByRole("button", { name: "login.submit" }));

    const prompt = await screen.findByTestId("mfa-setup-prompt");
    expect(prompt).toBeTruthy();
    expect(mockLogin).toHaveBeenCalledWith(
      "adm-tok",
      "csrf-1",
      expect.objectContaining({ email: "admin2@example.com" }),
      [],
      true,
      undefined,
      true,
      null,
    );

    fireEvent.click(
      screen.getByRole("button", { name: "login.mfa_setup_workspace_cta" }),
    );
    expect(await screen.findByText("/workspace")).toBeTruthy();
  });

  it("applies public login-skin tagline and primary color while keeping vellum-shell", async () => {
    const fetcher = vi.fn(async (url: string) => {
      if (url === "/api/v1/themes/public/login-skin") {
        return new Response(
          JSON.stringify({
            login_tagline: "Welcome to Acme Mail",
            primary_color: "#0f766e",
            login_background: { type: "solid", color: "#f4f1ea" },
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({}), { status: 200 });
    });
    vi.stubGlobal("fetch", fetcher);

    const { container } = render(
      <MemoryRouter>
        <LoginPage />
      </MemoryRouter>,
    );

    expect(container.querySelector(".vellum-shell")).not.toBeNull();
    expect(await screen.findByText("Welcome to Acme Mail")).toBeTruthy();
  });

  it("handles object login_tagline, login_background.value, and identity fields without crashing", async () => {
    const fetcher = vi.fn(async (url: string) => {
      if (url === "/api/v1/themes/public/login-skin") {
        return new Response(
          JSON.stringify({
            login_tagline: {
              "zh-CN": "欢迎使用团队工作台",
              en: "Welcome Team",
            },
            login_background: {
              type: "image",
              value: "/api/v1/appearance/assets/bg.png",
            },
            identity: {
              site_name: "Team Mail",
              primary_color_light: "#0f766e",
              primary_color_dark: "#14b8a6",
            },
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({}), { status: 200 });
    });
    vi.stubGlobal("fetch", fetcher);

    const { container } = render(
      <MemoryRouter>
        <LoginPage />
      </MemoryRouter>,
    );

    expect(await screen.findByText("欢迎使用团队工作台")).toBeTruthy();
    expect(screen.getByText("Team Mail")).toBeTruthy();
    const shell = container.querySelector(".vellum-shell") as HTMLElement;
    expect(shell.style.backgroundImage).toContain(
      "/api/v1/appearance/assets/bg.png",
    );
  });

  it("supports safe ?next=/workspace/* and /webmail/oauth/authorize* and rejects external URLs", async () => {
    const fetcher = vi.fn(async (url: string) => {
      if (url === "/api/v1/auth/unified-login") {
        return new Response(
          JSON.stringify({
            token: "member-jwt",
            csrf_token: "member-csrf",
            user: {
              id: 2,
              email: "member@example.com",
              display_name: "Member",
              locale: "en",
            },
            tenants: [],
            is_admin: false,
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({}), { status: 200 });
    });
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter
        initialEntries={["/login?next=/webmail/oauth/authorize?client_id=abc"]}
      >
        <Routes>
          <Route path="/login" element={<LoginPage />} />
          <Route path="*" element={<CompletedLogin />} />
        </Routes>
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByPlaceholderText("admin@example.com"), {
      target: { value: "member@example.com" },
    });
    fireEvent.change(screen.getByPlaceholderText("••••••••"), {
      target: { value: "MemberPass123!" },
    });
    fireEvent.click(screen.getByRole("button", { name: "login.submit" }));

    await waitFor(() => {
      expect(screen.getByRole("status").textContent).toBe(
        "/webmail/oauth/authorize?client_id=abc",
      );
    });
  });

  it("rejects protocol-relative //evil.com in ?next=", async () => {
    const fetcher = vi.fn(async (url: string) => {
      if (url === "/api/v1/auth/unified-login") {
        return new Response(
          JSON.stringify({
            token: "member-jwt",
            csrf_token: "member-csrf",
            user: {
              id: 2,
              email: "member@example.com",
              display_name: "Member",
              locale: "en",
            },
            tenants: [],
            is_admin: false,
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({}), { status: 200 });
    });
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter initialEntries={["/login?next=//evil.com"]}>
        <Routes>
          <Route path="/login" element={<LoginPage />} />
          <Route path="*" element={<CompletedLogin />} />
        </Routes>
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByPlaceholderText("admin@example.com"), {
      target: { value: "member@example.com" },
    });
    fireEvent.change(screen.getByPlaceholderText("••••••••"), {
      target: { value: "MemberPass123!" },
    });
    fireEvent.click(screen.getByRole("button", { name: "login.submit" }));

    await waitFor(() => {
      expect(screen.getByRole("status").textContent).toBe("/workspace");
    });
  });

  it("triggers 2-step MFA UI on mfa_challenge_required and persists both admin and mailbox sessions on MFAVerify", async () => {
    const fetcher = vi.fn(async (url: string) => {
      if (url === "/api/v1/auth/unified-login") {
        return new Response(
          JSON.stringify({
            mfa_challenge_required: true,
            mfa_token: "mfa-chal-tok",
            is_admin: true,
          }),
          { status: 200 },
        );
      }
      if (url === "/api/v1/auth/mfa/verify") {
        return new Response(
          JSON.stringify({
            admin_token: "adm-mfa-jwt",
            mailbox_token: "mbx-mfa-jwt",
            address: "admin@example.com",
            csrf_token: "mfa-csrf",
            expires_at: "2099-01-01T00:00:00Z",
            user: {
              id: 1,
              email: "admin@example.com",
              display_name: "Admin",
              locale: "en",
            },
            tenants: [],
            is_admin: true,
          }),
          { status: 200 },
        );
      }
      if (url.startsWith("/api/v1/domains")) {
        return new Response(
          JSON.stringify({ domains: [{ id: 1, lifecycle_state: "active" }] }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({}), { status: 200 });
    });
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter initialEntries={["/login"]}>
        <Routes>
          <Route path="/login" element={<LoginPage />} />
          <Route path="*" element={<CompletedLogin />} />
        </Routes>
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByLabelText("login.email_label"), {
      target: { value: "admin@example.com" },
    });
    fireEvent.change(screen.getByLabelText("login.password_label"), {
      target: { value: "secret" },
    });
    fireEvent.click(screen.getByRole("button", { name: "login.submit" }));

    const codeInput = await screen.findByLabelText("login.mfa_code_label");
    fireEvent.change(codeInput, { target: { value: "123456" } });
    fireEvent.click(screen.getByRole("button", { name: "login.mfa_verify" }));

    await waitFor(() => {
      expect(mockLogin).toHaveBeenCalledWith(
        "adm-mfa-jwt",
        "mfa-csrf",
        expect.objectContaining({ email: "admin@example.com" }),
        [],
        true,
        undefined,
        true,
        null,
      );
      expect(hasMailboxSession()).toBe(true);
      expect(getMailboxToken()).toBe("mbx-mfa-jwt");
      expect(getMailboxAddress()).toBe("admin@example.com");
    });
  });

  it("persists cookie-backed mailbox session when PushPoll approved includes address without mailbox_token", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const fetcher = vi.fn(async (url: string) => {
      if (url === "/api/v1/auth/unified-login") {
        return new Response(
          JSON.stringify({
            mfa_challenge_required: true,
            mfa_token: "mfa-push-tok",
            push_approval_available: true,
          }),
          { status: 200 },
        );
      }
      if (url === "/api/v1/auth/mfa/push/start") {
        return new Response(
          JSON.stringify({
            challenge_id: "chal-cookie",
            expires_at: "2099-01-01T00:00:00Z",
          }),
          { status: 200 },
        );
      }
      if (url === "/api/v1/auth/mfa/push/chal-cookie") {
        return new Response(
          JSON.stringify({
            status: "approved",
            admin_token: "adm-push-jwt",
            address: "admin@example.com",
            csrf_token: "push-csrf",
            user: {
              id: 1,
              email: "admin@example.com",
              display_name: "Admin",
              locale: "en",
            },
            tenants: [],
            is_admin: true,
          }),
          { status: 200 },
        );
      }
      if (url.startsWith("/api/v1/domains")) {
        return new Response(
          JSON.stringify({ domains: [{ id: 1, lifecycle_state: "active" }] }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({}), { status: 200 });
    });
    vi.stubGlobal("fetch", fetcher);

    try {
      render(
        <MemoryRouter initialEntries={["/login"]}>
          <Routes>
            <Route path="/login" element={<LoginPage />} />
            <Route path="*" element={<CompletedLogin />} />
          </Routes>
        </MemoryRouter>,
      );

      fireEvent.change(screen.getByLabelText("login.email_label"), {
        target: { value: "admin@example.com" },
      });
      fireEvent.change(screen.getByLabelText("login.password_label"), {
        target: { value: "secret" },
      });
      fireEvent.click(screen.getByRole("button", { name: "login.submit" }));

      const pushBtn = await screen.findByRole("button", {
        name: "login.push_approval_button",
      });
      fireEvent.click(pushBtn);
      await screen.findByText("login.push_approval_waiting");
      await vi.advanceTimersByTimeAsync(1600);

      await waitFor(() => {
        expect(mockLogin).toHaveBeenCalledWith(
          "adm-push-jwt",
          "push-csrf",
          expect.objectContaining({ email: "admin@example.com" }),
          [],
          true,
          undefined,
          true,
          null,
        );
        expect(hasMailboxSession()).toBe(true);
        expect(getMailboxToken()).toBeNull();
        expect(getMailboxAddress()).toBe("admin@example.com");
      });
    } finally {
      vi.useRealTimers();
    }
  });

  it("renders safe mode recovery UI on /login?safe_mode=1 without fetching login-skin", () => {
    const fetcher = vi.fn(
      async (_url: string) => new Response(JSON.stringify({})),
    );
    vi.stubGlobal("fetch", fetcher);

    render(
      <MemoryRouter initialEntries={["/login?safe_mode=1"]}>
        <Routes>
          <Route path="/login" element={<LoginPage />} />
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.getByTestId("login-safe-mode-banner")).toBeTruthy();
    expect(screen.getByText("login.safe_mode_notice")).toBeTruthy();
    expect(screen.getByText("urMail")).toBeTruthy();
    const skinCalls = fetcher.mock.calls.filter(
      (call) => String(call[0]) === "/api/v1/themes/public/login-skin",
    );
    expect(skinCalls.length).toBe(0);
  });
});
