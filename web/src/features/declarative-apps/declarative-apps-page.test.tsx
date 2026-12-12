import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiRequestError } from "@/lib/api/client";
import { DeclarativeAppsPage } from "./declarative-apps-page";
import * as api from "./api";
import type {
  DeclarativeAppRecord,
  DeclarativePreview,
  DeclarativeVersionRecord,
} from "./types";

const h = vi.hoisted(() => ({
  isSuperAdmin: true,
  toastSuccess: vi.fn(),
  toastError: vi.fn(),
  toastWarning: vi.fn(),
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
    warning: h.toastWarning,
  }),
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    `generic:${(err as { code?: string }).code ?? "unknown"}`,
}));

const i18n = vi.hoisted(() => {
  const t = (key: string, opts?: Record<string, unknown>) =>
    opts && Object.keys(opts).length > 0
      ? `${key} ${JSON.stringify(opts)}`
      : key;
  const value = { t, i18n: { language: "en", resolvedLanguage: "en" } };
  return { useTranslation: () => value };
});
vi.mock("react-i18next", () => i18n);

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

vi.mock("./api", async (importOriginal) => {
  const actual = await importOriginal<typeof api>();
  return {
    ...actual,
    listDeclarativeApps: vi.fn(),
    previewDeclarativeApp: vi.fn(),
    importDeclarativeApp: vi.fn(),
    getDeclarativeApp: vi.fn(),
    approveDeclarativeApp: vi.fn(),
    enableDeclarativeApp: vi.fn(),
    disableDeclarativeApp: vi.fn(),
    listDeclarativeVersions: vi.fn(),
    rollbackDeclarativeApp: vi.fn(),
    exportDeclarativeApp: vi.fn(),
    uninstallDeclarativeApp: vi.fn(),
  };
});

const m = vi.mocked(api);

const stepUpRequired = () =>
  new ApiRequestError(401, { error: { code: "STEP_UP_REQUIRED" } });

const APP: DeclarativeAppRecord = {
  id: "local.crm",
  version: "1.0.0",
  active_version: "1.0.0",
  image_digest: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  approved_by_operator: true,
  enabled: true,
  manifest: {
    id: "local.crm",
    name: "Mini CRM",
    version: "1.0.0",
    scopes: ["collections:read"],
    collections: [
      {
        name: "deals",
        schema: {
          properties: {
            title: { type: "string" },
            amount: { type: "number" },
            stage: { type: "string", enum: ["lead", "won"] },
          },
        },
      },
    ],
    views: [
      {
        id: "main",
        title: "Deals",
        dsl: {
          dsl: 1,
          data: {
            deals: { kind: "collection", collection: "deals", limit: 10 },
          },
          root: {
            type: "list",
            source: "deals",
            item: { title: { $expr: "row.title" } },
          },
        },
      },
    ],
  },
};

const PENDING_APP: DeclarativeAppRecord = {
  ...APP,
  id: "local.todo",
  approved_by_operator: false,
  enabled: false,
  manifest: {
    ...APP.manifest,
    id: "local.todo",
    name: "Todo",
    events_published: [{ name: "todo.done", subject: "mailbox" }],
  },
  permission_diff: { added_collections: ["deals"] },
};

const VALID_PREVIEW: DeclarativePreview = {
  valid: true,
  issues: [],
  app_id: "local.new",
  name: "New app",
  version: "0.1.0",
  digest: "sha256:new-digest",
  unsigned: true,
  action: "install",
  compatible: true,
  permissions: {
    collections: ["notes"],
    published_events: ["note.created:mailbox"],
  },
  permission_diff: { added_collections: ["notes"] },
  summary: {
    collections: 1,
    views: 1,
    forms: 0,
    operations: 0,
    reminders: 0,
    bytes: 10,
  },
};

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <DeclarativeAppsPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

async function pasteAndDryRun(text = '{"id":"local.new"}') {
  fireEvent.change(await screen.findByTestId("declarative-import-text"), {
    target: { value: text },
  });
  fireEvent.click(screen.getByTestId("declarative-dry-run"));
}

async function openRowMenu(appId: string) {
  const trigger = await screen.findByTestId(`declarative-actions-${appId}`);
  fireEvent.keyDown(trigger, { key: "Enter" });
}

describe("DeclarativeAppsPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    h.isSuperAdmin = true;
    m.listDeclarativeApps.mockResolvedValue([APP, PENDING_APP]);
  });
  afterEach(cleanup);

  it("lists apps with the unsigned badge, version, digest and status", async () => {
    renderPage();
    const row = (await screen.findByText("Mini CRM")).closest("tr")!;
    expect(within(row).getByText("Mini CRM")).toBeTruthy();
    expect(within(row).getByText("v1.0.0")).toBeTruthy();
    expect(within(row).getByText(/sha256:aaaa/)).toBeTruthy();
    expect(
      within(row).getByTestId("declarative-unsigned-local.crm").textContent,
    ).toBe("declarative_app.unsigned_badge");
    expect(
      within(row).getByText("declarative_app.status.enabled"),
    ).toBeTruthy();
    const pending = screen.getByText("Todo").closest("tr")!;
    expect(
      within(pending).getByText("declarative_app.status.pending"),
    ).toBeTruthy();
  });

  describe("import", () => {
    it("shows the DSL issue list for an invalid document and blocks import", async () => {
      m.previewDeclarativeApp.mockResolvedValue({
        valid: false,
        unsigned: true,
        permissions: {},
        permission_diff: {},
        issues: [
          {
            path: "/views/0/dsl/root",
            code: "DSL_UNKNOWN_FIELD",
            message: "nope",
          },
          { path: "/collections/0", code: "COLLECTION_BAD", message: "bad" },
        ],
      });
      renderPage();
      await pasteAndDryRun();
      const issues = await screen.findByTestId("declarative-issues");
      expect(within(issues).getByText("DSL_UNKNOWN_FIELD")).toBeTruthy();
      expect(within(issues).getByText("/collections/0")).toBeTruthy();
      expect(
        (screen.getByTestId("declarative-confirm-import") as HTMLButtonElement)
          .disabled,
      ).toBe(true);
    });

    it("shows the permission / collection / event diff and imports behind Step-Up", async () => {
      m.previewDeclarativeApp.mockResolvedValue(VALID_PREVIEW);
      m.importDeclarativeApp
        .mockRejectedValueOnce(stepUpRequired())
        .mockResolvedValue({
          staged: false,
          unchanged: false,
          plugin: { ...APP, id: "local.new" },
        });
      renderPage();
      await pasteAndDryRun();
      const perms = await screen.findByTestId("declarative-permissions");
      expect(within(perms).getByText("notes")).toBeTruthy();
      expect(within(perms).getByText("note.created:mailbox")).toBeTruthy();
      // The pasted text is sent as a manifest object, not as a string.
      expect(m.previewDeclarativeApp).toHaveBeenCalledWith({
        id: "local.new",
      });

      fireEvent.click(screen.getByTestId("declarative-confirm-import"));
      fireEvent.click(await screen.findByText("Verify Step-Up"));
      await waitFor(() =>
        expect(m.importDeclarativeApp).toHaveBeenLastCalledWith(
          { id: "local.new" },
          "sha256:new-digest",
          "tok-1",
        ),
      );
      await waitFor(() => expect(h.toastSuccess).toHaveBeenCalled());
      // The panel resets after a successful import.
      expect(
        (screen.getByTestId("declarative-import-text") as HTMLTextAreaElement)
          .value,
      ).toBe("");
    });

    it("does not call the API for text that is not a JSON object", async () => {
      renderPage();
      await pasteAndDryRun("not json");
      await waitFor(() =>
        expect(
          screen.getByText("declarative_app.import.invalid_json"),
        ).toBeTruthy(),
      );
      await pasteAndDryRun("[1,2]");
      expect(m.previewDeclarativeApp).not.toHaveBeenCalled();
      expect(
        (screen.getByTestId("declarative-confirm-import") as HTMLButtonElement)
          .disabled,
      ).toBe(true);
    });

    it("keeps the draft when Step-Up is cancelled", async () => {
      m.previewDeclarativeApp.mockResolvedValue(VALID_PREVIEW);
      m.importDeclarativeApp.mockRejectedValue(stepUpRequired());
      renderPage();
      await pasteAndDryRun();
      await screen.findByTestId("declarative-permissions");
      fireEvent.click(screen.getByTestId("declarative-confirm-import"));
      fireEvent.click(await screen.findByText("Cancel Step-Up"));
      await waitFor(() =>
        expect(
          (
            screen.getByTestId(
              "declarative-confirm-import",
            ) as HTMLButtonElement
          ).disabled,
        ).toBe(false),
      );
      expect(m.importDeclarativeApp).toHaveBeenCalledTimes(1);
      expect(h.toastSuccess).not.toHaveBeenCalled();
      expect(
        (screen.getByTestId("declarative-import-text") as HTMLTextAreaElement)
          .value,
      ).toBe('{"id":"local.new"}');
    });

    it("drops a previous dry run as soon as the document changes", async () => {
      m.previewDeclarativeApp.mockResolvedValue(VALID_PREVIEW);
      renderPage();
      await pasteAndDryRun();
      await screen.findByTestId("declarative-permissions");
      fireEvent.change(screen.getByTestId("declarative-import-text"), {
        target: { value: '{"id":"local.other"}' },
      });
      expect(screen.queryByTestId("declarative-dry-run-result")).toBeNull();
      expect(
        (screen.getByTestId("declarative-confirm-import") as HTMLButtonElement)
          .disabled,
      ).toBe(true);
    });

    it("disables confirm for an unchanged or blocked result", async () => {
      m.previewDeclarativeApp.mockResolvedValue({
        ...VALID_PREVIEW,
        action: "unchanged",
      });
      renderPage();
      await pasteAndDryRun();
      await screen.findByTestId("declarative-dry-run-result");
      expect(
        (screen.getByTestId("declarative-confirm-import") as HTMLButtonElement)
          .disabled,
      ).toBe(true);
    });
  });

  describe("approve", () => {
    beforeEach(() => {
      // GET /declarative-apps/{id}: plugin.manifest is the running version,
      // the version under review arrives as pending_*.
      m.getDeclarativeApp.mockResolvedValue({
        plugin: {
          ...PENDING_APP,
          permission_diff: { added_collections: ["deals"] },
        },
        unsigned: true,
        pending_digest: "sha256:pending",
        pending_version: "1.1.0",
        pending_permissions: {
          scopes: ["collections:read"],
          collections: ["deals"],
          published_events: ["todo.done:mailbox"],
        },
      });
    });

    it("shows scope, collections and outbound events, then approves with Step-Up and the reviewed digest", async () => {
      m.approveDeclarativeApp.mockResolvedValue(undefined);
      renderPage();
      fireEvent.click(
        await screen.findByTestId("declarative-approve-local.todo"),
      );
      const dialog = await screen.findByTestId("declarative-approve");
      const perms = await within(dialog).findByTestId(
        "declarative-permissions",
      );
      expect(within(perms).getByText("collections:read")).toBeTruthy();
      expect(within(perms).getByText("deals")).toBeTruthy();
      expect(within(perms).getByText("todo.done:mailbox")).toBeTruthy();
      expect(within(dialog).getByText(/sha256:pending/)).toBeTruthy();
      expect(within(dialog).getByText("v1.1.0")).toBeTruthy();

      fireEvent.click(screen.getByTestId("declarative-approve-confirm"));
      // Approval always asks for a fresh identity check up front.
      expect(m.approveDeclarativeApp).not.toHaveBeenCalled();
      fireEvent.click(await screen.findByText("Verify Step-Up"));
      await waitFor(() =>
        expect(m.approveDeclarativeApp).toHaveBeenCalledWith(
          "local.todo",
          "sha256:pending",
          "tok-1",
        ),
      );
      await waitFor(() => expect(h.toastSuccess).toHaveBeenCalled());
      await waitFor(() =>
        expect(screen.queryByTestId("declarative-approve")).toBeNull(),
      );
    });

    it("does not approve when Step-Up is cancelled", async () => {
      renderPage();
      fireEvent.click(
        await screen.findByTestId("declarative-approve-local.todo"),
      );
      await screen.findByTestId("declarative-permissions");
      fireEvent.click(screen.getByTestId("declarative-approve-confirm"));
      fireEvent.click(await screen.findByText("Cancel Step-Up"));
      await waitFor(() => expect(h.toastError).not.toHaveBeenCalled());
      expect(m.approveDeclarativeApp).not.toHaveBeenCalled();
    });
  });

  it("enables and disables an approved app", async () => {
    m.disableDeclarativeApp.mockResolvedValue(undefined);
    renderPage();
    fireEvent.click(await screen.findByTestId("declarative-toggle-local.crm"));
    await waitFor(() =>
      expect(m.disableDeclarativeApp).toHaveBeenCalledWith("local.crm"),
    );
  });

  it("lists versions and rolls back behind Step-Up", async () => {
    const versions: DeclarativeVersionRecord[] = [
      {
        version: "2.0.0",
        digest: "sha256:v2",
        installed_at: "2026-12-01T00:00:00Z",
        active: true,
        staged: false,
      },
      {
        version: "1.0.0",
        digest: "sha256:v1",
        installed_at: "2026-11-01T00:00:00Z",
        active: false,
        staged: false,
      },
    ];
    m.listDeclarativeVersions.mockResolvedValue(versions);
    m.rollbackDeclarativeApp
      .mockRejectedValueOnce(stepUpRequired())
      .mockResolvedValue(undefined);
    renderPage();
    await openRowMenu("local.crm");
    fireEvent.click(
      await screen.findByTestId("declarative-versions-local.crm"),
    );
    const dialog = await screen.findByTestId("declarative-versions");
    await within(dialog).findByText("v2.0.0");
    // Only inactive versions can be rolled back to.
    expect(
      within(dialog).queryByTestId("declarative-rollback-2.0.0"),
    ).toBeNull();
    fireEvent.click(within(dialog).getByTestId("declarative-rollback-1.0.0"));
    fireEvent.click(await screen.findByText("Verify Step-Up"));
    await waitFor(() =>
      expect(m.rollbackDeclarativeApp).toHaveBeenLastCalledWith(
        "local.crm",
        "1.0.0",
        "tok-1",
      ),
    );
  });

  it("uninstalls after confirmation and says that data is kept", async () => {
    m.uninstallDeclarativeApp.mockResolvedValue(undefined);
    renderPage();
    await openRowMenu("local.crm");
    fireEvent.click(
      await screen.findByTestId("declarative-uninstall-local.crm"),
    );
    expect(
      screen.getByText("declarative_app.uninstall.description"),
    ).toBeTruthy();
    expect(m.uninstallDeclarativeApp).not.toHaveBeenCalled();
    fireEvent.click(
      screen.getByRole("button", { name: "declarative_app.uninstall.confirm" }),
    );
    await waitFor(() =>
      expect(m.uninstallDeclarativeApp).toHaveBeenCalledWith(
        "local.crm",
        undefined,
      ),
    );
  });

  it("exports the stored document as a JSON download", async () => {
    m.exportDeclarativeApp.mockResolvedValue({
      plugin_id: "local.crm",
      manifest: { id: "local.crm" },
      version: "1.0.0",
      digest: "sha256:x",
    });
    const create = vi.fn(() => "blob:export");
    const revoke = vi.fn();
    Object.assign(URL, { createObjectURL: create, revokeObjectURL: revoke });
    const click = vi
      .spyOn(HTMLAnchorElement.prototype, "click")
      .mockImplementation(() => {});
    renderPage();
    await openRowMenu("local.crm");
    fireEvent.click(await screen.findByTestId("declarative-export-local.crm"));
    await waitFor(() => expect(click).toHaveBeenCalled());
    expect(m.exportDeclarativeApp).toHaveBeenCalledWith("local.crm");
    expect(create).toHaveBeenCalled();
    click.mockRestore();
  });

  it("previews the app's DSL view with generated sample data", async () => {
    renderPage();
    await openRowMenu("local.crm");
    fireEvent.click(await screen.findByTestId("declarative-preview-local.crm"));
    const dialog = await screen.findByTestId("declarative-preview");
    // Sample rows come from the collection schema: title → "title 1".
    expect(await within(dialog).findByText("title 1")).toBeTruthy();
    expect(m.listDeclarativeApps).toHaveBeenCalledTimes(1);
  });

  describe("without super-admin rights", () => {
    beforeEach(() => {
      h.isSuperAdmin = false;
    });

    it("is read-only: every mutating control is disabled and a hint is shown", async () => {
      renderPage();
      await screen.findByText("Mini CRM");
      expect(
        screen.getAllByText("declarative_app.read_only").length,
      ).toBeGreaterThan(0);
      expect(
        (
          screen.getByTestId(
            "declarative-approve-local.todo",
          ) as HTMLButtonElement
        ).disabled,
      ).toBe(true);
      expect(
        (
          screen.getByTestId(
            "declarative-toggle-local.crm",
          ) as HTMLButtonElement
        ).disabled,
      ).toBe(true);
      await openRowMenu("local.crm");
      expect(
        (
          await screen.findByTestId("declarative-uninstall-local.crm")
        ).getAttribute("aria-disabled"),
      ).toBe("true");
      // Dry run is still allowed, import is not.
      m.previewDeclarativeApp.mockResolvedValue(VALID_PREVIEW);
      await pasteAndDryRun();
      await screen.findByTestId("declarative-permissions");
      expect(
        (screen.getByTestId("declarative-confirm-import") as HTMLButtonElement)
          .disabled,
      ).toBe(true);
    });

    it("can still open the version history but not roll back", async () => {
      m.listDeclarativeVersions.mockResolvedValue([
        {
          version: "1.0.0",
          digest: "sha256:v1",
          installed_at: "2026-11-01T00:00:00Z",
          active: false,
          staged: false,
        },
      ]);
      renderPage();
      await openRowMenu("local.crm");
      fireEvent.click(
        await screen.findByTestId("declarative-versions-local.crm"),
      );
      const btn = (await screen.findByTestId(
        "declarative-rollback-1.0.0",
      )) as HTMLButtonElement;
      expect(btn.disabled).toBe(true);
    });
  });

  it("reports a load failure", async () => {
    m.listDeclarativeApps.mockRejectedValue(
      new ApiRequestError(500, { error: { code: "INTERNAL_ERROR" } }),
    );
    renderPage();
    expect(await screen.findByText("generic:INTERNAL_ERROR")).toBeTruthy();
  });
});
