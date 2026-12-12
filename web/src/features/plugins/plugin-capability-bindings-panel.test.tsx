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
import {
  buildBindingRows,
  PluginCapabilityBindingsPanel,
} from "./plugin-capability-bindings-panel";
import * as pluginsApi from "./api";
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
    `generic:${(err as { code?: string }).code ?? "unknown"}`,
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: "en" },
  }),
}));

// Radix Select needs pointer APIs jsdom lacks: swap it for a native <select>.
vi.mock("@/components/ui/select", async () => {
  type ReactNode = import("react").ReactNode;
  type Props = {
    name?: string;
    value?: string;
    disabled?: boolean;
    onValueChange?: (v: string) => void;
    children?: ReactNode;
  };
  return {
    Select: ({ name, value, disabled, onValueChange, children }: Props) => (
      <select
        data-testid={`select-${name}`}
        value={value ?? ""}
        disabled={disabled}
        onChange={(e) => onValueChange?.(e.target.value)}
      >
        <option value="" />
        {children}
      </select>
    ),
    SelectTrigger: () => null,
    SelectValue: () => null,
    SelectContent: ({ children }: { children?: ReactNode }) => <>{children}</>,
    SelectItem: ({
      value,
      children,
    }: {
      value: string;
      children?: ReactNode;
    }) => <option value={value}>{children}</option>,
  };
});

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

vi.mock("./api", async (importOriginal) => ({
  ...(await importOriginal<typeof pluginsApi>()),
  listPlugins: vi.fn(),
}));

vi.mock("./app-platform-api", async (importOriginal) => ({
  ...(await importOriginal<typeof platformApi>()),
  listCapabilityBindings: vi.fn(),
  approveCapabilityBinding: vi.fn(),
  revokeCapabilityBinding: vi.fn(),
}));

const stepUpRequired = () =>
  new ApiRequestError(401, { error: { code: "STEP_UP_REQUIRED" } });

const crm = {
  id: "crm",
  plugin_id: "crm",
  enabled: true,
  manifest: {
    id: "crm",
    name: "CRM",
    version: "1.0.0",
    requires: ["cap:lookup.find@1"],
  },
} as unknown as ExtendedPluginRecord;
const lookup = {
  id: "lookup",
  plugin_id: "lookup",
  enabled: true,
  manifest: {
    id: "lookup",
    name: "Lookup",
    version: "1.0.0",
    provides: ["cap:lookup.find@1", "summary@1"],
  },
} as unknown as ExtendedPluginRecord;
const impostor = {
  id: "impostor",
  plugin_id: "impostor",
  enabled: true,
  manifest: {
    id: "impostor",
    name: "Impostor",
    version: "1.0.0",
    // 声明了别人命名空间里的能力：不得作为提供方出现。
    provides: ["cap:lookup.find@1"],
  },
} as unknown as ExtendedPluginRecord;

const approvedBinding: platformApi.CapabilityBinding = {
  id: 11,
  caller_plugin_id: "crm",
  provider_plugin_id: "lookup",
  capability: "cap:lookup.find@1",
  status: "approved",
  approved_at: "2026-12-11T08:00:00Z",
};

async function click(el: HTMLElement) {
  await act(async () => fireEvent.click(el));
}

describe("buildBindingRows", () => {
  it("merges bindings with unmet requirements for the given app only", () => {
    const rows = buildBindingRows("crm", {
      bindings: [
        approvedBinding,
        {
          ...approvedBinding,
          id: 12,
          caller_plugin_id: "x",
          provider_plugin_id: "y",
        },
      ],
      requirements: [
        {
          caller_plugin_id: "crm",
          capability: "cap:lookup.find@1",
          provider_plugin_id: "lookup",
          status: "approved",
        },
        {
          caller_plugin_id: "crm",
          capability: "cap:geo.resolve@1",
          status: "provider_missing",
        },
      ],
    });
    expect(rows.map((r) => [r.capability, r.status])).toEqual([
      ["cap:lookup.find@1", "approved"],
      ["cap:geo.resolve@1", "provider_missing"],
    ]);
  });
});

describe("PluginCapabilityBindingsPanel", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    h.isSuperAdmin = true;
    vi.mocked(pluginsApi.listPlugins).mockResolvedValue({
      plugins: [crm, lookup, impostor],
      devMode: false,
    });
    vi.mocked(platformApi.listCapabilityBindings).mockResolvedValue({
      bindings: [],
      requirements: [
        {
          caller_plugin_id: "crm",
          capability: "cap:lookup.find@1",
          provider_plugin_id: "lookup",
          status: "unbound",
        },
      ],
    });
    vi.mocked(platformApi.approveCapabilityBinding).mockResolvedValue(
      approvedBinding,
    );
    vi.mocked(platformApi.revokeCapabilityBinding).mockResolvedValue({
      ...approvedBinding,
      status: "revoked",
    });
  });

  afterEach(cleanup);

  it("lists caller → provider + capability with status, and declared capabilities", async () => {
    vi.mocked(platformApi.listCapabilityBindings).mockResolvedValue({
      bindings: [approvedBinding],
      requirements: [],
    });
    render(<PluginCapabilityBindingsPanel plugin={crm} />);
    const row = await screen.findByTestId(
      "capability-binding-row-crm|lookup|cap:lookup.find@1",
    );
    expect(row.textContent).toContain("crm");
    expect(row.textContent).toContain("lookup");
    expect(row.textContent).toContain(
      "page.plugins.capability_bindings.status_approved",
    );
    // The app's own requires declaration is shown above the table.
    expect(
      screen
        .getByTestId("capability-bindings-panel")
        .textContent?.includes("cap:lookup.find@1"),
    ).toBe(true);
  });

  it("approves a pending requirement with one click through Step-Up", async () => {
    vi.mocked(platformApi.approveCapabilityBinding)
      .mockRejectedValueOnce(stepUpRequired())
      .mockResolvedValueOnce(approvedBinding);
    render(<PluginCapabilityBindingsPanel plugin={crm} />);
    await click(
      await screen.findByTestId(
        "capability-binding-approve-crm|lookup|cap:lookup.find@1",
      ),
    );
    await click(await screen.findByRole("button", { name: "Verify Step-Up" }));

    await waitFor(() =>
      expect(platformApi.approveCapabilityBinding).toHaveBeenCalledTimes(2),
    );
    const payload = {
      caller_plugin_id: "crm",
      provider_plugin_id: "lookup",
      capability: "cap:lookup.find@1",
    };
    expect(vi.mocked(platformApi.approveCapabilityBinding).mock.calls).toEqual([
      [payload, undefined],
      [payload, "tok-1"],
    ]);
    await waitFor(() => expect(h.toastSuccess).toHaveBeenCalledTimes(1));
    // The list is reloaded after the mutation.
    expect(platformApi.listCapabilityBindings).toHaveBeenCalledTimes(2);
  });

  it("adds a binding from the declarations of installed apps", async () => {
    render(<PluginCapabilityBindingsPanel plugin={crm} />);
    await click(await screen.findByTestId("capability-binding-add-btn"));

    // Caller defaults to the current app; its requires drive the capability list.
    const caller = screen.getByTestId(
      "select-binding-caller",
    ) as HTMLSelectElement;
    expect(caller.value).toBe("crm");
    const capability = screen.getByTestId(
      "select-binding-capability",
    ) as HTMLSelectElement;
    fireEvent.change(capability, { target: { value: "cap:lookup.find@1" } });

    // Only the namespace owner is offered as provider; the impostor is not.
    const provider = (await screen.findByTestId(
      "select-binding-provider",
    )) as HTMLSelectElement;
    const options = Array.from(provider.options).map((o) => o.value);
    expect(options).toContain("lookup");
    expect(options).not.toContain("impostor");
    fireEvent.change(provider, { target: { value: "lookup" } });

    await click(screen.getByTestId("capability-binding-add-confirm"));
    await waitFor(() =>
      expect(platformApi.approveCapabilityBinding).toHaveBeenCalledWith(
        {
          caller_plugin_id: "crm",
          provider_plugin_id: "lookup",
          capability: "cap:lookup.find@1",
        },
        undefined,
      ),
    );
    await waitFor(() => expect(h.toastSuccess).toHaveBeenCalledTimes(1));
  });

  it("revokes an approved binding after confirmation", async () => {
    vi.mocked(platformApi.listCapabilityBindings).mockResolvedValue({
      bindings: [approvedBinding],
      requirements: [],
    });
    render(<PluginCapabilityBindingsPanel plugin={crm} />);
    await click(await screen.findByTestId("capability-binding-revoke-11"));
    expect(platformApi.revokeCapabilityBinding).not.toHaveBeenCalled();
    await click(screen.getByTestId("capability-binding-revoke-confirm"));

    await waitFor(() =>
      expect(platformApi.revokeCapabilityBinding).toHaveBeenCalledWith(
        11,
        undefined,
      ),
    );
    await waitFor(() => expect(h.toastSuccess).toHaveBeenCalledTimes(1));
  });

  it("does not retry or report an error when Step-Up is cancelled", async () => {
    vi.mocked(platformApi.listCapabilityBindings).mockResolvedValue({
      bindings: [approvedBinding],
      requirements: [],
    });
    vi.mocked(platformApi.revokeCapabilityBinding).mockRejectedValue(
      stepUpRequired(),
    );
    render(<PluginCapabilityBindingsPanel plugin={crm} />);
    await click(await screen.findByTestId("capability-binding-revoke-11"));
    await click(screen.getByTestId("capability-binding-revoke-confirm"));
    await click(await screen.findByRole("button", { name: "Cancel Step-Up" }));

    expect(platformApi.revokeCapabilityBinding).toHaveBeenCalledTimes(1);
    expect(h.toastError).not.toHaveBeenCalled();
  });

  it("shows the server error when approving fails", async () => {
    vi.mocked(platformApi.approveCapabilityBinding).mockRejectedValue(
      new ApiRequestError(422, { error: { code: "CAPABILITY_NOT_REQUIRED" } }),
    );
    render(<PluginCapabilityBindingsPanel plugin={crm} />);
    await click(
      await screen.findByTestId(
        "capability-binding-approve-crm|lookup|cap:lookup.find@1",
      ),
    );
    await waitFor(() =>
      expect(h.toastError).toHaveBeenCalledWith(
        "generic:CAPABILITY_NOT_REQUIRED",
      ),
    );
  });

  it("is read-only for non-super admins: no add / approve / revoke controls", async () => {
    h.isSuperAdmin = false;
    vi.mocked(platformApi.listCapabilityBindings).mockResolvedValue({
      bindings: [approvedBinding],
      requirements: [],
    });
    render(<PluginCapabilityBindingsPanel plugin={crm} />);
    expect(
      await screen.findByTestId(
        "capability-binding-row-crm|lookup|cap:lookup.find@1",
      ),
    ).toBeTruthy();
    expect(screen.queryByTestId("capability-binding-add-btn")).toBeNull();
    expect(screen.queryByTestId("capability-binding-revoke-11")).toBeNull();
    expect(screen.getByText("error.SUPER_ADMIN_REQUIRED")).toBeTruthy();
  });

  it("shows an error state with retry when loading fails", async () => {
    vi.mocked(platformApi.listCapabilityBindings)
      .mockRejectedValueOnce(
        new ApiRequestError(503, { error: { code: "BROKER_UNAVAILABLE" } }),
      )
      .mockResolvedValueOnce({ bindings: [], requirements: [] });
    render(<PluginCapabilityBindingsPanel plugin={crm} />);
    expect(await screen.findByText("generic:BROKER_UNAVAILABLE")).toBeTruthy();
    expect(
      (screen.getByTestId("capability-binding-add-btn") as HTMLButtonElement)
        .disabled,
    ).toBe(true);
    await click(screen.getByRole("button", { name: "action.retry" }));
    expect(await screen.findByTestId("capability-bindings-empty")).toBeTruthy();
  });
});
