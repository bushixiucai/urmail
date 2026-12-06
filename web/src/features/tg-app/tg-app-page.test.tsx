import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { TgAppPage } from "./tg-app-page";

const sdkMocks = vi.hoisted(() => ({
  loadTelegramSDK: vi.fn(),
  getTelegramWebApp: vi.fn(),
  applyTelegramTheme: vi.fn(),
  subscribeTelegramEvents: vi.fn(() => () => {}),
  hapticSuccess: vi.fn(),
  hapticError: vi.fn(),
  hapticImpact: vi.fn(),
  hapticSelection: vi.fn(),
  confirmTelegramAction: vi.fn(async () => true),
  openTelegramDownload: vi.fn(),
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
    window.localStorage.clear();
    sdkMocks.loadTelegramSDK.mockResolvedValue({
      initData:
        "auth_date=1796459000&user=%7B%22id%22%3A5131924767%7D&hash=abc",
      ready: vi.fn(),
      expand: vi.fn(),
      colorScheme: "light",
    });
    sdkMocks.getTelegramWebApp.mockReturnValue(null);
    sdkMocks.subscribeTelegramEvents.mockReturnValue(() => {});
    sdkMocks.confirmTelegramAction.mockResolvedValue(true);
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
            ops_authorized: false,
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
    // Non-ops user must NOT see the Ops tab
    expect(screen.queryByRole("button", { name: "运维" })).toBeNull();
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
            ops_authorized: false,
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
      return new Response(
        JSON.stringify({ folders: [{ name: "INBOX", unseen: 1 }] }),
        {
          status: 200,
        },
      );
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

  it("lands ops-authorized panel-only admin directly on read-only Ops view", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/v1/tg-app/auth") {
        return new Response(
          JSON.stringify({
            token: "urmt_ops_token",
            expires_at: "2026-12-05T17:00:00Z",
            telegram_user: { id: 5131924767, username: "opsadmin" },
            bindings: [],
            ops_authorized: true,
          }),
          { status: 200 },
        );
      }
      if (url === "/api/v1/tg-app/ops/status") {
        return new Response(
          JSON.stringify({
            queue_depth: 3,
            deferred_count: 1,
            last_backup_status: "success (uploaded)",
            last_backup_at: "2026-12-05T08:00:00Z",
            last_backup_bytes: 2048,
            last_backup_duration_ms: 1500,
            domains: 7,
            mailboxes: 47,
            aliases: 12,
            admins: 2,
            tg_bindings: 4,
            mailbox_storage_bytes: 1048576,
            delivery_24h: { sent: 128, deferred: 2, bounced: 1 },
            tls_certs: { total: 5, expiring_soon: 1, error_count: 0 },
            service_health: {
              database: "ok",
              domains: "7 active",
              postfix_queue: "ok",
            },
            checked_at: "2026-12-05T09:00:00Z",
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({}), { status: 200 });
    });
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    render(<TgAppPage />);

    await waitFor(() => {
      expect(screen.getByText("平台运维状态（只读）")).toBeTruthy();
      expect(screen.getByText("当前为管理员运维会话")).toBeTruthy();
      expect(screen.getByText("数据库")).toBeTruthy();
      expect(screen.getByText("Postfix 投递队列")).toBeTruthy();
      expect(screen.getByText("7 个活跃")).toBeTruthy();
      expect(screen.getByText("成功（已上传异地）")).toBeTruthy();
      expect(screen.getByText("24 小时投递统计")).toBeTruthy();
      expect(screen.getByText("128")).toBeTruthy();
      expect(screen.getByText("平台资源概览")).toBeTruthy();
      expect(screen.getByText("TLS 证书状态")).toBeTruthy();
    });
    expect(screen.queryByText("登录您的邮箱账号")).toBeNull();
  });

  it("supports Unified Inbox switching and multi-select batch actions", async () => {
    const batchCalls: Array<{ url: string; body: unknown }> = [];
    const fetchMock = vi.fn(
      async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        if (url === "/api/v1/tg-app/auth") {
          return new Response(
            JSON.stringify({
              token: "urmt_multi_token",
              expires_at: "2026-12-05T17:00:00Z",
              telegram_user: { id: 5131924767, username: "tiger" },
              bindings: [
                {
                  id: 10,
                  tenant_id: 1,
                  mailbox_id: 1,
                  mailbox_address: "a@urmail.cn",
                  telegram_chat_id: 5131924767,
                  locale: "zh-CN",
                  is_default: true,
                  notify_enabled: true,
                  auto_summary_on_match: false,
                },
                {
                  id: 11,
                  tenant_id: 1,
                  mailbox_id: 2,
                  mailbox_address: "b@urmail.cn",
                  telegram_chat_id: 5131924767,
                  locale: "zh-CN",
                  is_default: false,
                  notify_enabled: true,
                  auto_summary_on_match: false,
                },
              ],
              ops_authorized: true,
            }),
            { status: 200 },
          );
        }
        if (url.startsWith("/api/v1/tg-app/messages/unified")) {
          return new Response(
            JSON.stringify({
              folder: "INBOX",
              total: 2,
              has_more: false,
              messages: [
                {
                  uid: 101,
                  mailbox_id: 1,
                  mailbox_address: "a@urmail.cn",
                  folder: "INBOX",
                  subject: "Unified Alpha",
                  from: "alice@example.com",
                  snippet: "Preview alpha",
                  unread: true,
                  flagged: false,
                  has_attachments: false,
                },
                {
                  uid: 202,
                  mailbox_id: 2,
                  mailbox_address: "b@urmail.cn",
                  folder: "INBOX",
                  subject: "Unified Beta",
                  from: "bob@example.com",
                  snippet: "Preview beta",
                  unread: false,
                  flagged: false,
                  has_attachments: false,
                },
              ],
            }),
            { status: 200 },
          );
        }
        if (url.includes("/messages/batch-action")) {
          batchCalls.push({
            url,
            body: init?.body ? JSON.parse(String(init.body)) : null,
          });
          return new Response(JSON.stringify({ ok: true, count: 1 }), {
            status: 200,
          });
        }
        if (url.includes("/messages")) {
          return new Response(
            JSON.stringify({
              mailbox_id: 1,
              mailbox_address: "a@urmail.cn",
              folder: "INBOX",
              total: 1,
              has_more: false,
              messages: [
                {
                  uid: 101,
                  mailbox_id: 1,
                  mailbox_address: "a@urmail.cn",
                  folder: "INBOX",
                  subject: "Single Box Mail",
                  from: "alice@example.com",
                  unread: true,
                  flagged: false,
                  has_attachments: false,
                },
              ],
            }),
            { status: 200 },
          );
        }
        return new Response(
          JSON.stringify({ folders: [{ name: "INBOX", unseen: 1 }] }),
          {
            status: 200,
          },
        );
      },
    );
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    render(<TgAppPage />);

    await screen.findByText("Single Box Mail");
    // Ops tab should be visible since ops_authorized is true
    expect(screen.getByRole("button", { name: "运维" })).toBeTruthy();

    // Switch to Unified Inbox (-1)
    const switcher = screen.getByLabelText("切换邮箱") as HTMLSelectElement;
    fireEvent.change(switcher, { target: { value: "-1" } });

    await waitFor(() => {
      expect(screen.getByText("Unified Alpha")).toBeTruthy();
      expect(screen.getByText("Unified Beta")).toBeTruthy();
    });

    // Enter multi-select mode, select Unified Alpha, and click Mark Read
    fireEvent.click(screen.getByLabelText("批量选择"));
    fireEvent.click(screen.getByText("Unified Alpha"));

    await waitFor(() => {
      expect(screen.getByText("已选 1 封")).toBeTruthy();
    });

    fireEvent.click(screen.getByRole("button", { name: "已读" }));

    await waitFor(() => {
      expect(batchCalls.length).toBe(1);
    });
    expect(batchCalls[0].url).toBe(
      "/api/v1/tg-app/mailboxes/1/messages/batch-action",
    );
    expect(batchCalls[0].body).toEqual({
      folder: "INBOX",
      uids: [101],
      action: "read",
    });
  });

  it("clears search without stale query, shows recipients in Sent, prefers Reply-To, and exits detail on error", async () => {
    const requestedUrls: string[] = [];
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      requestedUrls.push(url);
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
            ops_authorized: false,
          }),
          { status: 200 },
        );
      }
      if (url.includes("/folders")) {
        return new Response(
          JSON.stringify({
            folders: [
              { name: "INBOX", unseen: 1 },
              { name: "Sent", flags: ["\\Sent"], unseen: 0 },
              { name: "Archive", flags: ["\\Archive"], unseen: 0 },
            ],
          }),
          { status: 200 },
        );
      }
      if (url.includes("/messages/500")) {
        return new Response(
          JSON.stringify({
            error: { code: "NOT_FOUND", message: "Message gone" },
          }),
          { status: 404 },
        );
      }
      if (url.includes("/messages/200")) {
        return new Response(
          JSON.stringify({
            tenant_id: 1,
            mailbox_id: 1,
            folder: "INBOX",
            uid: 200,
            uid_validity: 1,
            subject: "GitHub Alert",
            from: [{ name: "GitHub", email: "noreply@github.com" }],
            reply_to: [
              { name: "Thread Reply", email: "reply+123@reply.github.com" },
            ],
            to: [{ email: "tiger@urmail.cn" }],
            text: "Issue updated",
            unread: false,
            flagged: false,
          }),
          { status: 200 },
        );
      }
      if (url.includes("folder=Sent")) {
        return new Response(
          JSON.stringify({
            mailbox_id: 1,
            mailbox_address: "tiger@urmail.cn",
            folder: "Sent",
            total: 1,
            has_more: false,
            messages: [
              {
                uid: 300,
                subject: "Sent Proposal",
                from: "tiger@urmail.cn",
                to: "Client Bob <bob@client.com>",
                unread: false,
                flagged: false,
                has_attachments: false,
              },
            ],
          }),
          { status: 200 },
        );
      }
      return new Response(
        JSON.stringify({
          mailbox_id: 1,
          mailbox_address: "tiger@urmail.cn",
          folder: "INBOX",
          total: 2,
          has_more: false,
          messages: [
            {
              uid: 200,
              subject: "GitHub Alert",
              from: "GitHub <noreply@github.com>",
              unread: true,
              flagged: false,
              has_attachments: false,
            },
            {
              uid: 500,
              subject: "Moved Mail",
              from: "old@example.com",
              unread: false,
              flagged: false,
              has_attachments: false,
            },
          ],
        }),
        { status: 200 },
      );
    });
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    render(<TgAppPage />);
    await screen.findByText("GitHub Alert");

    // 1. Search and clear search -> final request must NOT contain q=invoice
    const searchInput = screen.getByPlaceholderText("搜索主题或发件人...");
    fireEvent.change(searchInput, { target: { value: "invoice" } });
    fireEvent.keyDown(searchInput, { key: "Enter" });
    await waitFor(() => {
      expect(requestedUrls.some((u) => u.includes("q=invoice"))).toBe(true);
    });

    const beforeClearLen = requestedUrls.length;
    fireEvent.click(screen.getByLabelText("清空搜索"));
    await waitFor(() => {
      expect(requestedUrls.length).toBeGreaterThan(beforeClearLen);
    });
    expect(requestedUrls[requestedUrls.length - 1]).not.toContain("q=");

    // 2. Failing detail fetch returns to list with error instead of stuck skeleton
    fireEvent.click(screen.getByText("Moved Mail"));
    await waitFor(() => {
      expect(screen.getByText("Message gone")).toBeTruthy();
      expect(screen.getByText("GitHub Alert")).toBeTruthy();
    });

    // 3. Sent folder displays recipient instead of self address
    fireEvent.click(screen.getByRole("button", { name: "已发送" }));
    await waitFor(() => {
      expect(screen.getByText("Client Bob")).toBeTruthy();
      expect(screen.getByText("Sent Proposal")).toBeTruthy();
    });

    // 4. Back to INBOX -> open GitHub Alert -> click Reply -> pre-fills Reply-To address
    fireEvent.click(screen.getAllByRole("button", { name: /收件箱/ })[0]);
    fireEvent.click(await screen.findByText("GitHub Alert"));
    await screen.findByText("Issue updated");
    fireEvent.click(screen.getByRole("button", { name: "回复" }));
    await waitFor(() => {
      const toInput = document.querySelector(
        'input[value="reply+123@reply.github.com"]',
      );
      expect(toInput).toBeTruthy();
    });
  });

  it("supports starred filter, trust sender, move folder, settings sync, draft editing, and 5s undo send", async () => {
    const requestedUrls: string[] = [];
    const prefPatches: unknown[] = [];
    const moveCalls: unknown[] = [];
    const sendCalls: unknown[] = [];
    let allowAllImages = false;
    let trustedSenders: string[] = [];

    const fetchMock = vi.fn(
      async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        requestedUrls.push(url);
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
              ops_authorized: false,
            }),
            { status: 200 },
          );
        }
        if (url === "/api/v1/tg-app/mailboxes/1/preferences") {
          if (init?.method === "PATCH") {
            const patch = JSON.parse(String(init.body)) as {
              allow_all_remote_images?: boolean;
              add_trusted_sender?: string;
              remove_trusted_sender?: string;
            };
            prefPatches.push(patch);
            if (typeof patch.allow_all_remote_images === "boolean") {
              allowAllImages = patch.allow_all_remote_images;
            }
            if (patch.add_trusted_sender) {
              trustedSenders = [...trustedSenders, patch.add_trusted_sender];
            }
            if (patch.remove_trusted_sender) {
              trustedSenders = trustedSenders.filter(
                (s) => s !== patch.remove_trusted_sender,
              );
            }
          }
          return new Response(
            JSON.stringify({
              allow_all_remote_images: allowAllImages,
              trusted_image_senders: trustedSenders,
              signature_text: "Best,\nTiger",
              quota_used_bytes: 1024 * 1024,
              quota_limit_bytes: 10 * 1024 * 1024,
            }),
            { status: 200 },
          );
        }
        if (url.includes("/folders")) {
          return new Response(
            JSON.stringify({
              folders: [
                { name: "INBOX", unseen: 1 },
                { name: "Drafts", flags: ["\\Drafts"], unseen: 0 },
                { name: "Work", unseen: 0 },
              ],
            }),
            { status: 200 },
          );
        }
        if (url.includes("/messages/101/move")) {
          moveCalls.push(JSON.parse(String(init?.body)));
          return new Response(JSON.stringify({ status: "ok" }), {
            status: 200,
          });
        }
        if (url.includes("/messages/101")) {
          return new Response(
            JSON.stringify({
              tenant_id: 1,
              mailbox_id: 1,
              folder: "INBOX",
              uid: 101,
              uid_validity: 1,
              subject: "Newsletter",
              from: [{ name: "News", email: "news@example.com" }],
              to: [{ email: "tiger@urmail.cn" }],
              text: "Plain news",
              html: "<p>Hello</p>",
              has_remote_images: true,
              remote_images_loaded: false,
              unread: false,
              flagged: false,
            }),
            { status: 200 },
          );
        }
        if (url.includes("/messages/401")) {
          return new Response(
            JSON.stringify({
              tenant_id: 1,
              mailbox_id: 1,
              folder: "Drafts",
              uid: 401,
              uid_validity: 1,
              subject: "Draft Subject",
              from: [{ email: "tiger@urmail.cn" }],
              to: [{ email: "friend@example.com" }],
              text: "Draft body text",
              unread: false,
              flagged: false,
            }),
            { status: 200 },
          );
        }
        if (url.includes("folder=Drafts")) {
          return new Response(
            JSON.stringify({
              mailbox_id: 1,
              mailbox_address: "tiger@urmail.cn",
              folder: "Drafts",
              total: 1,
              has_more: false,
              messages: [
                {
                  uid: 401,
                  subject: "Draft Subject",
                  from: "tiger@urmail.cn",
                  to: "friend@example.com",
                  unread: false,
                  flagged: false,
                  has_attachments: false,
                },
              ],
            }),
            { status: 200 },
          );
        }
        if (url === "/api/v1/tg-app/mailboxes/1/send") {
          sendCalls.push(JSON.parse(String(init?.body)));
          return new Response(JSON.stringify({ status: "ok" }), {
            status: 200,
          });
        }
        if (url.includes("/contacts")) {
          return new Response(JSON.stringify({ contacts: [] }), {
            status: 200,
          });
        }
        return new Response(
          JSON.stringify({
            mailbox_id: 1,
            mailbox_address: "tiger@urmail.cn",
            folder: "INBOX",
            total: 1,
            has_more: false,
            messages: [
              {
                uid: 101,
                subject: "Newsletter",
                from: "News <news@example.com>",
                unread: true,
                flagged: true,
                has_attachments: false,
              },
            ],
          }),
          { status: 200 },
        );
      },
    );
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    render(<TgAppPage />);
    await screen.findByText("Newsletter");

    // 1. Starred filter triggers starred_only=true
    fireEvent.click(screen.getByRole("button", { name: "星标" }));
    await waitFor(() => {
      expect(requestedUrls.some((u) => u.includes("starred_only=true"))).toBe(
        true,
      );
    });

    // 2. Open message -> Trust sender & Move to folder
    fireEvent.click(screen.getByText("Newsletter"));
    await screen.findByText("信任发件人");
    fireEvent.click(screen.getByRole("button", { name: "信任发件人" }));
    await waitFor(() => {
      expect(prefPatches).toContainEqual({
        add_trusted_sender: "news@example.com",
      });
    });

    fireEvent.click(screen.getByRole("button", { name: "移动" }));
    fireEvent.click(await screen.findByRole("button", { name: "Work" }));
    await waitFor(() => {
      expect(moveCalls).toEqual([{ folder: "INBOX", target_folder: "Work" }]);
    });

    // 3. Drafts -> Continue editing draft
    fireEvent.click(screen.getByRole("button", { name: "草稿" }));
    fireEvent.click(await screen.findByText("Draft Subject"));
    fireEvent.click(
      await screen.findByRole("button", { name: "继续编辑草稿" }),
    );
    await waitFor(() => {
      const toInput = document.querySelector(
        'input[value="friend@example.com"]',
      );
      expect(toInput).toBeTruthy();
    });

    // 4. Send triggers 5s undo banner; clicking Undo restores compose without calling /send
    fireEvent.click(screen.getByRole("button", { name: "发送邮件" }));
    await screen.findByText("邮件将在 5 秒后发送");
    fireEvent.click(screen.getByRole("button", { name: "撤销" }));
    await waitFor(() => {
      const toInput = document.querySelector(
        'input[value="friend@example.com"]',
      );
      expect(toInput).toBeTruthy();
    });
    expect(sendCalls.length).toBe(0);

    // 5. Settings -> toggle Webmail-synced remote images & general auto-mark-read
    fireEvent.click(screen.getByRole("button", { name: "设置" }));
    const remoteToggle = await screen.findByLabelText("默认自动加载远程图片");
    fireEvent.click(remoteToggle);
    await waitFor(() => {
      expect(prefPatches).toContainEqual({ allow_all_remote_images: true });
    });
    const autoReadToggle = screen.getByLabelText("打开邮件自动标为已读");
    fireEvent.click(autoReadToggle);
    expect(window.localStorage.getItem("urmail_tg_app_prefs_v1")).toContain(
      '"autoMarkRead":false',
    );
  });

  it("hides bottom nav and anchors opaque reply footer at bottom-0 in detail view, and hides duplicate back button when native BackButton exists", async () => {
    let backCallback: (() => void) | undefined;
    const backButton = {
      show: vi.fn(),
      hide: vi.fn(),
      onClick: vi.fn((cb: () => void) => {
        backCallback = cb;
      }),
      offClick: vi.fn(),
    };
    const nativeWa = {
      initData:
        "auth_date=1796459000&user=%7B%22id%22%3A5131924767%7D&hash=abc",
      ready: vi.fn(),
      expand: vi.fn(),
      colorScheme: "light" as const,
      BackButton: backButton,
    };
    sdkMocks.loadTelegramSDK.mockResolvedValue(nativeWa);
    sdkMocks.getTelegramWebApp.mockReturnValue(nativeWa);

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
                notify_enabled: true,
                notify_filter: [],
              },
            ],
            ops_authorized: false,
          }),
          { status: 200 },
        );
      }
      if (url.startsWith("/api/v1/tg-app/mailboxes/1/messages?")) {
        return new Response(
          JSON.stringify({
            mailbox_id: 1,
            folder: "INBOX",
            total: 1,
            has_more: false,
            messages: [
              {
                uid: 99,
                subject: "SMART Alert",
                from: "root <root@pve.w>",
                snippet: "Offline uncorrectable sectors",
                date: "2026-12-05T10:00:00Z",
                seen: false,
                flagged: false,
              },
            ],
          }),
          { status: 200 },
        );
      }
      if (url.startsWith("/api/v1/tg-app/mailboxes/1/messages/99")) {
        return new Response(
          JSON.stringify({
            mailbox_id: 1,
            folder: "INBOX",
            uid: 99,
            subject: "SMART Alert",
            from: [{ name: "root", email: "root@pve.w" }],
            to: [{ email: "tiger@urmail.cn" }],
            date: "2026-12-05T10:00:00Z",
            seen: true,
            flagged: false,
            text: "Device: /dev/sdg",
            attachments: [],
          }),
          { status: 200 },
        );
      }
      if (url === "/api/v1/tg-app/mailboxes/1/preferences") {
        return new Response(JSON.stringify({}), { status: 200 });
      }
      return new Response(
        JSON.stringify({ folders: [{ name: "INBOX", unseen: 1 }] }),
        { status: 200 },
      );
    });
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    render(<TgAppPage />);

    const rowSubject = await screen.findByText("SMART Alert");
    expect(
      screen.getByRole("navigation", { name: "Mini App Navigation" }),
    ).toBeTruthy();

    fireEvent.click(rowSubject);

    await waitFor(() => {
      expect(screen.getByText("Device: /dev/sdg")).toBeTruthy();
    });

    // Bottom tab bar is hidden in detail view
    expect(
      screen.queryByRole("navigation", { name: "Mini App Navigation" }),
    ).toBeNull();

    // Duplicate in-page back button is hidden when Telegram BackButton is available
    expect(screen.queryByRole("button", { name: "返回" })).toBeNull();
    expect(backButton.show).toHaveBeenCalled();

    // Reply footer is anchored at bottom-0 with opaque background (no /95)
    const replyBtn = screen.getByRole("button", { name: "回复" });
    const footer = replyBtn.parentElement;
    expect(footer?.className).toContain("bottom-0");
    expect(footer?.className).not.toContain("bottom-14");
    expect(footer?.className).not.toContain("/95");

    // Native BackButton returns to inbox and restores bottom navigation
    expect(backCallback).toBeDefined();
    act(() => {
      backCallback?.();
    });

    await waitFor(() => {
      expect(
        screen.getByRole("navigation", { name: "Mini App Navigation" }),
      ).toBeTruthy();
    });
  });

  it("hides duplicate in-page send button when Telegram native MainButton is available", async () => {
    const mainButton = {
      setText: vi.fn(),
      show: vi.fn(),
      hide: vi.fn(),
      enable: vi.fn(),
      disable: vi.fn(),
      showProgress: vi.fn(),
      hideProgress: vi.fn(),
      onClick: vi.fn(),
      offClick: vi.fn(),
    };
    const nativeWa = {
      initData:
        "auth_date=1796459000&user=%7B%22id%22%3A5131924767%7D&hash=abc",
      ready: vi.fn(),
      expand: vi.fn(),
      colorScheme: "light" as const,
      MainButton: mainButton,
    };
    sdkMocks.loadTelegramSDK.mockResolvedValue(nativeWa);
    sdkMocks.getTelegramWebApp.mockReturnValue(nativeWa);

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
                notify_enabled: true,
                notify_filter: [],
              },
            ],
            ops_authorized: false,
          }),
          { status: 200 },
        );
      }
      if (url.startsWith("/api/v1/tg-app/mailboxes/1/messages?")) {
        return new Response(
          JSON.stringify({
            mailbox_id: 1,
            folder: "INBOX",
            total: 0,
            has_more: false,
            messages: [],
          }),
          { status: 200 },
        );
      }
      if (url === "/api/v1/tg-app/mailboxes/1/preferences") {
        return new Response(JSON.stringify({}), { status: 200 });
      }
      return new Response(
        JSON.stringify({ folders: [{ name: "INBOX", unseen: 0 }] }),
        { status: 200 },
      );
    });
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    render(<TgAppPage />);

    const composeTab = await screen.findByRole("button", { name: "写邮件" });
    fireEvent.click(composeTab);

    await waitFor(() => {
      expect(screen.getByText("撰写邮件")).toBeTruthy();
      expect(mainButton.show).toHaveBeenCalled();
    });
    expect(screen.queryByRole("button", { name: "发送邮件" })).toBeNull();
  });

  it("expands HTML email iframe height from contentDocument even before onLoad fires", async () => {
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
                notify_enabled: true,
                notify_filter: [],
              },
            ],
            ops_authorized: false,
          }),
          { status: 200 },
        );
      }
      if (url.startsWith("/api/v1/tg-app/mailboxes/1/messages?")) {
        return new Response(
          JSON.stringify({
            mailbox_id: 1,
            folder: "INBOX",
            total: 1,
            has_more: false,
            messages: [
              {
                uid: 77,
                subject: "Hilton Honors Promo",
                from: "Hilton Honors <noreply@h5.hilton.com>",
                snippet: "Earn 3000 bonus points",
                date: "2026-12-05T10:00:00Z",
                seen: false,
                flagged: false,
              },
            ],
          }),
          { status: 200 },
        );
      }
      if (url.startsWith("/api/v1/tg-app/mailboxes/1/messages/77")) {
        return new Response(
          JSON.stringify({
            mailbox_id: 1,
            folder: "INBOX",
            uid: 77,
            subject: "Hilton Honors Promo",
            from: [{ name: "Hilton Honors", email: "noreply@h5.hilton.com" }],
            to: [{ email: "tiger@urmail.cn" }],
            date: "2026-12-05T10:00:00Z",
            seen: true,
            flagged: false,
            html: "<div>Long HTML body</div>",
            attachments: [],
          }),
          { status: 200 },
        );
      }
      if (url === "/api/v1/tg-app/mailboxes/1/preferences") {
        return new Response(JSON.stringify({}), { status: 200 });
      }
      return new Response(
        JSON.stringify({ folders: [{ name: "INBOX", unseen: 1 }] }),
        { status: 200 },
      );
    });
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    render(<TgAppPage />);

    fireEvent.click(await screen.findByText("Hilton Honors Promo"));

    const iframe = (await screen.findByTitle(
      "Hilton Honors Promo",
    )) as HTMLIFrameElement;

    const fakeWrap = document.createElement("div");
    fakeWrap.className = "urmail-email-wrap";
    const fakeBody = document.createElement("body");
    fakeBody.appendChild(fakeWrap);
    Object.defineProperty(fakeBody, "scrollHeight", {
      value: 1400,
      configurable: true,
    });
    const fakeDoc = {
      readyState: "interactive",
      body: fakeBody,
      documentElement: fakeBody,
      querySelector: (sel: string) =>
        sel === ".urmail-email-wrap" ? fakeWrap : null,
      querySelectorAll: () => [],
    };
    Object.defineProperty(iframe, "contentDocument", {
      value: fakeDoc,
      configurable: true,
    });

    await waitFor(() => {
      expect(iframe.style.height).toBe("1416px");
    });
  });
});
