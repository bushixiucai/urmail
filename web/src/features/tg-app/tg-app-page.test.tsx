import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { TgAppPage } from "./tg-app-page";

const sdkMocks = vi.hoisted(() => ({
  loadTelegramSDK: vi.fn(),
  getTelegramWebApp: vi.fn(),
  hapticSuccess: vi.fn(),
}));

vi.mock("./telegram-sdk", () => sdkMocks);

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (_key: string, opts?: { defaultValue?: string }) =>
      opts?.defaultValue ?? _key,
  }),
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    err instanceof Error ? err.message : "error",
}));

describe("TgAppPage", () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    sdkMocks.loadTelegramSDK.mockResolvedValue({
      initData: "auth_date=1796459000&user=%7B%22id%22%3A5131924767%7D&hash=abc",
      ready: vi.fn(),
      expand: vi.fn(),
    });
    sdkMocks.getTelegramWebApp.mockReturnValue(null);
  });

  afterEach(() => {
    cleanup();
    globalThis.fetch = originalFetch;
    vi.clearAllMocks();
  });

  it("walks unbound user through bind preview and explicit confirmation into inbox", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/v1/tg-app/auth") {
        return new Response(
          JSON.stringify({
            token: "urmt_test_token",
            expires_at: "2026-12-05T17:00:00Z",
            telegram_user: { id: 5131924767, username: "tiger" },
            bindings: [],
          }),
          { status: 200 },
        );
      }
      if (url === "/api/v1/tg-app/bind/preview") {
        return new Response(
          JSON.stringify({
            mode: "credentials",
            kind: "mailbox",
            confirm_token: "confirm_123",
            mailbox_id: 1,
            mailbox_address: "tiger@urmail.cn",
            expires_at: "2026-12-05T16:35:00Z",
          }),
          { status: 200 },
        );
      }
      if (url === "/api/v1/tg-app/bind/confirm") {
        return new Response(
          JSON.stringify({
            kind: "mailbox",
            binding: {
              id: 10,
              tenant_id: 1,
              mailbox_id: 1,
              mailbox_address: "tiger@urmail.cn",
              telegram_chat_id: 5131924767,
              locale: "zh-CN",
              is_default: true,
              notify_enabled: true,
              auto_summary_on_match: false,
            },
          }),
          { status: 200 },
        );
      }
      if (url.includes("/messages")) {
        return new Response(
          JSON.stringify({
            mailbox_id: 1,
            mailbox_address: "tiger@urmail.cn",
            folder: "INBOX",
            total: 1,
            has_more: false,
            messages: [
              {
                uid: 99,
                subject: "Welcome to urMail",
                from: "support@urmail.cn",
                unread: true,
                flagged: false,
                has_attachments: false,
              },
            ],
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({ folders: [{ name: "INBOX" }] }), {
        status: 200,
      });
    });
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    render(<TgAppPage />);

    await waitFor(() => {
      expect(screen.getByText("登录您的邮箱账号")).toBeTruthy();
    });

    fireEvent.change(screen.getByPlaceholderText("you@urmail.cn"), {
      target: { value: "tiger@urmail.cn" },
    });
    const passwordInput = document.querySelector(
      'input[type="password"]',
    ) as HTMLInputElement;
    fireEvent.change(passwordInput, { target: { value: "Secret123!" } });
    fireEvent.click(screen.getByRole("button", { name: "下一步：预览并确认" }));

    await waitFor(() => {
      expect(screen.getByText("确认绑定以下账号")).toBeTruthy();
    });
    expect(screen.getByText("tiger@urmail.cn")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "确认绑定" }));

    await waitFor(() => {
      expect(screen.getByText("Welcome to urMail")).toBeTruthy();
    });
  });

  it("marks an unread message as read when opened in Mini App", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/v1/tg-app/auth") {
        return new Response(
          JSON.stringify({
            token: "urmt_test_token",
            expires_at: "2026-12-05T17:00:00Z",
            telegram_user: { id: 5131924767, username: "tiger" },
            bindings: [
              {
                id: 10,
                tenant_id: 1,
                mailbox_id: 1,
                mailbox_address: "tiger@urmail.cn",
                telegram_chat_id: 5131924767,
                locale: "zh-CN",
                is_default: true,
                notify_enabled: true,
                auto_summary_on_match: false,
              },
            ],
          }),
          { status: 200 },
        );
      }
      if (url.includes("/messages/99")) {
        return new Response(
          JSON.stringify({
            tenant_id: 1,
            mailbox_id: 1,
            folder: "INBOX",
            uid: 99,
            uid_validity: 1,
            subject: "Unread Notice",
            from: [{ email: "support@urmail.cn" }],
            text: "Hello body",
            unread: false,
            flagged: false,
          }),
          { status: 200 },
        );
      }
      if (url.includes("/messages")) {
        return new Response(
          JSON.stringify({
            mailbox_id: 1,
            mailbox_address: "tiger@urmail.cn",
            folder: "INBOX",
            total: 1,
            has_more: false,
            messages: [
              {
                uid: 99,
                subject: "Unread Notice",
                from: "support@urmail.cn",
                unread: true,
                flagged: false,
                has_attachments: false,
              },
            ],
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({ folders: [{ name: "INBOX", unread: 1 }] }), {
        status: 200,
      });
    });
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    render(<TgAppPage />);

    const rowSubject = await screen.findByText("Unread Notice");
    expect(rowSubject.className).toContain("font-semibold");

    fireEvent.click(rowSubject);

    await waitFor(() => {
      expect(screen.getByText("Hello body")).toBeTruthy();
      expect(screen.getByRole("button", { name: "标为未读" })).toBeTruthy();
    });

    fireEvent.click(screen.getByRole("button", { name: "返回" }));

    await waitFor(() => {
      const updatedSubject = screen.getByText("Unread Notice");
      expect(updatedSubject.className).not.toContain("font-semibold");
    });
  });
});
