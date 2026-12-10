import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiRequestError } from "@/lib/api/client";
import { PluginsSourcesPage } from "./plugins-sources-page";
import * as pluginsApi from "./api";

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
      typeof opts?.defaultValue === "string" ? opts.defaultValue : key,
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

vi.mock("./api", async (importOriginal) => {
  const actual = await importOriginal<typeof pluginsApi>();
  return {
    ...actual,
    listCatalogSources: vi.fn(),
    listTrustedPublishers: vi.fn(),
    addCatalogSource: vi.fn(),
    deleteCatalogSource: vi.fn(),
  };
});

const stepUpRequired = () =>
  new ApiRequestError(401, { error: { code: "STEP_UP_REQUIRED" } });
const forbidden = () =>
  new ApiRequestError(403, { error: { code: "FORBIDDEN" } });

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <PluginsSourcesPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

async function submitNewSource() {
  fireEvent.change(
    await screen.findByPlaceholderText("Source name (e.g. Official)"),
    { target: { value: "Partner" } },
  );
  fireEvent.change(
    screen.getByPlaceholderText("https://registry.example.com/index.json"),
    { target: { value: "https://partner.example/index.json" } },
  );
  fireEvent.change(screen.getAllByPlaceholderText("Publisher ID")[0], {
    target: { value: "partner-pub" },
  });
  fireEvent.change(
    screen.getAllByPlaceholderText("Ed25519 public key (base64)")[0],
    {
      target: { value: "a2V5" },
    },
  );
  await act(async () =>
    fireEvent.click(screen.getByRole("button", { name: "Add Source" })),
  );
}

const NEW_SOURCE = {
  name: "Partner",
  index_url: "https://partner.example/index.json",
  publisher: "partner-pub",
  public_key_b64: "a2V5",
};

describe("PluginsSourcesPage Step-Up for catalog sources", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    h.isSuperAdmin = true;
    vi.mocked(pluginsApi.listCatalogSources).mockResolvedValue([
      {
        id: 7,
        name: "Official",
        index_url: "https://catalog.example/index.json",
        publisher: "urmail",
        public_key_b64: "k",
        enabled: true,
      },
    ]);
    vi.mocked(pluginsApi.listTrustedPublishers).mockResolvedValue([]);
    vi.mocked(pluginsApi.addCatalogSource).mockResolvedValue();
    vi.mocked(pluginsApi.deleteCatalogSource).mockResolvedValue();
  });

  afterEach(cleanup);

  it("add source: prompts on STEP_UP_REQUIRED and retries exactly once with the token", async () => {
    vi.mocked(pluginsApi.addCatalogSource)
      .mockRejectedValueOnce(stepUpRequired())
      .mockResolvedValueOnce();
    renderPage();
    await submitNewSource();

    expect(screen.getByTestId("mock-step-up")).toBeTruthy();
    await act(async () =>
      fireEvent.click(screen.getByRole("button", { name: "Verify Step-Up" })),
    );

    await waitFor(() =>
      expect(pluginsApi.addCatalogSource).toHaveBeenCalledTimes(2),
    );
    expect(vi.mocked(pluginsApi.addCatalogSource).mock.calls).toEqual([
      [NEW_SOURCE, undefined],
      [NEW_SOURCE, "tok-1"],
    ]);
    expect(h.toastSuccess).toHaveBeenCalledTimes(1);
  });

  it("add source: cancelling Step-Up does not retry and keeps the form for another try", async () => {
    vi.mocked(pluginsApi.addCatalogSource).mockRejectedValue(stepUpRequired());
    renderPage();
    await submitNewSource();
    await act(async () =>
      fireEvent.click(screen.getByRole("button", { name: "Cancel Step-Up" })),
    );

    expect(pluginsApi.addCatalogSource).toHaveBeenCalledTimes(1);
    expect(h.toastError).not.toHaveBeenCalled();
    expect(
      (
        screen.getByPlaceholderText(
          "Source name (e.g. Official)",
        ) as HTMLInputElement
      ).value,
    ).toBe("Partner");
  });

  it("add source: a second STEP_UP_REQUIRED is reported, not retried again", async () => {
    vi.mocked(pluginsApi.addCatalogSource).mockRejectedValue(stepUpRequired());
    renderPage();
    await submitNewSource();
    await act(async () =>
      fireEvent.click(screen.getByRole("button", { name: "Verify Step-Up" })),
    );

    await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1));
    expect(pluginsApi.addCatalogSource).toHaveBeenCalledTimes(2);
  });

  it("add source: 403 FORBIDDEN shows the super-admin message without Step-Up", async () => {
    vi.mocked(pluginsApi.addCatalogSource).mockRejectedValue(forbidden());
    renderPage();
    await submitNewSource();

    await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1));
    expect(h.toastError).toHaveBeenCalledWith("error.SUPER_ADMIN_REQUIRED");
    expect(screen.queryByTestId("mock-step-up")).toBeNull();
  });

  it("delete source: retries once with the token; cancel stops", async () => {
    vi.mocked(pluginsApi.deleteCatalogSource)
      .mockRejectedValueOnce(stepUpRequired())
      .mockResolvedValueOnce();
    renderPage();
    const del = await screen.findByRole("button", {
      name: "page.open_platform.plugins.catalog_delete_source",
    });
    await act(async () => fireEvent.click(del));
    await act(async () =>
      fireEvent.click(screen.getByRole("button", { name: "Verify Step-Up" })),
    );

    await waitFor(() =>
      expect(pluginsApi.deleteCatalogSource).toHaveBeenCalledTimes(2),
    );
    expect(vi.mocked(pluginsApi.deleteCatalogSource).mock.calls).toEqual([
      [7, undefined],
      [7, "tok-1"],
    ]);

    vi.mocked(pluginsApi.deleteCatalogSource).mockReset();
    vi.mocked(pluginsApi.deleteCatalogSource).mockRejectedValue(
      stepUpRequired(),
    );
    await act(async () => fireEvent.click(del));
    await act(async () =>
      fireEvent.click(screen.getByRole("button", { name: "Cancel Step-Up" })),
    );
    expect(pluginsApi.deleteCatalogSource).toHaveBeenCalledTimes(1);
    expect(h.toastError).not.toHaveBeenCalled();
  });

  it("delete source: 403 FORBIDDEN shows the super-admin message without Step-Up", async () => {
    vi.mocked(pluginsApi.deleteCatalogSource).mockRejectedValue(forbidden());
    renderPage();
    const del = await screen.findByRole("button", {
      name: "page.open_platform.plugins.catalog_delete_source",
    });
    await act(async () => fireEvent.click(del));

    await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1));
    expect(h.toastError).toHaveBeenCalledWith("error.SUPER_ADMIN_REQUIRED");
    expect(screen.queryByTestId("mock-step-up")).toBeNull();
  });

  it("disables add/delete with a hint for a non-super admin", async () => {
    h.isSuperAdmin = false;
    renderPage();
    const del = await screen.findByRole("button", {
      name: "page.open_platform.plugins.catalog_delete_source",
    });
    expect((del as HTMLButtonElement).disabled).toBe(true);
    expect(
      (screen.getByRole("button", { name: "Add Source" }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);
    expect(
      document.querySelector('span[title="error.SUPER_ADMIN_REQUIRED"]'),
    ).not.toBeNull();
  });
});
