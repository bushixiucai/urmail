import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DeliveryPage } from "./delivery-page";

const authState = vi.hoisted(() => ({
  permissions: ["delivery:read", "delivery:manage"] as string[],
  domainScope: "all" as "all" | "selected",
}));

const mockRequest = vi.hoisted(() => vi.fn());

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: { defaultValue?: string; id?: string }) =>
      opts?.defaultValue ?? key,
    i18n: { language: "zh-CN" },
  }),
}));

vi.mock("@/app/auth-context", () => ({
  useOptionalAuth: () => ({
    hasPermission: (p: string) => authState.permissions.includes(p),
    domainScope: authState.domainScope,
  }),
}));

vi.mock("@/lib/api/client", () => ({
  request: mockRequest,
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    err instanceof Error ? err.message : "REQUEST_FAILED",
}));

vi.mock("@/components/ui/toast", () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}));

const sampleHealth = {
  terminal_recipients: 120,
  accepted_recipients: 114,
  acceptance_rate: 0.95,
  recipient_outcomes: {
    sent: 114,
    bounced: 4,
    expired: 2,
    deferred: 3,
  },
  fresh: true,
  collection_gap: false,
  observed_at: "2026-12-06T03:00:00Z",
};

const sampleQueue = {
  observed_at: "2026-12-06T03:01:00Z",
  truncated: false,
  entries: [
    {
      queue_id: "Q99123A",
      queue_name: "deferred",
      arrival_time: 1765000000,
      sender: "noreply@acme.example",
      message_size: 4096,
      recipients: [
        {
          address: "bob@remote.example",
          delay_reason: "450 4.2.1 Temporary rate limit",
        },
      ],
    },
  ],
};

function renderDelivery() {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <DeliveryPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("DeliveryPage", () => {
  beforeEach(() => {
    authState.permissions = ["delivery:read", "delivery:manage"];
    authState.domainScope = "all";
    mockRequest.mockReset();
    mockRequest.mockImplementation(
      (path: string, opts?: { method?: string }) => {
        if (path.startsWith("/api/v1/mail/health")) {
          return Promise.resolve(sampleHealth);
        }
        if (path === "/api/v1/mail/queue" && !opts?.method) {
          return Promise.resolve(sampleQueue);
        }
        return Promise.resolve({ ok: true });
      },
    );
  });

  afterEach(() => {
    cleanup();
  });

  it("renders health KPIs and queue table", async () => {
    renderDelivery();

    expect(await screen.findByText("95.00%")).toBeTruthy();
    expect(screen.getByText("114")).toBeTruthy();
    expect(screen.getByText("120")).toBeTruthy();
    expect(screen.getByText("delivery.fresh")).toBeTruthy();

    expect(await screen.findByText("Q99123A")).toBeTruthy();
    expect(screen.getByText("noreply@acme.example")).toBeTruthy();
    expect(screen.getByText("bob@remote.example")).toBeTruthy();
    expect(screen.getByText("450 4.2.1 Temporary rate limit")).toBeTruthy();
  });

  it("supports flush all, retry one, DetailDrawer inspection, and ConfirmDialog delete", async () => {
    renderDelivery();

    await screen.findByText("Q99123A");

    // Flush all
    fireEvent.click(screen.getByRole("button", { name: "立即重试全部队列" }));
    await waitFor(() => {
      expect(mockRequest).toHaveBeenCalledWith("/api/v1/mail/queue/flush", {
        method: "POST",
        body: {},
      });
    });

    // Retry single entry
    fireEvent.click(screen.getByRole("button", { name: "重试" }));
    await waitFor(() => {
      expect(mockRequest).toHaveBeenCalledWith("/api/v1/mail/queue/flush", {
        method: "POST",
        body: { queue_id: "Q99123A" },
      });
    });

    // Open DetailDrawer
    fireEvent.click(screen.getByRole("button", { name: "详情" }));
    expect(await screen.findByText("收件人与延迟原因")).toBeTruthy();
    expect(
      screen.getAllByText("450 4.2.1 Temporary rate limit").length,
    ).toBeGreaterThanOrEqual(2);

    // Close DetailDrawer before interacting with the table row delete button
    fireEvent.keyDown(screen.getByRole("dialog"), { key: "Escape" });
    await waitFor(() => {
      expect(screen.queryByText("收件人与延迟原因")).toBeNull();
    });

    // Click delete button on table row to open ConfirmDialog
    fireEvent.click(screen.getByRole("button", { name: "action.delete" }));
    expect(await screen.findByText("确认从队列中删除邮件")).toBeTruthy();

    const confirmBtn = screen.getByRole("button", { name: "action.delete" });
    fireEvent.click(confirmBtn);
    await waitFor(() => {
      expect(mockRequest).toHaveBeenCalledWith("/api/v1/mail/queue/Q99123A", {
        method: "DELETE",
      });
    });
  });

  it("hides management actions for read-only admins and flush-all for selected domain scope", async () => {
    authState.permissions = ["delivery:read"];
    renderDelivery();

    await screen.findByText("Q99123A");

    expect(
      screen.queryByRole("button", { name: "立即重试全部队列" }),
    ).toBeNull();
    expect(screen.queryByRole("button", { name: "重试" })).toBeNull();
    expect(screen.queryByRole("button", { name: "action.delete" })).toBeNull();
    expect(screen.getByRole("button", { name: "详情" })).toBeTruthy();

    cleanup();

    // Selected domain scope with delivery:manage hides flush-all but keeps row actions
    authState.permissions = ["delivery:read", "delivery:manage"];
    authState.domainScope = "selected";
    renderDelivery();

    await screen.findByText("Q99123A");
    expect(
      screen.queryByRole("button", { name: "立即重试全部队列" }),
    ).toBeNull();
    expect(screen.getByRole("button", { name: "重试" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "action.delete" })).toBeTruthy();
  });
});
