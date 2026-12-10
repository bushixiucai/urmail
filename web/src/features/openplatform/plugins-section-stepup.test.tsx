import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiRequestError, request } from "@/lib/api/client";
import { PluginsSection } from "./plugins-section";

const h = vi.hoisted(() => ({
  isSuperAdmin: true,
  toastError: vi.fn(),
  toastSuccess: vi.fn(),
}));

vi.mock("@/app/auth-context", () => ({
  useOptionalAuth: () => ({
    hasAnyPermission: () => true,
    hasPermission: () => true,
    isSuperAdmin: h.isSuperAdmin,
  }),
}));

vi.mock("@/components/ui/toast", () => ({
  toast: Object.assign(vi.fn(), {
    success: h.toastSuccess,
    error: h.toastError,
    warning: vi.fn(),
  }),
}));

vi.mock("@/lib/api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api/client")>();
  return { ...actual, request: vi.fn() };
});

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    `generic:${(err as { code?: string }).code ?? "unknown"}`,
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: { defaultValue?: string; name?: string }) => {
      let text = opts?.defaultValue ?? key;
      if (opts?.name) text = text.replace("{{name}}", opts.name);
      return text;
    },
  }),
}));

// Mirrors the real dialog: close first, then report the token.
vi.mock("./step-up-dialog", () => ({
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

const mockedRequest = vi.mocked(request);

type Handler = (init?: {
  method?: string;
  headers?: Record<string, string>;
  body?: unknown;
}) => unknown;

const stepUpRequired = () =>
  new ApiRequestError(401, { error: { code: "STEP_UP_REQUIRED" } });
const forbidden = () =>
  new ApiRequestError(403, { error: { code: "FORBIDDEN" } });
const reapprovalRequired = () =>
  new ApiRequestError(400, { error: { code: "REAPPROVAL_REQUIRED" } });

let plugins: Array<Record<string, unknown>> = [];
// "<METHOD> <url>" -> handler for the mutating routes under test.
let handlers: Record<string, Handler> = {};

function plugin(extra: Record<string, unknown> = {}) {
  return {
    id: 1,
    plugin_id: "alpha",
    active_version: "1.0.0",
    enabled: true,
    status: "running",
    approved_by_operator: true,
    auto_update: false,
    manifest: { id: "alpha", name: "Alpha", version: "1.0.0" },
    ...extra,
  };
}

function callsTo(key: string) {
  return mockedRequest.mock.calls.filter(
    ([url, init]) => `${init?.method ?? "GET"} ${url}` === key,
  );
}

function tokenOf(call: unknown[]): string | undefined {
  return (call[1] as { headers?: Record<string, string> } | undefined)
    ?.headers?.["X-UrMail-Step-Up"];
}

async function clickFound(query: { name: string }) {
  const el = await screen.findByRole("button", query);
  await act(async () => fireEvent.click(el));
}

const AUTO_UPDATE = "page.open_platform.plugins.auto_update alpha";
const AUTO_UPDATE_ROUTE = "POST /api/open/v1/plugins/alpha/auto-update";
const ROLLBACK_ROUTE = "POST /api/open/v1/plugins/alpha/rollback";
const DOMAIN_ROUTE = "PUT /api/open/v1/plugins/alpha/domain-scope";
const RESTORE_ROUTE = "POST /api/open/v1/plugins/alpha/restore";
const INSTALL_ROUTE = "POST /api/open/v1/plugins/install-from-catalog";

describe("PluginsSection Step-Up for super-admin lifecycle operations", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    h.isSuperAdmin = true;
    plugins = [plugin()];
    handlers = {};
    mockedRequest.mockImplementation(
      async (url: string, init?: Parameters<Handler>[0]) => {
        const method = init?.method ?? "GET";
        const handler = handlers[`${method} ${url}`];
        if (handler) return handler(init);
        if (url === "/api/open/v1/plugins") {
          return { plugins, dev_mode: false };
        }
        if (url === "/api/open/v1/plugins/safe-mode") return { stages: [] };
        if (url === "/api/open/v1/plugins/catalog-updates") {
          return { updates: [] };
        }
        if (url === "/api/open/v1/plugins/alpha/packages") {
          return {
            packages: [
              { plugin_id: "alpha", version: "1.0.0", digest: "d1" },
              { plugin_id: "alpha", version: "0.9.0", digest: "d0" },
            ],
          };
        }
        if (url === "/api/open/v1/catalog/entries?kind=plugin") {
          return {
            entries: [
              {
                id: "beta",
                name: "Beta",
                kind: "plugin",
                version: "2.0.0",
                compatible: true,
              },
            ],
          };
        }
        return {};
      },
    );
  });

  afterEach(cleanup);

  it("auto-update: prompts on 401 STEP_UP_REQUIRED and retries exactly once with the header", async () => {
    let attempt = 0;
    handlers[AUTO_UPDATE_ROUTE] = () => {
      if (attempt++ === 0) throw stepUpRequired();
      return {};
    };
    render(<PluginsSection />);
    const sw = await screen.findByRole("switch", { name: AUTO_UPDATE });
    await act(async () => fireEvent.click(sw));

    expect(screen.getByTestId("mock-step-up")).toBeTruthy();
    await act(async () => fireEvent.click(screen.getByText("Verify Step-Up")));

    await waitFor(() => expect(callsTo(AUTO_UPDATE_ROUTE)).toHaveLength(2));
    const calls = callsTo(AUTO_UPDATE_ROUTE);
    expect(tokenOf(calls[0])).toBeUndefined();
    expect(tokenOf(calls[1])).toBe("tok-1");
    expect(h.toastSuccess).toHaveBeenCalledTimes(1);
  });

  it("auto-update: cancelling Step-Up stops without retry or error", async () => {
    handlers[AUTO_UPDATE_ROUTE] = () => {
      throw stepUpRequired();
    };
    render(<PluginsSection />);
    const sw = await screen.findByRole("switch", { name: AUTO_UPDATE });
    await act(async () => fireEvent.click(sw));
    await act(async () => fireEvent.click(screen.getByText("Cancel Step-Up")));

    expect(callsTo(AUTO_UPDATE_ROUTE)).toHaveLength(1);
    expect(h.toastError).not.toHaveBeenCalled();
    expect(screen.queryByTestId("mock-step-up")).toBeNull();
  });

  it("auto-update: a second STEP_UP_REQUIRED is reported, not retried again", async () => {
    handlers[AUTO_UPDATE_ROUTE] = () => {
      throw stepUpRequired();
    };
    render(<PluginsSection />);
    const sw = await screen.findByRole("switch", { name: AUTO_UPDATE });
    await act(async () => fireEvent.click(sw));
    await act(async () => fireEvent.click(screen.getByText("Verify Step-Up")));

    await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1));
    expect(callsTo(AUTO_UPDATE_ROUTE)).toHaveLength(2);
  });

  it("auto-update: 403 FORBIDDEN shows the super-admin message without Step-Up", async () => {
    handlers[AUTO_UPDATE_ROUTE] = () => {
      throw forbidden();
    };
    render(<PluginsSection />);
    const sw = await screen.findByRole("switch", { name: AUTO_UPDATE });
    await act(async () => fireEvent.click(sw));

    await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1));
    expect(h.toastError).toHaveBeenCalledWith("error.SUPER_ADMIN_REQUIRED");
    expect(screen.queryByTestId("mock-step-up")).toBeNull();
    expect(callsTo(AUTO_UPDATE_ROUTE)).toHaveLength(1);
  });

  it("rollback: retries once with the Step-Up header; cancelling does not retry", async () => {
    let attempt = 0;
    handlers[ROLLBACK_ROUTE] = () => {
      if (attempt++ === 0) throw stepUpRequired();
      return {};
    };
    render(<PluginsSection />);
    await clickFound({
      name: "page.open_platform.plugins.versions",
    });
    const rollback = await screen.findByRole("button", {
      name: "page.open_platform.plugins.rollback",
    });
    await act(async () => fireEvent.click(rollback));
    await act(async () => fireEvent.click(screen.getByText("Verify Step-Up")));

    await waitFor(() => expect(callsTo(ROLLBACK_ROUTE)).toHaveLength(2));
    const calls = callsTo(ROLLBACK_ROUTE);
    expect(tokenOf(calls[0])).toBeUndefined();
    expect(tokenOf(calls[1])).toBe("tok-1");
    expect((calls[1][1] as { body: unknown } | undefined)?.body).toEqual({
      version: "0.9.0",
    });
  });

  it("rollback: cancel and 403 behave", async () => {
    handlers[ROLLBACK_ROUTE] = () => {
      throw stepUpRequired();
    };
    render(<PluginsSection />);
    await clickFound({
      name: "page.open_platform.plugins.versions",
    });
    const rollback = await screen.findByRole("button", {
      name: "page.open_platform.plugins.rollback",
    });
    await act(async () => fireEvent.click(rollback));
    await act(async () => fireEvent.click(screen.getByText("Cancel Step-Up")));
    expect(callsTo(ROLLBACK_ROUTE)).toHaveLength(1);
    expect(h.toastError).not.toHaveBeenCalled();

    handlers[ROLLBACK_ROUTE] = () => {
      throw forbidden();
    };
    await act(async () => fireEvent.click(rollback));
    await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1));
    expect(h.toastError).toHaveBeenCalledWith("error.SUPER_ADMIN_REQUIRED");
    expect(screen.queryByTestId("mock-step-up")).toBeNull();
  });

  it("domain scope: retries once with the header; cancel and 403 behave", async () => {
    let mode: "retry" | "always" | "forbidden" = "retry";
    let attempt = 0;
    handlers[DOMAIN_ROUTE] = () => {
      if (mode === "forbidden") throw forbidden();
      if (mode === "always" || attempt++ === 0) throw stepUpRequired();
      return {};
    };
    render(<PluginsSection />);
    await clickFound({
      name: "page.open_platform.plugins.domain_scope",
    });
    const save = screen.getByRole("button", { name: "action.save" });
    await act(async () => fireEvent.click(save));
    await act(async () => fireEvent.click(screen.getByText("Verify Step-Up")));
    await waitFor(() => expect(callsTo(DOMAIN_ROUTE)).toHaveLength(2));
    const calls = callsTo(DOMAIN_ROUTE);
    expect(tokenOf(calls[0])).toBeUndefined();
    expect(tokenOf(calls[1])).toBe("tok-1");
    expect(h.toastSuccess).toHaveBeenCalledTimes(1);

    // Cancel: no extra request, no error.
    mode = "always";
    await clickFound({
      name: "page.open_platform.plugins.domain_scope",
    });
    await act(async () =>
      fireEvent.click(screen.getByRole("button", { name: "action.save" })),
    );
    await act(async () => fireEvent.click(screen.getByText("Cancel Step-Up")));
    expect(callsTo(DOMAIN_ROUTE)).toHaveLength(3);
    expect(h.toastError).not.toHaveBeenCalled();

    // 403: message, no dialog.
    mode = "forbidden";
    await act(async () =>
      fireEvent.click(screen.getByRole("button", { name: "action.save" })),
    );
    await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1));
    expect(h.toastError).toHaveBeenCalledWith("error.SUPER_ADMIN_REQUIRED");
    expect(screen.queryByTestId("mock-step-up")).toBeNull();
  });

  it("restore: Step-Up is requested only when the backend asks, then retried once", async () => {
    plugins = [plugin({ enabled: false, status: "ready_to_restore" })];
    let attempt = 0;
    handlers[RESTORE_ROUTE] = () => {
      if (attempt++ === 0) throw stepUpRequired();
      return {};
    };
    render(<PluginsSection />);
    await clickFound({
      name: "page.open_platform.plugins.restore",
    });
    await act(async () => fireEvent.click(screen.getByText("Verify Step-Up")));

    await waitFor(() => expect(callsTo(RESTORE_ROUTE)).toHaveLength(2));
    const calls = callsTo(RESTORE_ROUTE);
    expect(tokenOf(calls[0])).toBeUndefined();
    expect(tokenOf(calls[1])).toBe("tok-1");
    expect((calls[0][1] as { body: unknown }).body).toEqual({});
  });

  it("restore: REAPPROVAL_REQUIRED opens the explicit confirmation, then restores with approve_expanded + Step-Up", async () => {
    plugins = [plugin({ enabled: false, status: "ready_to_restore" })];
    let attempt = 0;
    handlers[RESTORE_ROUTE] = (init) => {
      attempt += 1;
      const body = (init?.body ?? {}) as { approve_expanded?: boolean };
      if (!body.approve_expanded) throw reapprovalRequired();
      if (!init?.headers?.["X-UrMail-Step-Up"]) throw stepUpRequired();
      return {};
    };
    render(<PluginsSection />);
    await clickFound({
      name: "page.open_platform.plugins.restore",
    });

    expect(h.toastError).not.toHaveBeenCalled();
    const proceed = await screen.findByRole("button", {
      name: "page.open_platform.plugins.reapproval_proceed",
    });
    expect((proceed as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(screen.getByRole("checkbox"));
    await act(async () => fireEvent.click(proceed));
    await act(async () =>
      fireEvent.click(await screen.findByText("Verify Step-Up")),
    );

    await waitFor(() => expect(callsTo(RESTORE_ROUTE)).toHaveLength(3));
    expect(attempt).toBe(3);
    const calls = callsTo(RESTORE_ROUTE);
    expect((calls[1][1] as { body: unknown }).body).toEqual({
      approve_expanded: true,
    });
    expect(tokenOf(calls[2])).toBe("tok-1");
    expect(h.toastSuccess).toHaveBeenCalledTimes(1);
  });

  it("catalog install: retries once with the Step-Up header; cancelling stops", async () => {
    let mode: "retry" | "always" = "retry";
    let attempt = 0;
    handlers[INSTALL_ROUTE] = () => {
      if (mode === "always" || attempt++ === 0) throw stepUpRequired();
      return { ok: true };
    };
    render(<PluginsSection />);
    fireEvent.click(await screen.findByRole("tab", { name: "插件目录" }));
    const install = await screen.findByRole("button", { name: "安装插件" });
    await act(async () => fireEvent.click(install));
    await act(async () => fireEvent.click(screen.getByText("Verify Step-Up")));

    await waitFor(() => expect(callsTo(INSTALL_ROUTE)).toHaveLength(2));
    const calls = callsTo(INSTALL_ROUTE);
    expect(tokenOf(calls[0])).toBeUndefined();
    expect(tokenOf(calls[1])).toBe("tok-1");

    mode = "always";
    await clickFound({ name: "安装插件" });
    await act(async () => fireEvent.click(screen.getByText("Cancel Step-Up")));
    expect(callsTo(INSTALL_ROUTE)).toHaveLength(3);
    expect(h.toastError).not.toHaveBeenCalled();
  });

  it("disables the super-admin-only controls with a hint for a non-super admin", async () => {
    h.isSuperAdmin = false;
    render(<PluginsSection />);
    const sw = await screen.findByRole("switch", { name: AUTO_UPDATE });
    expect((sw as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(sw);
    expect(callsTo(AUTO_UPDATE_ROUTE)).toHaveLength(0);
    expect(
      document.querySelector('span[title="error.SUPER_ADMIN_REQUIRED"]'),
    ).not.toBeNull();
  });
});
