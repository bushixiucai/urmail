import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter } from "react-router-dom";
import { ThemesGalleryPage } from "./themes-gallery-page";
import { request } from "@/lib/api/client";
import type { AppearanceThemeSummary } from "./types";

const authMock = vi.hoisted(() => ({
  value: null as null | {
    hasAnyPermission: (...perms: string[]) => boolean;
    hasPermission: (perm: string) => boolean;
    isSuperAdmin: boolean;
  },
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (
      key: string,
      opts?: {
        defaultValue?: string;
        name?: string;
        count?: number;
        id?: string;
      },
    ) => {
      let text = opts?.defaultValue ?? key;
      if (opts?.name) text = text.replace("{{name}}", opts.name);
      if (typeof opts?.count === "number") {
        text = text.replace("{{count}}", String(opts.count));
      }
      if (opts?.id) text = text.replace("{{id}}", opts.id);
      return text;
    },
  }),
}));

vi.mock("@/app/auth-context", () => ({
  useOptionalAuth: () => authMock.value,
}));

vi.mock("@/lib/api/client", () => {
  class MockApiRequestError extends Error {
    status: number;
    code: string;
    messageKey: string;
    params: Record<string, unknown>;

    constructor(
      status: number,
      body: {
        error: {
          code: string;
          message?: string;
          params?: Record<string, unknown>;
        };
      },
    ) {
      super(body.error.message || body.error.code);
      this.status = status;
      this.code = body.error.code;
      this.messageKey = body.error.message ?? "";
      this.params = body.error.params ?? {};
    }
  }
  return {
    request: vi.fn(),
    getSessionToken: () => "test-token",
    ApiRequestError: MockApiRequestError,
  };
});

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    err instanceof Error ? err.message : "error",
}));

const mockedRequest = vi.mocked(request);

describe("ThemesGalleryPage", () => {
  const sampleThemes: AppearanceThemeSummary[] = [
    {
      id: "builtin-vellum",
      theme_type: "skin",
      active_version: "1.0.0",
      publisher: "urmail-official",
      is_builtin: true,
      auto_update: false,
      status: "running",
      manifest: {
        name: "Vellum",
        description: "Built-in default webmail theme",
        license: "AGPL-3.0",
        supported_ui_slots: ["login.hero", "webmail.sidebar"],
        supported_capabilities: ["color_mode", "density"],
      },
    },
    {
      id: "ocean-skin",
      theme_type: "skin",
      active_version: "1.2.0",
      publisher: "acme-design",
      is_builtin: false,
      auto_update: false,
      status: "running",
      warning_untested: true,
      manifest: {
        name: "Ocean Skin",
        description: "Calm ocean palette",
        license: "MIT",
        supported_ui_slots: ["webmail.topbar"],
        supported_capabilities: ["color_mode"],
      },
    },
    {
      id: "custom-spa",
      theme_type: "app",
      active_version: "2.0.0",
      publisher: "third-party",
      is_builtin: false,
      auto_update: true,
      status: "disabled_incompatible",
      incompatible_reason: {
        compatible: false,
        reasons: ["Requires theme_sdk ^2.0.0"],
      },
      manifest: {
        name: "Custom App SPA",
        description: "Custom React webmail app",
        license: "Apache-2.0",
        supported_ui_slots: ["webmail.root"],
        supported_capabilities: ["custom_router"],
      },
    },
  ];

  beforeEach(() => {
    authMock.value = {
      hasAnyPermission: () => true,
      hasPermission: () => true,
      isSuperAdmin: true,
    };

    mockedRequest.mockImplementation(
      async (path: string, init?: { method?: string }) => {
        if (path === "/api/v1/console/appearance/themes") {
          return {
            themes: sampleThemes,
            assignments: [{ scope: "platform", theme_id: "builtin-vellum" }],
          };
        }
        if (path === "/api/v1/console/appearance/migration-reports") {
          return { reports: [] };
        }
        if (path === "/api/v1/auth/mfa/status") {
          return { mfa_enabled: true, telegram_push_available: false };
        }
        if (path === "/api/v1/auth/step-up" && init?.method === "POST") {
          return { step_up_token: "step-up-tok-1", auth_method: "totp" };
        }
        return {};
      },
    );
  });

  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("renders builtin-vellum and third-party themes, and hides Delete on builtin", async () => {
    render(
      <MemoryRouter>
        <ThemesGalleryPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("theme-card-builtin-vellum")).toBeTruthy();
    });

    expect(screen.getByTestId("theme-card-ocean-skin")).toBeTruthy();
    expect(screen.getByTestId("theme-card-custom-spa")).toBeTruthy();

    expect(screen.queryByTestId("theme-delete-btn-builtin-vellum")).toBeNull();
    expect(screen.getByTestId("theme-delete-btn-ocean-skin")).toBeTruthy();
    expect(screen.getByTestId("theme-delete-btn-custom-spa")).toBeTruthy();
  });

  it("opens ThemeDetailDrawer with metadata, slots, capabilities, and sandbox button for app themes", async () => {
    render(
      <MemoryRouter>
        <ThemesGalleryPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("theme-details-btn-custom-spa")).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId("theme-details-btn-custom-spa"));

    await waitFor(() => {
      expect(screen.getByTestId("theme-detail-drawer-custom-spa")).toBeTruthy();
    });

    expect(screen.getByText("webmail.root")).toBeTruthy();
    expect(screen.getByText("custom_router")).toBeTruthy();
    expect(screen.getByText("Requires theme_sdk ^2.0.0")).toBeTruthy();
    expect(
      screen.getByTestId("theme-detail-auto-update-custom-spa"),
    ).toBeTruthy();
    expect(
      screen.getByTestId("theme-detail-sandbox-btn-custom-spa"),
    ).toBeTruthy();
  });

  it("uploads a .urtheme package after step-up verification", async () => {
    render(
      <MemoryRouter>
        <ThemesGalleryPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("upload-theme-btn")).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId("upload-theme-btn"));

    const fileInput = await screen.findByLabelText("Theme package (.urtheme)");
    const fakeFile = new File(["PK\x03\x04demo"], "demo.urtheme", {
      type: "application/octet-stream",
    });
    // Ensure arrayBuffer works in jsdom
    Object.defineProperty(fakeFile, "arrayBuffer", {
      value: async () => new TextEncoder().encode("demo").buffer,
    });
    fireEvent.change(fileInput, { target: { files: [fakeFile] } });

    const submitBtn = screen.getByTestId("upload-theme-submit-btn");
    fireEvent.submit(submitBtn.closest("form")!);

    // Step-up dialog opens
    const totpInput = await screen.findByPlaceholderText("123456");
    fireEvent.change(totpInput, { target: { value: "654321" } });
    fireEvent.submit(totpInput.closest("form")!);

    await waitFor(() => {
      expect(mockedRequest).toHaveBeenCalledWith(
        "/api/open/v1/themes",
        expect.objectContaining({
          method: "POST",
          headers: { "X-UrMail-Step-Up": "step-up-tok-1" },
          body: expect.objectContaining({
            package_b64: expect.any(String),
          }),
        }),
      );
    });
  });

  it("renders localized migration notice and dismisses report", async () => {
    mockedRequest.mockImplementation(
      async (path: string, opts?: { method?: string }) => {
        if (path === "/api/v1/console/appearance/themes") {
          return { themes: [], assignments: [] };
        }
        if (path === "/api/v1/console/appearance/migration-reports") {
          if (opts?.method === "DELETE") {
            return { dismissed: true };
          }
          return {
            reports: [
              {
                id: 7,
                brand_slug: "urmail",
                brand_name: "urMail",
                reason: "no_matching_domain",
                payload: {},
                created_at: "2026-12-07T00:00:00Z",
              },
            ],
          };
        }
        if (path === "/api/v1/console/appearance/migration-reports/7") {
          return { dismissed: true };
        }
        return {};
      },
    );

    render(
      <MemoryRouter>
        <ThemesGalleryPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("appearance-migration-banner")).toBeTruthy();
    });
    expect(screen.getByText(/No matching mail domain found/i)).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));

    await waitFor(() => {
      expect(mockedRequest).toHaveBeenCalledWith(
        "/api/v1/console/appearance/migration-reports/7",
        expect.objectContaining({ method: "DELETE" }),
      );
      expect(screen.queryByTestId("appearance-migration-banner")).toBeNull();
    });
  });
});
