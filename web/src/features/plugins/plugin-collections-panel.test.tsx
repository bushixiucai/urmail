import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiRequestError } from "@/lib/api/client";
import {
  CollectionDataManagement,
  PluginCollectionsPanel,
} from "./plugin-collections-panel";
import { parseQuotaInput } from "./plugin-collection-dialogs";
import * as platformApi from "./app-platform-api";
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
    `error.${(err as { code?: string }).code ?? "unknown"}`,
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

// Mirrors the real dialog: close first, then report the token.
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
        <button type="button" onClick={() => onOpenChange(false)}>
          Cancel Step-Up
        </button>
      </div>
    ) : null,
}));

vi.mock("./app-platform-api", async (importOriginal) => ({
  ...(await importOriginal<typeof platformApi>()),
  listPluginCollections: vi.fn(),
  putCollectionQuota: vi.fn(),
  purgeCollectionData: vi.fn(),
}));

const stepUpRequired = () =>
  new ApiRequestError(403, { error: { code: "STEP_UP_REQUIRED" } });
const appEnabled = () =>
  new ApiRequestError(409, { error: { code: "COLLECTION_APP_ENABLED" } });
const confirmMismatch = () =>
  new ApiRequestError(400, {
    error: { code: "COLLECTION_CONFIRM_MISMATCH" },
  });

function makePlugin(enabled: boolean): ExtendedPluginRecord {
  return {
    id: "crm",
    plugin_id: "crm",
    enabled,
    manifest: {
      id: "crm",
      version: "1.0.0",
      collections: [
        {
          name: "deals",
          schema_version: 2,
          visibility: ["owner", "scoped"],
          indexes: [
            { name: "by_stage", fields: ["stage", "updated_at"] },
            { name: "uniq_key", fields: ["key"], unique: true },
          ],
          quota: { max_records: 5000, max_bytes: 5 * 1024 * 1024 },
          retention: { soft_delete_days: 14 },
        },
        { name: "notes" },
      ],
    },
  } as unknown as ExtendedPluginRecord;
}

const dealsInfo: platformApi.CollectionAdminInfo = {
  name: "deals",
  status: "active",
  schema_version: 2,
  visibility: ["owner", "scoped"],
  soft_delete_days: 14,
  pending_fields: [],
  record_count: 4500,
  byte_count: 1024 * 1024,
  max_records: 5000,
  max_bytes: 5 * 1024 * 1024,
  declared_max_records: 5000,
  declared_max_bytes: 5 * 1024 * 1024,
  quota_overridden: false,
};
const notesInfo: platformApi.CollectionAdminInfo = {
  ...dealsInfo,
  name: "notes",
  record_count: 3,
  byte_count: 300,
  max_records: 100,
  max_bytes: 1024 * 1024,
  declared_max_records: 100_000,
  declared_max_bytes: 100 * 1024 * 1024,
  quota_overridden: true,
};

const list = vi.mocked(platformApi.listPluginCollections);
const putQuota = vi.mocked(platformApi.putCollectionQuota);
const purge = vi.mocked(platformApi.purgeCollectionData);

beforeEach(() => {
  h.isSuperAdmin = true;
  list.mockResolvedValue({
    plugin_id: "crm",
    installed: true,
    collections: [dealsInfo, notesInfo],
    totals: {
      collections: 2,
      record_count: 4503,
      byte_count: 1024 * 1024 + 300,
    },
  });
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

async function renderPanel(enabled = false) {
  render(<PluginCollectionsPanel plugin={makePlugin(enabled)} />);
  await screen.findByTestId("collection-usage-records-deals");
}

describe("PluginCollectionsPanel: usage and display", () => {
  it("shows effective quota, usage progress bars and the overridden badge", async () => {
    await renderPanel();
    const row = screen.getByTestId("collection-row-deals");
    expect(row.textContent).toContain("by_stage");
    expect(row.textContent).toContain("uniq_key");
    expect(row.textContent).toContain('"records":5000');
    expect(row.textContent).toContain('"bytes":"5 MiB"');
    expect(row.textContent).toContain('"days":14');
    const records = screen
      .getByTestId("collection-usage-records-deals")
      .querySelector('[role="progressbar"]');
    expect(records?.getAttribute("aria-valuenow")).toBe("90");
    expect(
      screen
        .getByTestId("collection-usage-bytes-deals")
        .querySelector('[role="progressbar"]')
        ?.getAttribute("aria-valuenow"),
    ).toBe("20");
    // The effective (overridden) quota wins over the manifest default.
    expect(screen.getByTestId("collection-row-notes").textContent).toContain(
      '"records":100,',
    );
    expect(screen.getByTestId("collection-overridden-notes")).toBeTruthy();
    expect(screen.queryByTestId("collection-overridden-deals")).toBeNull();
  });

  it("falls back to declared values with a pending hint when the API fails", async () => {
    list.mockRejectedValue(
      new ApiRequestError(503, { error: { code: "SERVICE_UNAVAILABLE" } }),
    );
    render(<PluginCollectionsPanel plugin={makePlugin(false)} />);
    await screen.findByText("error.SERVICE_UNAVAILABLE");
    const deals = screen.getByTestId("collection-row-deals");
    expect(deals.textContent).toContain('"records":5000');
    expect(deals.textContent).toContain(
      "page.plugins.collections.usage_pending",
    );
    // No usage info → no write actions to offer.
    expect(screen.queryByTestId("collection-purge-deals")).toBeNull();
    const bare = screen.getByTestId("collection-row-notes");
    expect(bare.textContent).toContain('"records":100000');
    expect(bare.textContent).toContain('"days":30');
  });

  it("lists server-only (retired) collections with their status", async () => {
    list.mockResolvedValue({
      plugin_id: "crm",
      installed: false,
      collections: [{ ...notesInfo, name: "legacy", status: "retired" }],
      totals: { collections: 1, record_count: 3, byte_count: 300 },
    });
    render(
      <PluginCollectionsPanel
        plugin={
          {
            ...makePlugin(false),
            manifest: { id: "crm", version: "1.0.0" },
          } as ExtendedPluginRecord
        }
      />,
    );
    await screen.findByTestId("collection-row-legacy");
    expect(screen.getByTestId("collection-status-legacy").textContent).toBe(
      "page.plugins.collections.status_retired",
    );
  });

  it("shows an empty state when the app declares and stores no collections", async () => {
    list.mockResolvedValue({
      plugin_id: "crm",
      installed: true,
      collections: [],
      totals: { collections: 0, record_count: 0, byte_count: 0 },
    });
    render(
      <PluginCollectionsPanel
        plugin={
          {
            ...makePlugin(false),
            manifest: { id: "crm", version: "1.0.0" },
          } as ExtendedPluginRecord
        }
      />,
    );
    expect(await screen.findByTestId("collections-empty")).toBeTruthy();
    expect(screen.queryByTestId("collections-purge-all")).toBeNull();
  });
});

describe("PluginCollectionsPanel: permissions", () => {
  it("hides every write action for non-super-admins but keeps usage visible", async () => {
    h.isSuperAdmin = false;
    await renderPanel();
    expect(screen.getByTestId("collections-readonly-hint")).toBeTruthy();
    expect(screen.queryByTestId("collection-quota-deals")).toBeNull();
    expect(screen.queryByTestId("collection-purge-deals")).toBeNull();
    expect(screen.queryByTestId("collections-purge-all")).toBeNull();
    expect(screen.getByTestId("collection-usage-records-deals")).toBeTruthy();
    expect(putQuota).not.toHaveBeenCalled();
    expect(purge).not.toHaveBeenCalled();
  });
});

describe("PluginCollectionsPanel: quota override", () => {
  it("submits both fields (MiB converted to bytes) through Step-Up", async () => {
    putQuota.mockRejectedValueOnce(stepUpRequired()).mockResolvedValueOnce({
      ...dealsInfo,
      max_records: 9000,
      max_bytes: 8 * 1048576,
      quota_overridden: true,
    });
    await renderPanel();
    fireEvent.click(screen.getByTestId("collection-quota-deals"));
    const records = (await screen.findByTestId(
      "collection-quota-records",
    )) as HTMLInputElement;
    const mib = screen.getByTestId("collection-quota-mib") as HTMLInputElement;
    expect(records.value).toBe("5000");
    expect(mib.value).toBe("5");
    fireEvent.change(records, { target: { value: "9000" } });
    fireEvent.change(mib, { target: { value: "8" } });
    fireEvent.click(screen.getByTestId("collection-quota-submit"));

    fireEvent.click(await screen.findByText("Verify Step-Up"));
    await waitFor(() => expect(putQuota).toHaveBeenCalledTimes(2));
    expect(putQuota).toHaveBeenNthCalledWith(
      1,
      "crm",
      "deals",
      { max_records: 9000, max_bytes: 8 * 1048576 },
      undefined,
    );
    expect(putQuota).toHaveBeenNthCalledWith(
      2,
      "crm",
      "deals",
      { max_records: 9000, max_bytes: 8 * 1048576 },
      "tok-1",
    );
    await waitFor(() =>
      expect(h.toastSuccess).toHaveBeenCalledWith(
        "page.plugins.collections.quota_saved",
      ),
    );
    await waitFor(() =>
      expect(screen.getByTestId("collection-overridden-deals")).toBeTruthy(),
    );
  });

  it("restores the declared value by sending zeros", async () => {
    putQuota.mockResolvedValue({ ...notesInfo, quota_overridden: false });
    await renderPanel();
    fireEvent.click(screen.getByTestId("collection-quota-notes"));
    fireEvent.click(await screen.findByTestId("collection-quota-reset"));
    fireEvent.click(screen.getByTestId("collection-quota-submit"));
    await waitFor(() =>
      expect(putQuota).toHaveBeenCalledWith(
        "crm",
        "notes",
        { max_records: 0, max_bytes: 0 },
        undefined,
      ),
    );
  });

  it("rejects invalid input locally without calling the API", async () => {
    await renderPanel();
    fireEvent.click(screen.getByTestId("collection-quota-deals"));
    fireEvent.change(await screen.findByTestId("collection-quota-records"), {
      target: { value: "-3" },
    });
    fireEvent.click(screen.getByTestId("collection-quota-submit"));
    expect(
      await screen.findByText("error.COLLECTION_QUOTA_INVALID"),
    ).toBeTruthy();
    expect(putQuota).not.toHaveBeenCalled();
  });

  it("does not call the API when Step-Up is cancelled", async () => {
    putQuota.mockRejectedValueOnce(stepUpRequired());
    await renderPanel();
    fireEvent.click(screen.getByTestId("collection-quota-deals"));
    fireEvent.click(await screen.findByTestId("collection-quota-submit"));
    fireEvent.click(await screen.findByText("Cancel Step-Up"));
    await waitFor(() =>
      expect(screen.queryByTestId("mock-step-up")).toBeNull(),
    );
    expect(putQuota).toHaveBeenCalledTimes(1);
    expect(h.toastError).not.toHaveBeenCalled();
  });
});

describe("PluginCollectionsPanel: purge", () => {
  it("requires typing the app ID before the confirm button is enabled", async () => {
    await renderPanel();
    fireEvent.click(screen.getByTestId("collection-purge-deals"));
    const dialog = await screen.findByTestId("collection-purge-dialog");
    expect(dialog.textContent).toContain(
      "page.plugins.collections.purge_irreversible",
    );
    const btn = screen.getByTestId(
      "collection-purge-confirm-btn",
    ) as HTMLButtonElement;
    expect(btn.disabled).toBe(true);
    const input = screen.getByTestId("collection-purge-confirm-input");
    fireEvent.change(input, { target: { value: "crm2" } });
    expect(btn.disabled).toBe(true);
    fireEvent.change(input, { target: { value: "crm" } });
    expect(btn.disabled).toBe(false);
    expect(purge).not.toHaveBeenCalled();
  });

  it("purges one collection with confirm=<app id> through Step-Up and reloads", async () => {
    purge
      .mockRejectedValueOnce(stepUpRequired())
      .mockResolvedValueOnce({ collections: 1, records: 4500 });
    await renderPanel();
    fireEvent.click(screen.getByTestId("collection-purge-deals"));
    fireEvent.change(
      await screen.findByTestId("collection-purge-confirm-input"),
      {
        target: { value: "crm" },
      },
    );
    fireEvent.click(screen.getByTestId("collection-purge-confirm-btn"));
    fireEvent.click(await screen.findByText("Verify Step-Up"));
    await waitFor(() => expect(purge).toHaveBeenCalledTimes(2));
    expect(purge).toHaveBeenNthCalledWith(1, "crm", "deals", "crm", undefined);
    expect(purge).toHaveBeenNthCalledWith(2, "crm", "deals", "crm", "tok-1");
    await waitFor(() =>
      expect(h.toastSuccess).toHaveBeenCalledWith(
        'page.plugins.collections.purge_done|{"collections":1,"records":4500}',
      ),
    );
    expect(list).toHaveBeenCalledTimes(2);
  });

  it("purges the whole app via the app-level button", async () => {
    purge.mockResolvedValue({ collections: 2, records: 4503 });
    await renderPanel();
    fireEvent.click(screen.getByTestId("collections-purge-all"));
    fireEvent.change(
      await screen.findByTestId("collection-purge-confirm-input"),
      {
        target: { value: "crm" },
      },
    );
    fireEvent.click(screen.getByTestId("collection-purge-confirm-btn"));
    await waitFor(() =>
      expect(purge).toHaveBeenCalledWith("crm", null, "crm", undefined),
    );
  });

  it("surfaces 409 COLLECTION_APP_ENABLED and warns inside the dialog when the app is enabled", async () => {
    purge.mockRejectedValue(appEnabled());
    await renderPanel(true);
    fireEvent.click(screen.getByTestId("collection-purge-deals"));
    const dialog = await screen.findByTestId("collection-purge-dialog");
    expect(dialog.textContent).toContain("error.COLLECTION_APP_ENABLED");
    fireEvent.change(screen.getByTestId("collection-purge-confirm-input"), {
      target: { value: "crm" },
    });
    fireEvent.click(screen.getByTestId("collection-purge-confirm-btn"));
    await waitFor(() =>
      expect(h.toastError).toHaveBeenCalledWith("error.COLLECTION_APP_ENABLED"),
    );
    expect(h.toastSuccess).not.toHaveBeenCalled();
  });

  it("surfaces 400 COLLECTION_CONFIRM_MISMATCH from the server", async () => {
    purge.mockRejectedValue(confirmMismatch());
    await renderPanel();
    fireEvent.click(screen.getByTestId("collection-purge-deals"));
    fireEvent.change(
      await screen.findByTestId("collection-purge-confirm-input"),
      {
        target: { value: "crm" },
      },
    );
    fireEvent.click(screen.getByTestId("collection-purge-confirm-btn"));
    await waitFor(() =>
      expect(h.toastError).toHaveBeenCalledWith(
        "error.COLLECTION_CONFIRM_MISMATCH",
      ),
    );
  });

  it("does not purge when Step-Up is cancelled", async () => {
    purge.mockRejectedValueOnce(stepUpRequired());
    await renderPanel();
    fireEvent.click(screen.getByTestId("collection-purge-deals"));
    fireEvent.change(
      await screen.findByTestId("collection-purge-confirm-input"),
      {
        target: { value: "crm" },
      },
    );
    fireEvent.click(screen.getByTestId("collection-purge-confirm-btn"));
    fireEvent.click(await screen.findByText("Cancel Step-Up"));
    await waitFor(() =>
      expect(screen.queryByTestId("mock-step-up")).toBeNull(),
    );
    expect(purge).toHaveBeenCalledTimes(1);
    expect(h.toastSuccess).not.toHaveBeenCalled();
    expect(h.toastError).not.toHaveBeenCalled();
  });
});

describe("CollectionDataManagement", () => {
  it("renders read-only usage without buttons unless canManage", () => {
    const { rerender } = render(
      <CollectionDataManagement
        collection={{ name: "deals" }}
        info={dealsInfo}
      />,
    );
    expect(screen.queryByTestId("collection-purge-deals")).toBeNull();
    const onPurge = vi.fn();
    const onOverrideQuota = vi.fn();
    rerender(
      <CollectionDataManagement
        collection={{ name: "deals" }}
        info={dealsInfo}
        canManage
        onPurge={onPurge}
        onOverrideQuota={onOverrideQuota}
      />,
    );
    fireEvent.click(screen.getByTestId("collection-purge-deals"));
    fireEvent.click(screen.getByTestId("collection-quota-deals"));
    expect(onPurge).toHaveBeenCalledWith("deals");
    expect(onOverrideQuota).toHaveBeenCalledWith("deals");
  });
});

describe("parseQuotaInput", () => {
  it("accepts non-negative numbers and converts MiB to bytes", () => {
    expect(parseQuotaInput("10", "1.5")).toEqual({
      max_records: 10,
      max_bytes: 1572864,
    });
    expect(parseQuotaInput("0", "0")).toEqual({ max_records: 0, max_bytes: 0 });
  });
  it("rejects negatives, fractions of records, junk and over-cap values", () => {
    expect(parseQuotaInput("-1", "1")).toBeNull();
    expect(parseQuotaInput("1.5", "1")).toBeNull();
    expect(parseQuotaInput("abc", "1")).toBeNull();
    expect(parseQuotaInput("1", "")).toBeNull();
    expect(parseQuotaInput("1000000001", "1")).toBeNull();
    expect(parseQuotaInput("1", "1048577")).toBeNull();
  });
});
