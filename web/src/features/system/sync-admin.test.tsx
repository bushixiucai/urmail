import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiRequestError } from "@/lib/api/client";
import { PluginSyncPanel } from "@/features/plugins/plugin-sync-panel";
import type { ExtendedPluginRecord } from "@/features/plugins/types";
import { SyncPolicyPanel } from "./sync-policy-panel";
import { TrashBackfillPanel } from "./trash-backfill-panel";

const h = vi.hoisted(() => ({
  isSuperAdmin: true,
  request: vi.fn(),
  toastError: vi.fn(),
  toastSuccess: vi.fn(),
}));

vi.mock("@/app/auth-context", () => ({
  useOptionalAuth: () => ({
    isAuthenticated: true,
    isAdmin: true,
    isSuperAdmin: h.isSuperAdmin,
    hasPermission: () => true,
  }),
}));

vi.mock("@/components/ui/toast", () => ({
  toast: Object.assign(vi.fn(), {
    success: h.toastSuccess,
    error: h.toastError,
    warning: vi.fn(),
  }),
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    `generic:${(err as { code?: string }).code ?? "unknown"}`,
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: Record<string, unknown>) =>
      opts && Object.keys(opts).length > 0
        ? `${key}|${JSON.stringify(opts)}`
        : key,
    i18n: { language: "en" },
  }),
}));

vi.mock("@/lib/api/client", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api/client")>()),
  request: h.request,
}));

vi.mock("@/features/openplatform/step-up-dialog", () => ({
  StepUpDialog: ({
    open,
    onOpenChange,
    onVerified,
  }: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    onVerified: (token: string) => void;
  }) =>
    open ? (
      <div data-testid="mock-step-up">
        <button
          type="button"
          onClick={() => {
            onOpenChange(false);
            onVerified("tok-1");
          }}
        >
          Verify Step-Up
        </button>
      </div>
    ) : null,
}));

const stepUpRequired = () =>
  new ApiRequestError(403, { error: { code: "STEP_UP_REQUIRED" } });

const policy = {
  writable_enabled: false,
  direct_dav_writable: "off",
  direct_dav_hosts: [],
  max_items_per_link: 10000,
  max_pending_per_link: 5000,
  mass_delete_percent: 20,
  mass_delete_floor: 10,
  daily_delete_cap: 50,
  delete_grace_seconds: 600,
  poll_interval_seconds: 300,
  scheduling_edit_enabled: true,
  notify_grace_seconds: 120,
  notify_daily_recipients_mailbox: 100,
  notify_daily_recipients_tenant: 2000,
  notify_cold_recipients_daily: 20,
  notify_burst_recipients_10m: 30,
  notify_breaker_recipients_1h: 200,
  notify_batch_max_events: 20,
};

const links = [
  {
    id: 41,
    mailbox_id: 7,
    kind: "calendar",
    adapter: "plugin:acme",
    plugin_id: "acme",
    direction: "both",
    state: "needs_attention",
    state_reason: "NOTIFY_BREAKER",
    sched_lock: "DOUBLE_SEND_SUSPECTED",
    counts: { pending: 2, failed: 3, held: 1, conflicts: 0 },
  },
  {
    id: 42,
    mailbox_id: 8,
    kind: "contacts",
    adapter: "dav",
    direction: "both",
    state: "active",
    counts: { pending: 0, failed: 0, held: 0, conflicts: 0 },
  },
];

function wrap(node: React.ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={client}>{node}</QueryClientProvider>,
  );
}

async function click(el: HTMLElement) {
  await act(async () => fireEvent.click(el));
}

beforeEach(() => {
  vi.clearAllMocks();
  h.isSuperAdmin = true;
});
afterEach(() => cleanup());

describe("SyncPolicyPanel", () => {
  beforeEach(() => {
    h.request.mockImplementation(async (path: string) => {
      if (path.endsWith("/policy")) return policy;
      if (path.endsWith("/links")) return { links };
      return {};
    });
  });

  it("saves only the changed fields, through Step-Up", async () => {
    let putCalls = 0;
    h.request.mockImplementation(
      async (
        path: string,
        options?: { method?: string; body?: unknown; headers?: unknown },
      ) => {
        if (path.endsWith("/links")) return { links: [] };
        if (options?.method === "PUT") {
          putCalls += 1;
          if (putCalls === 1) throw stepUpRequired();
          return { ...policy, ...(options.body as object) };
        }
        return policy;
      },
    );
    wrap(<SyncPolicyPanel />);
    const input = (await screen.findByTestId(
      "sync-policy-max_items_per_link",
    )) as HTMLInputElement;
    fireEvent.change(input, { target: { value: "20000" } });
    await click(screen.getByTestId("sync-policy-save"));
    await click(await screen.findByText("Verify Step-Up"));

    await waitFor(() => expect(putCalls).toBe(2));
    const puts = h.request.mock.calls.filter(
      ([, o]) => (o as { method?: string } | undefined)?.method === "PUT",
    );
    expect(puts[1][0]).toBe("/api/v1/console/workspace-sync/policy");
    expect(puts[1][1].body).toEqual({ max_items_per_link: 20000 });
    expect(puts[1][1].headers).toEqual({ "X-UrMail-Step-Up": "tok-1" });
    await waitFor(() =>
      expect(h.toastSuccess).toHaveBeenCalledWith("console.sync.policy.saved"),
    );
  });

  it("blocks out-of-range values on the client (the server and the DB still enforce them)", async () => {
    wrap(<SyncPolicyPanel />);
    const input = await screen.findByTestId("sync-policy-max_items_per_link");
    fireEvent.change(input, { target: { value: "50" } });
    expect(screen.getByTestId("sync-policy-save")).toHaveProperty(
      "disabled",
      true,
    );
    expect(input.getAttribute("aria-invalid")).toBe("true");
  });

  it("toggling the tenant switch and the allow-list sends a minimal patch", async () => {
    let body: unknown;
    h.request.mockImplementation(
      async (path: string, options?: { method?: string; body?: unknown }) => {
        if (path.endsWith("/links")) return { links: [] };
        if (options?.method === "PUT") {
          body = options.body;
          return { ...policy, ...(options.body as object) };
        }
        return policy;
      },
    );
    wrap(<SyncPolicyPanel />);
    await click(await screen.findByTestId("sync-policy-writable_enabled"));
    await click(screen.getByTestId("sync-policy-direct-allowlist"));
    fireEvent.change(screen.getByTestId("sync-policy-direct-hosts"), {
      target: { value: "DAV.example.com\n dav.example.com \nother.test" },
    });
    await click(screen.getByTestId("sync-policy-save"));
    await waitFor(() => expect(body).toBeDefined());
    expect(body).toEqual({
      writable_enabled: true,
      direct_dav_writable: "allowlist",
      direct_dav_hosts: ["dav.example.com", "other.test"],
    });
  });

  it("renders nothing for non-super-admins", () => {
    h.isSuperAdmin = false;
    const { container } = wrap(<SyncPolicyPanel />);
    expect(container.textContent).toBe("");
    expect(h.request).not.toHaveBeenCalled();
  });

  it("lists links redacted and asks for the double-send acknowledgement before unlocking", async () => {
    let unlockCalls = 0;
    h.request.mockImplementation(
      async (path: string, options?: { method?: string; body?: unknown }) => {
        if (path.endsWith("/links")) return { links };
        if (path.endsWith("/unlock-scheduling")) {
          unlockCalls += 1;
          if (
            !(options?.body as { acknowledge_double_send?: boolean })
              ?.acknowledge_double_send
          ) {
            throw new ApiRequestError(422, {
              error: {
                code: "SYNC_CONFIRM_ACK_REQUIRED",
                details: { required_ack: ["acknowledge_double_send"] },
              },
            });
          }
          return { unlocked: true };
        }
        return policy;
      },
    );
    wrap(<SyncPolicyPanel />);
    const row = await screen.findByTestId("sync-link-41");
    expect(row.textContent).toContain("workspace.sync.reason.NOTIFY_BREAKER");
    await click(screen.getByTestId("sync-link-unlock-41"));
    // 疑似双发 → 弹出显式确认
    const dialog = await screen.findByRole("dialog");
    expect(dialog.textContent).toContain(
      "console.sync.links.double_send_title",
    );
    await click(
      within(dialog).getByText("console.sync.links.double_send_action"),
    );
    await waitFor(() => expect(unlockCalls).toBe(2));
    const calls = h.request.mock.calls.filter(([p]) =>
      String(p).endsWith("/unlock-scheduling"),
    );
    expect(calls[1][1].body).toEqual({ acknowledge_double_send: true });
    // 联系人链路没有调度锁入口
    expect(screen.queryByTestId("sync-link-unlock-42")).toBeNull();
  });

  it("suspending a link confirms first, then goes through Step-Up", async () => {
    let suspendCalls = 0;
    h.request.mockImplementation(
      async (path: string, options?: { method?: string }) => {
        if (path.endsWith("/links")) return { links };
        if (path.endsWith("/suspend")) {
          suspendCalls += 1;
          if (suspendCalls === 1) throw stepUpRequired();
          return { ok: true };
        }
        return options ? {} : policy;
      },
    );
    wrap(<SyncPolicyPanel />);
    await click(await screen.findByTestId("sync-link-suspend-42"));
    const dialog = await screen.findByRole("dialog");
    await click(within(dialog).getByText("console.sync.links.suspend"));
    await click(await screen.findByText("Verify Step-Up"));
    await waitFor(() => expect(suspendCalls).toBe(2));
    const calls = h.request.mock.calls.filter(([p]) =>
      String(p).endsWith("/suspend"),
    );
    expect(calls[1][0]).toBe("/api/v1/console/workspace-sync/links/42/suspend");
    expect(calls[1][1].headers).toEqual({ "X-UrMail-Step-Up": "tok-1" });
  });
});

describe("TrashBackfillPanel", () => {
  const running = {
    started: true,
    stage: "purge",
    armed_at: "2026-12-12T00:00:00Z",
    cutoff: "2026-12-01T00:00:00Z",
    counts: { stamped_visible: 5, stamped_expired: 7, purged: 2 },
    tenants: [
      {
        tenant_id: 1,
        visible: 5,
        to_purge: 7,
        mailboxes: 3,
        earliest_purge: "2026-12-13T00:00:00Z",
        latest_purge: "2026-12-19T00:00:00Z",
      },
    ],
  };

  it("shows aggregate state and pauses through Step-Up", async () => {
    let pauseCalls = 0;
    h.request.mockImplementation(async (path: string) => {
      if (path.endsWith("/pause")) {
        pauseCalls += 1;
        if (pauseCalls === 1) throw stepUpRequired();
        return { ...running, stage: "paused", pause_reason: "OPERATOR" };
      }
      return running;
    });
    wrap(<TrashBackfillPanel />);
    const stage = await screen.findByTestId("trash-backfill-stage");
    expect(stage.textContent).toBe("console.sync.backfill.stage.purge");
    expect(screen.getByTestId("trash-backfill-tenants").textContent).toContain(
      '"to_purge":7',
    );
    expect(screen.getByTestId("trash-backfill-resume")).toHaveProperty(
      "disabled",
      true,
    );
    await click(screen.getByTestId("trash-backfill-pause"));
    await click(await screen.findByText("Verify Step-Up"));
    await waitFor(() =>
      expect(screen.getByTestId("trash-backfill-stage").textContent).toBe(
        "console.sync.backfill.stage.paused",
      ),
    );
    expect(h.request).toHaveBeenCalledWith(
      "/api/v1/console/workspace-sync/trash-backfill/pause",
      expect.objectContaining({
        method: "POST",
        headers: { "X-UrMail-Step-Up": "tok-1" },
      }),
    );
  });

  it("not-started state and abort confirmation", async () => {
    h.request.mockResolvedValue({ started: false, stage: "" });
    wrap(<TrashBackfillPanel />);
    expect(
      await screen.findByTestId("trash-backfill-not-started"),
    ).toBeTruthy();
    cleanup();

    h.request.mockImplementation(async (path: string) =>
      path.endsWith("/abort") ? { ...running, stage: "aborted" } : running,
    );
    wrap(<TrashBackfillPanel />);
    await click(await screen.findByTestId("trash-backfill-abort"));
    const dialog = await screen.findByRole("dialog");
    expect(h.request).not.toHaveBeenCalledWith(
      expect.stringContaining("/abort"),
      expect.anything(),
    );
    await click(within(dialog).getByText("console.sync.backfill.abort_action"));
    await waitFor(() =>
      expect(h.request).toHaveBeenCalledWith(
        "/api/v1/console/workspace-sync/trash-backfill/abort",
        expect.objectContaining({ method: "POST" }),
      ),
    );
  });

  it("is hidden from non-super-admins", () => {
    h.isSuperAdmin = false;
    const { container } = wrap(<TrashBackfillPanel />);
    expect(container.textContent).toBe("");
  });
});

describe("PluginSyncPanel", () => {
  const plugin = (approved: string[]) =>
    ({
      id: "acme",
      plugin_id: "acme",
      enabled: true,
      approved_scopes: approved,
      manifest: {
        id: "acme",
        name: "Acme",
        version: "1.0.0",
        providers: {
          ext: {
            "source.calendar.sync@1": [
              {
                id: "cal_sync",
                source_id: "<acme-cal>",
                features: ["changes", "etag"],
                max_batch: 20,
              },
            ],
          },
        },
      },
    }) as unknown as ExtendedPluginRecord;

  beforeEach(() => {
    h.request.mockImplementation(async (path: string) =>
      path.endsWith("/links") ? { links } : {},
    );
  });

  it("renders nothing for apps without a sync contract", () => {
    const { container } = wrap(
      <PluginSyncPanel
        plugin={
          {
            id: "x",
            plugin_id: "x",
            manifest: { id: "x", name: "X", version: "1" },
          } as unknown as ExtendedPluginRecord
        }
      />,
    );
    expect(container.textContent).toBe("");
  });

  it("flags the unapproved write scope and summarizes breaker / dead-letter counts", async () => {
    wrap(<PluginSyncPanel plugin={plugin(["source.calendar:read"])} />);
    const contract = await screen.findByTestId("plugin-sync-contract-calendar");
    expect(contract.textContent).toContain("source.calendar:write");
    expect(contract.textContent).toContain("console.sync.plugin.scope_pending");
    // 声明里的来源 id 按文本渲染
    expect(contract.textContent).toContain("<acme-cal>");
    await waitFor(() =>
      expect(screen.getByTestId("plugin-sync-summary").textContent).toContain(
        "3",
      ),
    );
    const summary = screen.getByTestId("plugin-sync-summary").textContent ?? "";
    // 链路 1、熔断 1、失败队列 3、待确认 1
    expect(summary).toMatch(/1.*1.*3.*1/);
  });

  it("shows the approved state and pauses every link of the app through Step-Up", async () => {
    let calls = 0;
    h.request.mockImplementation(async (path: string) => {
      if (path.endsWith("/links")) return { links };
      if (path.endsWith("/sync/pause")) {
        calls += 1;
        if (calls === 1) throw stepUpRequired();
        return { paused: 1 };
      }
      return {};
    });
    wrap(
      <PluginSyncPanel
        plugin={plugin(["source.calendar:read", "source.calendar:write"])}
      />,
    );
    await screen.findByTestId("plugin-sync-contract-calendar");
    expect(
      screen.getByTestId("plugin-sync-contract-calendar").textContent,
    ).toContain("console.sync.plugin.scope_approved");
    await waitFor(() =>
      expect(screen.getByTestId("plugin-sync-pause")).toHaveProperty(
        "disabled",
        false,
      ),
    );
    await click(screen.getByTestId("plugin-sync-pause"));
    const dialog = await screen.findByRole("dialog");
    await click(within(dialog).getByText("console.sync.plugin.pause_all"));
    await click(await screen.findByText("Verify Step-Up"));
    await waitFor(() => expect(calls).toBe(2));
    expect(h.request).toHaveBeenCalledWith(
      "/api/v1/console/plugins/acme/sync/pause",
      expect.objectContaining({
        method: "POST",
        headers: { "X-UrMail-Step-Up": "tok-1" },
      }),
    );
  });
  const diagnostics = {
    breakers: [
      { kind: "plugin", key: "acme", state: "open", links: 1 },
      { kind: "host", key: "dav.example.test", state: "closed", links: 2 },
    ],
    tripped_links: [{ id: 41, mailbox_id: 7 }],
    dead_letters: [
      {
        id: 90,
        link_id: 41,
        mailbox_id: 7,
        kind: "calendar",
        op: "upsert",
        attempts: 9,
        error_code: "REJECTED",
        first_enqueued_at: "2027-01-01T00:00:00Z",
        last_enqueued_at: "2027-01-02T00:00:00Z",
        replayable: true,
      },
      {
        id: 91,
        link_id: 41,
        mailbox_id: 7,
        kind: "calendar",
        op: "delete",
        attempts: 3,
        error_code: "TEMPORARY",
        first_enqueued_at: "2027-01-01T00:00:00Z",
        last_enqueued_at: "2027-01-02T00:00:00Z",
        replayable: false,
      },
    ],
    dead_letter_total: 2,
  };

  it("lists breakers and dead letters; scheduling dead letters cannot be replayed", async () => {
    h.request.mockImplementation(async (path: string) =>
      path.includes("/diagnostics")
        ? diagnostics
        : path.endsWith("/links")
          ? { links }
          : {},
    );
    wrap(
      <PluginSyncPanel
        plugin={plugin(["source.calendar:read", "source.calendar:write"])}
      />,
    );
    const panel = await screen.findByTestId("sync-diagnostics");
    await screen.findByTestId("sync-dead-letter-90");
    expect(screen.getByTestId("sync-breaker-plugin-acme")).toBeTruthy();
    expect(
      screen.getByTestId("sync-breaker-host-dav.example.test"),
    ).toBeTruthy();
    expect(screen.getByTestId("sync-diag-tripped")).toBeTruthy();
    expect(screen.getByTestId("sync-dead-letter-replay-90")).toBeTruthy();
    expect(screen.queryByTestId("sync-dead-letter-replay-91")).toBeNull();
    expect(screen.getByTestId("sync-dead-letter-locked-91")).toBeTruthy();
    // 只读诊断：请求带插件 ID 与分页大小
    expect(h.request).toHaveBeenCalledWith(
      "/api/v1/console/workspace-sync/diagnostics?plugin_id=acme&limit=50",
      expect.objectContaining({ cache: "no-store" }),
    );
    expect(panel.textContent).not.toContain("@");
  });

  it("replays a dead letter through Step-Up and refreshes", async () => {
    let replays = 0;
    h.request.mockImplementation(async (path: string) => {
      if (path.includes("/diagnostics")) return diagnostics;
      if (path.endsWith("/links")) return { links };
      if (path.endsWith("/dead-letters/90/replay")) {
        replays += 1;
        if (replays === 1) throw stepUpRequired();
        return { ok: true };
      }
      return {};
    });
    wrap(
      <PluginSyncPanel
        plugin={plugin(["source.calendar:read", "source.calendar:write"])}
      />,
    );
    await click(await screen.findByTestId("sync-dead-letter-replay-90"));
    const dialog = await screen.findByRole("dialog");
    await click(within(dialog).getByText("console.sync.diag.replay"));
    await click(await screen.findByText("Verify Step-Up"));
    await waitFor(() => expect(replays).toBe(2));
    expect(h.request).toHaveBeenCalledWith(
      "/api/v1/console/workspace-sync/dead-letters/90/replay",
      expect.objectContaining({
        method: "POST",
        headers: { "X-UrMail-Step-Up": "tok-1" },
      }),
    );
    await waitFor(() =>
      expect(h.toastSuccess).toHaveBeenCalledWith("console.sync.diag.replayed"),
    );
  });

  it("hides replay from non-super-admins (read-only diagnostics)", async () => {
    h.isSuperAdmin = false;
    h.request.mockImplementation(async (path: string) =>
      path.includes("/diagnostics")
        ? diagnostics
        : path.endsWith("/links")
          ? { links }
          : {},
    );
    wrap(<PluginSyncPanel plugin={plugin(["source.calendar:read"])} />);
    await screen.findByTestId("sync-dead-letter-90");
    expect(screen.queryByTestId("sync-dead-letter-replay-90")).toBeNull();
  });
});
