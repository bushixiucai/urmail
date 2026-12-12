import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiRequestError } from "@/lib/api/client";
import {
  PluginRuntimeStatusPanel,
  publishedEventId,
} from "./plugin-runtime-status-panel";
import * as platformApi from "./app-platform-api";
import type { ExtendedPluginRecord } from "./types";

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

vi.mock("./app-platform-api", async (importOriginal) => ({
  ...(await importOriginal<typeof platformApi>()),
  getRuntimeStats: vi.fn(),
}));

const plugin = {
  id: "crm",
  plugin_id: "crm",
  enabled: true,
  manifest: {
    id: "crm",
    version: "1.0.0",
    events_published: [
      { name: "deal.won", subject: "mailbox" },
      { name: "audit.flag", version: 2, subject: "admin" },
    ],
    providers: {
      event_subscriptions: [
        { event: "plugin.billing.invoice.paid.v1" },
        { event: "mail.received" },
      ],
    },
  },
} as unknown as ExtendedPluginRecord;

const stats: platformApi.RuntimeStats = {
  plugin_id: "crm",
  window_hours: 24,
  generated_at: "2026-12-11T10:00:00Z",
  jobs: {
    queued: 3,
    running: 1,
    failed: 2,
    failed_24h: 1,
    succeeded_24h: 40,
    oldest_queued_at: "2026-12-11T10:05:00Z",
    recent_failures: [
      {
        id: 9,
        export: "sync_deals",
        attempt: 5,
        max_attempts: 5,
        error_code: "HANDLER_FAILED",
        finished_at: "2026-12-11T09:00:00Z",
      },
    ],
  },
  activity: [
    {
      kind: "capability_call",
      direction: "outgoing",
      total: 12,
      failed: 2,
      avg_ms: 35,
      last_at: "2026-12-11T09:50:00Z",
    },
    {
      kind: "event_publish",
      direction: "outgoing",
      total: 7,
      failed: 0,
      avg_ms: 4,
      last_at: "2026-12-11T09:55:00Z",
    },
  ],
};

describe("publishedEventId", () => {
  it("builds the namespaced event id and keeps full ids as is", () => {
    expect(publishedEventId("crm", { name: "deal.won" })).toBe(
      "plugin.crm.deal.won.v1",
    );
    expect(publishedEventId("crm", { name: "x", version: 3 })).toBe(
      "plugin.crm.x.v3",
    );
    expect(publishedEventId("crm", { name: "plugin.crm.y.v2" })).toBe(
      "plugin.crm.y.v2",
    );
  });
});

describe("PluginRuntimeStatusPanel", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(platformApi.getRuntimeStats).mockResolvedValue(stats);
  });
  afterEach(cleanup);

  it("renders queue depth, failures and 24h activity", async () => {
    render(<PluginRuntimeStatusPanel plugin={plugin} />);
    const queue = await screen.findByTestId("runtime-stat-queue");
    expect(platformApi.getRuntimeStats).toHaveBeenCalledWith("crm");
    expect(queue.textContent).toContain("4"); // queued 3 + running 1
    expect(screen.getByTestId("runtime-stat-failed").textContent).toContain(
      "2",
    );
    expect(screen.getByTestId("runtime-stat-calls").textContent).toContain(
      "12",
    );
    // 7 published + 0 delivered
    expect(screen.getByTestId("runtime-stat-events").textContent).toContain(
      "7",
    );
    const failures = screen.getByTestId("runtime-job-failures");
    expect(failures.textContent).toContain("sync_deals");
    expect(failures.textContent).toContain("HANDLER_FAILED");
    expect(failures.textContent).toContain("5/5");
  });

  it("lists declared custom events: published with subject, subscribed custom only", async () => {
    render(<PluginRuntimeStatusPanel plugin={plugin} />);
    await screen.findByTestId("runtime-stat-queue");
    const published = screen.getByTestId("runtime-events-published");
    expect(published.textContent).toContain("plugin.crm.deal.won.v1");
    expect(published.textContent).toContain("plugin.crm.audit.flag.v2");
    expect(published.textContent).toContain(
      "page.plugins.runtime.subject_admin",
    );
    const subscribed = screen.getByTestId("runtime-events-subscribed");
    expect(subscribed.textContent).toContain("plugin.billing.invoice.paid.v1");
    expect(subscribed.textContent).not.toContain("mail.received");
  });

  it("shows an empty state when there is no recent activity", async () => {
    vi.mocked(platformApi.getRuntimeStats).mockResolvedValue({
      ...stats,
      jobs: {
        ...stats.jobs,
        queued: 0,
        running: 0,
        failed: 0,
        recent_failures: [],
      },
      activity: [],
    });
    render(<PluginRuntimeStatusPanel plugin={plugin} />);
    expect(await screen.findByTestId("runtime-activity-empty")).toBeTruthy();
    expect(screen.queryByTestId("runtime-job-failures")).toBeNull();
  });

  it("shows an error state and recovers on retry", async () => {
    vi.mocked(platformApi.getRuntimeStats)
      .mockRejectedValueOnce(
        new ApiRequestError(500, { error: { code: "INTERNAL_ERROR" } }),
      )
      .mockResolvedValueOnce(stats);
    render(<PluginRuntimeStatusPanel plugin={plugin} />);
    expect(await screen.findByText("generic:INTERNAL_ERROR")).toBeTruthy();
    // Declared events come from the manifest and stay visible while the stats failed.
    expect(screen.getByTestId("runtime-events-published")).toBeTruthy();
    await act(async () =>
      fireEvent.click(screen.getByRole("button", { name: "action.retry" })),
    );
    expect(await screen.findByTestId("runtime-stat-queue")).toBeTruthy();
    expect(platformApi.getRuntimeStats).toHaveBeenCalledTimes(2);
  });
});
