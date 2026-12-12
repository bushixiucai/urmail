import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiRequestError } from "@/lib/api/client";
import { PluginPipelinePanel } from "./plugin-pipeline-panel";
import * as api from "./pipeline-api";
import type { ExtendedPluginRecord } from "./types";

const h = vi.hoisted(() => ({
  isSuperAdmin: true,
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

vi.mock("./pipeline-api", async (importOriginal) => ({
  ...(await importOriginal<typeof api>()),
  getPipeline: vi.fn(),
  putPipeline: vi.fn(),
  requeuePipelineDead: vi.fn(),
  listScanFindings: vi.fn(),
  listExportTargets: vi.fn(),
  listArchiveExports: vi.fn(),
}));

const plugin = {
  id: "scanner",
  plugin_id: "scanner",
  enabled: true,
  manifest: { id: "scanner", name: "Scanner", version: "1.0.0" },
} as unknown as ExtendedPluginRecord;

function view(overrides: Partial<api.PipelineView> = {}): api.PipelineView {
  return {
    plugin_id: "scanner",
    declared_stages: ["after_store", "attachment_scan"],
    settings: {
      plugin_id: "scanner",
      stages: ["after_store"],
      timeout_ms: 0,
      scan_fail_mode: "open",
      content_granted: false,
      max_per_minute: 120,
      daily_budget: 100000,
    },
    stats: {
      after_store_delivered: 42,
      after_store_pending: 1,
      after_store_dead: 2,
      rule_actions_applied: 0,
      rule_actions_failed: 0,
      scan_findings: 3,
      scan_quarantined: 1,
      exports_succeeded: 0,
      exports_failed: 0,
    },
    scopes: { content_approved: true },
    ...overrides,
  };
}

async function click(el: HTMLElement) {
  await act(async () => fireEvent.click(el));
}

describe("PluginPipelinePanel", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    h.isSuperAdmin = true;
    vi.mocked(api.getPipeline).mockResolvedValue(view());
    vi.mocked(api.listScanFindings).mockResolvedValue([]);
    vi.mocked(api.listExportTargets).mockResolvedValue([]);
    vi.mocked(api.listArchiveExports).mockResolvedValue([]);
    vi.mocked(api.putPipeline).mockResolvedValue(view().settings);
    vi.mocked(api.requeuePipelineDead).mockResolvedValue(2);
  });

  afterEach(cleanup);

  it("renders nothing when the app declares no pipeline stage", async () => {
    vi.mocked(api.getPipeline).mockResolvedValue(view({ declared_stages: [] }));
    const { container } = render(<PluginPipelinePanel plugin={plugin} />);
    await waitFor(() =>
      expect(api.getPipeline).toHaveBeenCalledWith("scanner"),
    );
    await waitFor(() => expect(container.querySelector("section")).toBeNull());
  });

  it("shows stats and only the declared stages", async () => {
    render(<PluginPipelinePanel plugin={plugin} />);
    expect(await screen.findByTestId("pipeline-stages")).toBeTruthy();
    expect(screen.getByTestId("pipeline-stat-delivered").textContent).toContain(
      "42",
    );
    expect(screen.getByTestId("pipeline-stage-after_store")).toBeTruthy();
    expect(screen.getByTestId("pipeline-stage-attachment_scan")).toBeTruthy();
    expect(screen.queryByTestId("pipeline-stage-archive_export")).toBeNull();
  });

  it("saves changed settings through Step-Up", async () => {
    vi.mocked(api.putPipeline)
      .mockRejectedValueOnce(
        new ApiRequestError(403, { error: { code: "STEP_UP_REQUIRED" } }),
      )
      .mockResolvedValueOnce(view().settings);
    render(<PluginPipelinePanel plugin={plugin} />);
    await click(await screen.findByTestId("pipeline-stage-attachment_scan"));
    await click(screen.getByTestId("pipeline-save"));
    await click(await screen.findByText("Verify Step-Up"));
    await waitFor(() => expect(api.putPipeline).toHaveBeenCalledTimes(2));
    const [, body, token] = vi.mocked(api.putPipeline).mock.calls[1];
    expect(body.stages).toEqual(["after_store", "attachment_scan"]);
    expect(token).toBe("tok-1");
    expect(h.toastSuccess).toHaveBeenCalledWith("page.plugins.pipeline.saved");
  });

  it("disables the content grant until the content scope is approved", async () => {
    vi.mocked(api.getPipeline).mockResolvedValue(
      view({ scopes: { content_approved: false } }),
    );
    render(<PluginPipelinePanel plugin={plugin} />);
    const box = await screen.findByTestId("pipeline-content-granted");
    expect(
      box.hasAttribute("disabled") || box.getAttribute("data-disabled"),
    ).toBeTruthy();
  });

  it("is read-only for non super administrators", async () => {
    h.isSuperAdmin = false;
    render(<PluginPipelinePanel plugin={plugin} />);
    await screen.findByTestId("pipeline-stages");
    expect(screen.queryByTestId("pipeline-save")).toBeNull();
    expect(
      screen.getByTestId("pipeline-stage-after_store").hasAttribute("disabled"),
    ).toBe(true);
  });

  it("re-queues dead-lettered tasks", async () => {
    render(<PluginPipelinePanel plugin={plugin} />);
    await click(await screen.findByTestId("pipeline-requeue"));
    await waitFor(() => expect(api.requeuePipelineDead).toHaveBeenCalled());
    expect(h.toastSuccess).toHaveBeenCalled();
  });
});
