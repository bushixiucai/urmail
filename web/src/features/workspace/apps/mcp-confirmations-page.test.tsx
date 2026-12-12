import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiRequestError } from "@/lib/api/client";
import { McpConfirmationsPage } from "./mcp-confirmations-page";
import type { McpConfirmation } from "./use-mcp-confirmations";

const mocks = vi.hoisted(() => ({
  mailboxRequest: vi.fn(),
  toastSuccess: vi.fn(),
  toastError: vi.fn(),
  toastWarning: vi.fn(),
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: Record<string, unknown>) => {
      const base = (opts?.defaultValue as string | undefined) ?? key;
      return base.replace(/\{\{(\w+)\}\}/g, (_m, name: string) =>
        String(opts?.[name] ?? ""),
      );
    },
    i18n: { language: "en", exists: () => false },
  }),
}));

vi.mock("@/features/webmail/mailbox-api", () => ({
  mailboxRequest: mocks.mailboxRequest,
  getMailboxAddress: () => "alice@acme.test",
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    `ERR:${err instanceof ApiRequestError ? err.code : "unknown"}`,
}));

vi.mock("@/components/ui/toast", () => ({
  toast: Object.assign(vi.fn(), {
    success: mocks.toastSuccess,
    error: mocks.toastError,
    warning: mocks.toastWarning,
  }),
}));

const LIST = "/api/v1/mailbox/workspace/mcp-confirmations";

function item(over: Partial<McpConfirmation> = {}): McpConfirmation {
  return {
    confirm_id: "mc_aaaaaaaaaaaaaaaaaaaaaaaa",
    plugin_id: "crm",
    tool_id: "purge_contacts",
    risk: "destructive",
    args: { id: "42", reason: "cleanup" },
    auth_type: "oauth",
    status: "pending",
    expires_at: new Date(Date.now() + 10 * 60_000).toISOString(),
    created_at: new Date().toISOString(),
    ...over,
  };
}

function apiError(status: number, code: string) {
  return new ApiRequestError(status, {
    error: { code, message: `error.${code}` },
  });
}

/** Serve the list from a mutable array; decisions are handled by `onDecide`. */
function serve(
  list: () => McpConfirmation[],
  onDecide?: (path: string) => unknown,
) {
  mocks.mailboxRequest.mockImplementation(
    async (path: string, opts?: { method?: string }) => {
      if (opts?.method === "POST") {
        if (onDecide) return onDecide(path);
        return { confirmation: {} };
      }
      return { confirmations: list() };
    },
  );
}

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={["/workspace/mcp-confirmations"]}>
        <Routes>
          <Route
            path="/workspace/mcp-confirmations"
            element={<McpConfirmationsPage />}
          />
          <Route path="/workspace/apps" element={<div>apps page</div>} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

const postCalls = () =>
  mocks.mailboxRequest.mock.calls.filter(
    (c) => (c[1] as { method?: string } | undefined)?.method === "POST",
  );
const listCalls = () =>
  mocks.mailboxRequest.mock.calls.filter(
    (c) => (c[1] as { method?: string } | undefined)?.method === undefined,
  );

describe("McpConfirmationsPage", () => {
  beforeEach(() => {
    mocks.mailboxRequest.mockReset();
    mocks.toastSuccess.mockReset();
    mocks.toastError.mockReset();
    mocks.toastWarning.mockReset();
  });
  afterEach(() => cleanup());

  it("shows an empty state when nothing is waiting", async () => {
    serve(() => []);
    renderPage();
    expect(await screen.findByText("Nothing is waiting for you")).toBeTruthy();
    expect(screen.queryByTestId("mcp-confirmations-list")).toBeNull();
    expect(mocks.mailboxRequest).toHaveBeenCalledWith(
      LIST,
      expect.objectContaining({}),
    );
  });

  it("lists app, tool, source, arguments and the expiry countdown", async () => {
    serve(() => [item()]);
    renderPage();
    const id = "mc_aaaaaaaaaaaaaaaaaaaaaaaa";
    expect(
      (await screen.findByTestId(`mcp-confirmation-app-${id}`)).textContent,
    ).toBe("crm");
    expect(screen.getByTestId(`mcp-confirmation-tool-${id}`).textContent).toBe(
      "purge_contacts",
    );
    expect(
      screen.getByTestId(`mcp-confirmation-source-${id}`).textContent,
    ).toBe("Requested by: MCP client authorized with OAuth");
    expect(
      screen.getByTestId(`mcp-confirmation-args-${id}`).textContent,
    ).toContain('"id": "42"');
    expect(
      screen.getByTestId(`mcp-confirmation-countdown-${id}`).textContent,
    ).toMatch(/Expires in (09|10):[0-5][0-9]/);
  });

  it("labels PAT and unknown sources distinctly", async () => {
    serve(() => [
      item({ confirm_id: "mc_pat", auth_type: "pat" }),
      item({ confirm_id: "mc_old", auth_type: "" }),
    ]);
    renderPage();
    expect(
      (await screen.findByTestId("mcp-confirmation-source-mc_pat")).textContent,
    ).toContain("personal access token");
    expect(
      screen.getByTestId("mcp-confirmation-source-mc_old").textContent,
    ).toContain("Unknown MCP client");
  });

  it("requires an explicit second confirmation before approving", async () => {
    let calls = 0;
    serve(
      () => (calls > 0 ? [] : [item()]),
      () => {
        calls++;
        return { confirmation: {} };
      },
    );
    renderPage();
    fireEvent.click(
      await screen.findByTestId(
        "mcp-confirmation-approve-mc_aaaaaaaaaaaaaaaaaaaaaaaa",
      ),
    );
    // The first click only opens the dialog: nothing has been sent yet.
    const dialog = await screen.findByTestId("mcp-approve-dialog");
    expect(postCalls()).toHaveLength(0);
    expect(within(dialog).getByTestId("mcp-approve-app").textContent).toBe(
      "crm",
    );
    expect(within(dialog).getByTestId("mcp-approve-tool").textContent).toBe(
      "purge_contacts",
    );
    expect(within(dialog).getByText(/cannot be undone/)).toBeTruthy();
    const confirm = screen.getByTestId(
      "mcp-approve-confirm",
    ) as HTMLButtonElement;
    expect(confirm.disabled).toBe(true);
    fireEvent.click(screen.getByTestId("mcp-approve-ack"));
    expect(confirm.disabled).toBe(false);
    fireEvent.click(confirm);

    await waitFor(() => expect(postCalls()).toHaveLength(1));
    expect(postCalls()[0][0]).toBe(
      `${LIST}/mc_aaaaaaaaaaaaaaaaaaaaaaaa/approve`,
    );
    await waitFor(() => expect(mocks.toastSuccess).toHaveBeenCalledTimes(1));
    // The list is refreshed after the decision.
    expect(await screen.findByText("Nothing is waiting for you")).toBeTruthy();
  });

  it("lets the member back out of the approval dialog", async () => {
    serve(() => [item()]);
    renderPage();
    fireEvent.click(
      await screen.findByTestId(
        "mcp-confirmation-approve-mc_aaaaaaaaaaaaaaaaaaaaaaaa",
      ),
    );
    await screen.findByTestId("mcp-approve-dialog");
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() =>
      expect(screen.queryByTestId("mcp-approve-dialog")).toBeNull(),
    );
    expect(postCalls()).toHaveLength(0);
  });

  it("does not carry the acknowledgement over to the next request", async () => {
    serve(() => [
      item(),
      item({
        confirm_id: "mc_bbbbbbbbbbbbbbbbbbbbbbbb",
        tool_id: "other_tool",
      }),
    ]);
    renderPage();
    fireEvent.click(
      await screen.findByTestId(
        "mcp-confirmation-approve-mc_aaaaaaaaaaaaaaaaaaaaaaaa",
      ),
    );
    fireEvent.click(await screen.findByTestId("mcp-approve-ack"));
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() =>
      expect(screen.queryByTestId("mcp-approve-dialog")).toBeNull(),
    );
    fireEvent.click(
      screen.getByTestId(
        "mcp-confirmation-approve-mc_bbbbbbbbbbbbbbbbbbbbbbbb",
      ),
    );
    await screen.findByTestId("mcp-approve-dialog");
    expect(
      (screen.getByTestId("mcp-approve-confirm") as HTMLButtonElement).disabled,
    ).toBe(true);
  });

  it("denies without a second confirmation", async () => {
    let denied = false;
    serve(
      () => (denied ? [] : [item()]),
      () => {
        denied = true;
        return { confirmation: {} };
      },
    );
    renderPage();
    fireEvent.click(
      await screen.findByTestId(
        "mcp-confirmation-deny-mc_aaaaaaaaaaaaaaaaaaaaaaaa",
      ),
    );
    await waitFor(() => expect(postCalls()).toHaveLength(1));
    expect(postCalls()[0][0]).toBe(`${LIST}/mc_aaaaaaaaaaaaaaaaaaaaaaaa/deny`);
    await waitFor(() => expect(mocks.toastSuccess).toHaveBeenCalledTimes(1));
    expect(await screen.findByText("Nothing is waiting for you")).toBeTruthy();
  });

  it("explains and refreshes when the request was already handled (409) or is gone (404)", async () => {
    for (const [status, code] of [
      [409, "CONFIRMATION_NOT_PENDING"],
      [404, "NOT_FOUND"],
    ] as const) {
      cleanup();
      mocks.mailboxRequest.mockReset();
      mocks.toastWarning.mockReset();
      serve(
        () => [item()],
        () => {
          throw apiError(status, code);
        },
      );
      renderPage();
      fireEvent.click(
        await screen.findByTestId(
          "mcp-confirmation-deny-mc_aaaaaaaaaaaaaaaaaaaaaaaa",
        ),
      );
      await waitFor(() => expect(mocks.toastWarning).toHaveBeenCalledTimes(1));
      expect(mocks.toastWarning.mock.calls[0][0]).toContain("already handled");
      expect(mocks.toastError).not.toHaveBeenCalled();
      // The stale list is re-fetched.
      await waitFor(() => expect(listCalls().length).toBeGreaterThanOrEqual(2));
    }
  });

  it("reports other error codes (service unavailable) with the catalogue message", async () => {
    serve(
      () => [item()],
      () => {
        throw apiError(503, "CONFIRMATIONS_UNAVAILABLE");
      },
    );
    renderPage();
    fireEvent.click(
      await screen.findByTestId(
        "mcp-confirmation-deny-mc_aaaaaaaaaaaaaaaaaaaaaaaa",
      ),
    );
    await waitFor(() =>
      expect(mocks.toastError).toHaveBeenCalledWith(
        "ERR:CONFIRMATIONS_UNAVAILABLE",
      ),
    );
    expect(mocks.toastWarning).not.toHaveBeenCalled();
  });

  it("disables decisions for requests that are already expired", async () => {
    serve(() => [
      item({ expires_at: new Date(Date.now() - 1000).toISOString() }),
    ]);
    renderPage();
    const id = "mc_aaaaaaaaaaaaaaaaaaaaaaaa";
    expect(
      (await screen.findByTestId(`mcp-confirmation-countdown-${id}`))
        .textContent,
    ).toBe("Expired");
    expect(
      (
        screen.getByTestId(
          `mcp-confirmation-approve-${id}`,
        ) as HTMLButtonElement
      ).disabled,
    ).toBe(true);
    expect(
      (screen.getByTestId(`mcp-confirmation-deny-${id}`) as HTMLButtonElement)
        .disabled,
    ).toBe(true);
  });

  it("flips to expired while the page is open", async () => {
    serve(() => [
      item({ expires_at: new Date(Date.now() + 1500).toISOString() }),
    ]);
    renderPage();
    const id = "mc_aaaaaaaaaaaaaaaaaaaaaaaa";
    const approve = (await screen.findByTestId(
      `mcp-confirmation-approve-${id}`,
    )) as HTMLButtonElement;
    expect(approve.disabled).toBe(false);
    await waitFor(
      () =>
        expect(
          screen.getByTestId(`mcp-confirmation-countdown-${id}`).textContent,
        ).toBe("Expired"),
      { timeout: 4000 },
    );
    expect(approve.disabled).toBe(true);
  });

  it("shows approved-but-unused requests as waiting for the client, without buttons", async () => {
    serve(() => [item({ status: "approved" })]);
    renderPage();
    expect(
      await screen.findByTestId(
        "mcp-confirmation-approved-mc_aaaaaaaaaaaaaaaaaaaaaaaa",
      ),
    ).toBeTruthy();
    expect(
      screen.queryByTestId(
        "mcp-confirmation-approve-mc_aaaaaaaaaaaaaaaaaaaaaaaa",
      ),
    ).toBeNull();
    expect(
      screen.queryByTestId("mcp-confirmation-deny-mc_aaaaaaaaaaaaaaaaaaaaaaaa"),
    ).toBeNull();
  });

  it("refreshes on demand", async () => {
    serve(() => []);
    renderPage();
    await screen.findByText("Nothing is waiting for you");
    const before = listCalls().length;
    fireEvent.click(screen.getByTestId("mcp-confirmations-refresh"));
    await waitFor(() => expect(listCalls().length).toBeGreaterThan(before));
  });

  it("surfaces a load failure with a retry", async () => {
    mocks.mailboxRequest.mockRejectedValue(
      apiError(503, "CONFIRMATIONS_UNAVAILABLE"),
    );
    renderPage();
    const alert = await screen.findByTestId("mcp-confirmations-error");
    expect(alert.textContent).toContain("ERR:CONFIRMATIONS_UNAVAILABLE");
    mocks.mailboxRequest.mockResolvedValue({ confirmations: [] });
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Nothing is waiting for you")).toBeTruthy();
  });

  describe("untrusted content", () => {
    const XSS = '<img src=x onerror="alert(1)"><script>alert(2)</script>';

    it("renders hostile arguments, names and bidi tricks as inert text", async () => {
      serve(() => [
        item({
          plugin_id: "<b>crm</b>",
          tool_id: "evil\u202etool",
          args: { note: XSS, link: "javascript:alert(3)" },
        }),
      ]);
      const { container } = renderPage();
      const id = "mc_aaaaaaaaaaaaaaaaaaaaaaaa";
      const args = await screen.findByTestId(`mcp-confirmation-args-${id}`);
      // Literal text, not markup.
      expect(args.textContent).toContain("<img src=x");
      expect(args.textContent).toContain("<script>alert(2)</script>");
      expect(container.querySelector("img")).toBeNull();
      expect(container.querySelector("script")).toBeNull();
      expect(container.querySelector("a[href^='javascript']")).toBeNull();
      expect(container.querySelector("b")).toBeNull();
      // Names are escaped; the bidi override is stripped.
      expect(screen.getByTestId(`mcp-confirmation-app-${id}`).textContent).toBe(
        "<b>crm</b>",
      );
      expect(
        screen.getByTestId(`mcp-confirmation-tool-${id}`).textContent,
      ).toBe("eviltool");
    });

    it("truncates long arguments with an expander and a hard cap", async () => {
      const long = "x".repeat(20_000);
      serve(() => [item({ args: { blob: long } })]);
      renderPage();
      const id = "mc_aaaaaaaaaaaaaaaaaaaaaaaa";
      const args = await screen.findByTestId(`mcp-confirmation-args-${id}`);
      expect(args.textContent!.length).toBeLessThanOrEqual(600);
      expect(
        screen.getByText(/Truncated, 20\d{3} characters in total/),
      ).toBeTruthy();
      fireEvent.click(screen.getByTestId(`mcp-confirmation-toggle-${id}`));
      const expanded = screen.getByTestId(`mcp-confirmation-args-${id}`);
      expect(expanded.textContent!.length).toBeGreaterThan(600);
      expect(expanded.textContent!.length).toBeLessThanOrEqual(8000);
      // Even expanded, the dialog never renders the full 20k payload.
      fireEvent.click(screen.getByTestId(`mcp-confirmation-approve-${id}`));
      const dialogArgs = await screen.findByTestId("mcp-approve-args");
      expect(dialogArgs.textContent!.length).toBeLessThanOrEqual(8000);
    });

    it("shows an empty-arguments marker", async () => {
      serve(() => [item({ args: {} })]);
      renderPage();
      expect(await screen.findByText("No arguments")).toBeTruthy();
    });
  });
});
