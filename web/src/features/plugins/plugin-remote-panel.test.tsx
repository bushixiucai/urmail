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
import { PluginRemotePanel } from "./plugin-remote-panel";
import * as api from "./remote-api";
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
        <button type="button" onClick={() => onOpenChange(false)}>
          Cancel Step-Up
        </button>
      </div>
    ) : null,
}));

vi.mock("./remote-api", async (importOriginal) => ({
  ...(await importOriginal<typeof api>()),
  getRemoteOverview: vi.fn(),
  putRemoteEndpoint: vi.fn(),
  putRemoteEnabled: vi.fn(),
  testRemoteService: vi.fn(),
  listRemoteCredentials: vi.fn(),
  createRemoteCredential: vi.fn(),
  revokeRemoteCredential: vi.fn(),
  revokeAllRemoteCredentials: vi.fn(),
  addRemoteAllow: vi.fn(),
  deleteRemoteAllow: vi.fn(),
  rotateRemoteKey: vi.fn(),
  revokeRemoteKey: vi.fn(),
}));

const stepUpRequired = () =>
  new ApiRequestError(403, { error: { code: "STEP_UP_REQUIRED" } });
const forbidden = () =>
  new ApiRequestError(403, { error: { code: "FORBIDDEN" } });

const plugin = {
  id: "crm",
  plugin_id: "crm",
  enabled: true,
  approved_scopes: ["remote.service:use", "search:query"],
  manifest: {
    id: "crm",
    name: "CRM",
    version: "1.0.0",
    providers: {
      ext: {
        "remote.service@1": [{ id: "crm", contracts: ["search.provider@1"] }],
      },
    },
  },
} as unknown as ExtendedPluginRecord;

const service: api.RemoteService = {
  service_id: "crm",
  protocol: "urmail-remote-v1",
  protocol_supported: true,
  endpoint: "https://crm.example.com:443/urmail",
  endpoint_overridden: true,
  contracts: ["search.provider@1"],
  tools: ["find"],
  enabled: false,
  status: "disabled",
  breaker: "closed",
  credential_epoch: 1,
  stats_24h: {
    calls: 12,
    ok: 9,
    errors: 2,
    blocked: 1,
    timeouts: 0,
    breaker_rejects: 0,
    avg_ms: 40,
    max_ms: 120,
  },
};

const overview: api.RemoteOverview = {
  plugin_id: "crm",
  official: true,
  services: [service],
  keys: [
    {
      key_id: "rk_1",
      public_key: "cHVibGljLWtleQ==",
      state: "active",
      created_at: "2026-12-01T08:00:00Z",
    },
  ],
  allowlist: [
    {
      id: 5,
      plugin_id: "crm",
      kind: "host",
      value: "crm.internal",
      ports: [8443],
      created_at: "2026-12-01T08:00:00Z",
    },
  ],
};

async function click(el: HTMLElement) {
  await act(async () => fireEvent.click(el));
}

describe("PluginRemotePanel", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    h.isSuperAdmin = true;
    vi.mocked(api.getRemoteOverview).mockResolvedValue(overview);
    vi.mocked(api.listRemoteCredentials).mockResolvedValue([]);
  });
  afterEach(cleanup);

  it("renders nothing and loads nothing when the app declares no remote service or tool", () => {
    const bare = {
      ...plugin,
      manifest: { id: "crm", providers: {} },
    } as unknown as ExtendedPluginRecord;
    const { container } = render(<PluginRemotePanel plugin={bare} />);
    expect(container.innerHTML).toBe("");
    expect(api.getRemoteOverview).not.toHaveBeenCalled();
  });

  it("shows service status, endpoint, stats, keys, allowlist and marks sensitive actions", async () => {
    render(<PluginRemotePanel plugin={plugin} />);
    expect(await screen.findByTestId("remote-service-crm")).toBeTruthy();
    expect(api.getRemoteOverview).toHaveBeenCalledWith("crm");
    expect(screen.getByTestId("remote-status-crm").textContent).toBe(
      "page.plugins.remote.status_disabled",
    );
    expect(screen.getByTestId("remote-breaker-crm").textContent).toContain(
      "page.plugins.remote.breaker_closed",
    );
    expect(screen.getByTestId("remote-endpoint-crm").textContent).toBe(
      "https://crm.example.com:443/urmail",
    );
    expect(screen.getByTestId("remote-stats-crm").textContent).toContain("12");
    expect(screen.getByTestId("remote-key-rk_1")).toBeTruthy();
    expect(screen.getByTestId("remote-allow-5").textContent).toContain(
      "crm.internal",
    );
    // 放宽类操作旁都有「超级管理员 · 二次验证」标记。
    expect(
      screen.getAllByTestId("remote-sensitive-badge").length,
    ).toBeGreaterThanOrEqual(5);
  });

  it("enables the service through Step-Up and refreshes", async () => {
    vi.mocked(api.putRemoteEnabled)
      .mockRejectedValueOnce(stepUpRequired())
      .mockResolvedValueOnce({ ...service, enabled: true, status: "enabled" });
    render(<PluginRemotePanel plugin={plugin} />);
    await click(await screen.findByTestId("remote-toggle-crm"));
    await click(await screen.findByRole("button", { name: "Verify Step-Up" }));
    await waitFor(() => expect(api.putRemoteEnabled).toHaveBeenCalledTimes(2));
    expect(vi.mocked(api.putRemoteEnabled).mock.calls).toEqual([
      ["crm", "crm", true, undefined],
      ["crm", "crm", true, "tok-1"],
    ]);
    await waitFor(() =>
      expect(h.toastSuccess).toHaveBeenCalledWith(
        "page.plugins.remote.enabled_toast",
      ),
    );
    expect(api.getRemoteOverview).toHaveBeenCalledTimes(2);
  });

  it("disables an enabled service without any Step-Up prompt, even for non-super admins", async () => {
    h.isSuperAdmin = false;
    vi.mocked(api.getRemoteOverview).mockResolvedValue({
      ...overview,
      services: [{ ...service, enabled: true, status: "enabled" }],
    });
    vi.mocked(api.putRemoteEnabled).mockResolvedValue({
      ...service,
      enabled: false,
    });
    render(<PluginRemotePanel plugin={plugin} />);
    const toggle = (await screen.findByTestId(
      "remote-toggle-crm",
    )) as HTMLButtonElement;
    expect(toggle.disabled).toBe(false);
    await click(toggle);
    await waitFor(() =>
      expect(api.putRemoteEnabled).toHaveBeenCalledWith(
        "crm",
        "crm",
        false,
        undefined,
      ),
    );
    expect(screen.queryByTestId("mock-step-up")).toBeNull();
  });

  it("disables every loosening control for non-super admins but keeps tightening ones", async () => {
    h.isSuperAdmin = false;
    vi.mocked(api.listRemoteCredentials).mockResolvedValue([
      {
        cred_id: "rc_1",
        service_id: "crm",
        scopes: [],
        expires_at: "2027-01-01T00:00:00Z",
        created_at: "2026-12-01T00:00:00Z",
      },
    ]);
    render(<PluginRemotePanel plugin={plugin} />);
    await screen.findByTestId("remote-service-crm");
    const disabled = (id: string) =>
      (screen.getByTestId(id) as HTMLButtonElement).disabled;
    expect(disabled("remote-toggle-crm")).toBe(true); // 启用
    expect(disabled("remote-endpoint-edit-crm")).toBe(true);
    expect(disabled("remote-cred-create-crm")).toBe(true);
    expect(disabled("remote-key-rotate")).toBe(true);
    expect(disabled("remote-key-revoke-rk_1")).toBe(true);
    expect(disabled("remote-allow-add")).toBe(true);
    // 收紧类：测试 / 删除白名单 / 撤销凭据仍可用。
    expect(disabled("remote-test-crm")).toBe(false);
    expect(disabled("remote-allow-delete-5")).toBe(false);
    await waitFor(() =>
      expect(disabled("remote-cred-revoke-rc_1")).toBe(false),
    );
  });

  it("edits the endpoint and reports a super-admin error on 403 FORBIDDEN", async () => {
    vi.mocked(api.putRemoteEndpoint).mockRejectedValue(forbidden());
    render(<PluginRemotePanel plugin={plugin} />);
    await click(await screen.findByTestId("remote-endpoint-edit-crm"));
    const input = screen.getByTestId(
      "remote-endpoint-input",
    ) as HTMLInputElement;
    expect(input.value).toBe("https://crm.example.com:443/urmail");
    fireEvent.change(input, { target: { value: "https://new.example.com/x" } });
    await click(screen.getByTestId("remote-endpoint-save"));
    await waitFor(() =>
      expect(h.toastError).toHaveBeenCalledWith("error.SUPER_ADMIN_REQUIRED"),
    );
    expect(api.putRemoteEndpoint).toHaveBeenCalledWith(
      "crm",
      "crm",
      "https://new.example.com/x",
      undefined,
    );
    expect(screen.queryByTestId("mock-step-up")).toBeNull();
  });

  it("does not retry or toast an error when Step-Up is cancelled", async () => {
    vi.mocked(api.rotateRemoteKey).mockRejectedValue(stepUpRequired());
    render(<PluginRemotePanel plugin={plugin} />);
    await click(await screen.findByTestId("remote-key-rotate"));
    await click(screen.getByTestId("remote-key-rotate-confirm"));
    await click(await screen.findByRole("button", { name: "Cancel Step-Up" }));
    expect(api.rotateRemoteKey).toHaveBeenCalledTimes(1);
    expect(h.toastError).not.toHaveBeenCalled();
  });

  it("creates a credential and shows the secret exactly once", async () => {
    vi.mocked(api.createRemoteCredential).mockResolvedValue({
      cred_id: "rc_abc",
      service_id: "crm",
      secret: "rs_topsecret",
      scopes: ["search:query"],
      expires_at: "2027-01-01T00:00:00Z",
      created_at: "2026-12-01T00:00:00Z",
    });
    render(<PluginRemotePanel plugin={plugin} />);
    await click(await screen.findByTestId("remote-cred-create-crm"));
    fireEvent.change(screen.getByTestId("remote-cred-label"), {
      target: { value: "ci" },
    });
    fireEvent.change(screen.getByTestId("remote-cred-days"), {
      target: { value: "30" },
    });
    await click(screen.getByTestId("remote-cred-scope-search:query"));
    await click(screen.getByTestId("remote-cred-save"));
    await waitFor(() =>
      expect(api.createRemoteCredential).toHaveBeenCalledWith(
        "crm",
        "crm",
        { label: "ci", scopes: ["search:query"], ttl_days: 30 },
        undefined,
      ),
    );
    expect((await screen.findByTestId("remote-cred-secret")).textContent).toBe(
      "rs_topsecret",
    );
    await click(screen.getByTestId("remote-secret-done"));
    expect(screen.queryByText("rs_topsecret")).toBeNull();
    // 凭据列表只含元数据，不含密钥。
    expect(document.body.textContent).not.toContain("rs_topsecret");
  });

  it("requires at least one explicit scope before a credential can be created", async () => {
    render(<PluginRemotePanel plugin={plugin} />);
    await click(await screen.findByTestId("remote-cred-create-crm"));
    const save = screen.getByTestId("remote-cred-save") as HTMLButtonElement;
    expect(save.disabled).toBe(true);
    await click(screen.getByTestId("remote-cred-scope-search:query"));
    expect(save.disabled).toBe(false);
    await click(screen.getByTestId("remote-cred-scope-search:query"));
    expect(save.disabled).toBe(true);
    expect(api.createRemoteCredential).not.toHaveBeenCalled();
  });

  it("validates the credential lifetime and allowlist ports before enabling submit", async () => {
    render(<PluginRemotePanel plugin={plugin} />);
    await click(await screen.findByTestId("remote-cred-create-crm"));
    await click(screen.getByTestId("remote-cred-scope-search:query"));
    expect(
      (screen.getByTestId("remote-cred-save") as HTMLButtonElement).disabled,
    ).toBe(false);
    fireEvent.change(screen.getByTestId("remote-cred-days"), {
      target: { value: "9999" },
    });
    expect(
      (screen.getByTestId("remote-cred-save") as HTMLButtonElement).disabled,
    ).toBe(true);
    await click(screen.getByRole("button", { name: "action.cancel" }));

    await click(screen.getByTestId("remote-allow-add"));
    const save = screen.getByTestId("remote-allow-save") as HTMLButtonElement;
    expect(save.disabled).toBe(true);
    fireEvent.change(screen.getByTestId("remote-allow-value"), {
      target: { value: "crm.internal" },
    });
    expect(save.disabled).toBe(false);
    fireEvent.change(screen.getByTestId("remote-allow-ports"), {
      target: { value: "443, 99999" },
    });
    expect(save.disabled).toBe(true);
    fireEvent.change(screen.getByTestId("remote-allow-ports"), {
      target: { value: "443, 8443" },
    });
    expect(save.disabled).toBe(false);
  });

  it("adds and deletes allowlist rules", async () => {
    vi.mocked(api.addRemoteAllow).mockResolvedValue({
      ...overview.allowlist[0],
      id: 6,
    });
    vi.mocked(api.deleteRemoteAllow).mockResolvedValue();
    render(<PluginRemotePanel plugin={plugin} />);
    await click(await screen.findByTestId("remote-allow-add"));
    await click(screen.getByTestId("remote-allow-kind-cidr"));
    fireEvent.change(screen.getByTestId("remote-allow-value"), {
      target: { value: "10.20.0.0/16" },
    });
    fireEvent.change(screen.getByTestId("remote-allow-ports"), {
      target: { value: "8443" },
    });
    await click(screen.getByTestId("remote-allow-save"));
    await waitFor(() =>
      expect(api.addRemoteAllow).toHaveBeenCalledWith(
        "crm",
        { kind: "cidr", value: "10.20.0.0/16", ports: [8443], note: "" },
        undefined,
      ),
    );
    await click(screen.getByTestId("remote-allow-delete-5"));
    await waitFor(() =>
      expect(api.deleteRemoteAllow).toHaveBeenCalledWith("crm", 5),
    );
  });

  it("runs the connectivity test and shows the outcome", async () => {
    vi.mocked(api.testRemoteService).mockResolvedValue({
      ok: false,
      status: "blocked",
      ms: 3,
    });
    render(<PluginRemotePanel plugin={plugin} />);
    await click(await screen.findByTestId("remote-test-crm"));
    expect(
      await screen.findByText(/page\.plugins\.remote\.test_failed/),
    ).toBeTruthy();
    expect(api.testRemoteService).toHaveBeenCalledWith("crm", "crm");
  });

  it("revokes all credentials after confirmation", async () => {
    vi.mocked(api.listRemoteCredentials).mockResolvedValue([
      {
        cred_id: "rc_1",
        service_id: "crm",
        scopes: [],
        expires_at: "2027-01-01T00:00:00Z",
        created_at: "2026-12-01T00:00:00Z",
      },
    ]);
    vi.mocked(api.revokeAllRemoteCredentials).mockResolvedValue(1);
    render(<PluginRemotePanel plugin={plugin} />);
    await screen.findByTestId("remote-cred-revoke-rc_1");
    await click(screen.getByTestId("remote-revoke-all-crm"));
    await click(screen.getByTestId("remote-revoke-all-confirm"));
    await waitFor(() =>
      expect(api.revokeAllRemoteCredentials).toHaveBeenCalledWith("crm", "crm"),
    );
    expect(h.toastSuccess).toHaveBeenCalledWith(
      "page.plugins.remote.cred_revoked_all",
    );
  });

  it("warns for non-official apps and unsupported protocols", async () => {
    vi.mocked(api.getRemoteOverview).mockResolvedValue({
      ...overview,
      official: false,
      services: [
        {
          ...service,
          protocol: "urmail-remote-v9",
          protocol_supported: false,
          status: "unsupported",
        },
      ],
    });
    render(<PluginRemotePanel plugin={plugin} />);
    expect(
      await screen.findByText("page.plugins.remote.not_official"),
    ).toBeTruthy();
    expect(screen.getByTestId("remote-status-crm").textContent).toBe(
      "page.plugins.remote.status_unsupported",
    );
    expect(
      (screen.getByTestId("remote-toggle-crm") as HTMLButtonElement).disabled,
    ).toBe(true);
  });

  it("shows an error state with retry when loading fails", async () => {
    vi.mocked(api.getRemoteOverview)
      .mockRejectedValueOnce(
        new ApiRequestError(503, { error: { code: "REMOTE_UNAVAILABLE" } }),
      )
      .mockResolvedValueOnce(overview);
    render(<PluginRemotePanel plugin={plugin} />);
    expect(await screen.findByText("generic:REMOTE_UNAVAILABLE")).toBeTruthy();
    await click(screen.getByRole("button", { name: "action.retry" }));
    expect(await screen.findByTestId("remote-service-crm")).toBeTruthy();
  });

  it("declaresRemote recognises remote services and MCP tools only", () => {
    expect(api.declaresRemote(plugin.manifest)).toBe(true);
    expect(
      api.declaresRemote({ providers: { ext: { "mcp.tool@1": [{}] } } }),
    ).toBe(true);
    expect(
      api.declaresRemote({ providers: { ext: { "app.nav@1": [{}] } } }),
    ).toBe(false);
    expect(api.declaresRemote(undefined)).toBe(false);
  });
});
