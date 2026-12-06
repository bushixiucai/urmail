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
  it("renders remember me checkbox and employee webmail link", async () => {
    render(
      <MemoryRouter>
        <LoginPage />
      </MemoryRouter>,
    );

    const webmailLink = screen.getByRole("link", {
      name: "login.switch_to_webmail",
    });
    expect(webmailLink.getAttribute("href")).toBe("/webmail/login");

    const rememberCheck = screen.getByLabelText(
      "login.remember_me",
    ) as HTMLInputElement;
    expect(rememberCheck).not.toBeNull();
    expect(rememberCheck.checked).toBe(true);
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
    expect(webmailLink.getAttribute("href")).toBe("/webmail/login");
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
        url === "/api/v1/auth/login" && mode === "two-step"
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
      if (url === "/api/v1/auth/login") {
        return new Response(
          JSON.stringify({
            mfa_required: true,
            mfa_token: "mfa-tok-1",
            telegram_push_available: true,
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
        name: "login.telegram_push_button",
      });
      // TOTP input remains usable alongside push button
      expect(screen.getByLabelText("login.mfa_code_label")).toBeTruthy();

      fireEvent.click(pushBtn);

      await waitFor(() => {
        expect(screen.getByText("login.telegram_push_waiting")).toBeTruthy();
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
      if (url === "/api/v1/auth/login") {
        return new Response(
          JSON.stringify({
            mfa_required: true,
            mfa_token: "mfa-tok-2",
            telegram_push_available: true,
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
        name: "login.telegram_push_button",
      });
      fireEvent.click(pushBtn);

      await screen.findByRole("button", {
        name: "login.telegram_push_waiting",
      });
      await vi.advanceTimersByTimeAsync(1600);

      await waitFor(() => {
        expect(screen.getByText("login.telegram_push_denied")).toBeTruthy();
      });
      expect(screen.getByLabelText("login.mfa_code_label")).toBeTruthy();
      expect(mockLogin).not.toHaveBeenCalled();
    } finally {
      vi.useRealTimers();
    }
  });
});
