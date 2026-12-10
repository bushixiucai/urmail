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
import { ApiRequestError, request } from "@/lib/api/client";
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
      id: "builtin-default",
      active_version: "1.0.0",
      publisher: "urmail-official",
      is_builtin: true,
      auto_update: false,
      status: "running",
      manifest: {
        name: "Default",
        description: "Built-in default webmail theme",
        license: "AGPL-3.0",
      },
    },
    {
      id: "ocean-skin",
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
      },
    },
    {
      id: "custom-spa",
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
            assignments: [{ scope: "platform", theme_id: "builtin-default" }],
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

  it("renders builtin-default and third-party themes, and hides Delete on builtin", async () => {
    render(
      <MemoryRouter>
        <ThemesGalleryPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("theme-card-builtin-default")).toBeTruthy();
    });

    expect(screen.getByTestId("theme-card-ocean-skin")).toBeTruthy();
    expect(screen.getByTestId("theme-card-custom-spa")).toBeTruthy();

    expect(screen.queryByTestId("theme-delete-btn-builtin-default")).toBeNull();
    expect(screen.getByTestId("theme-delete-btn-ocean-skin")).toBeTruthy();
    expect(screen.getByTestId("theme-delete-btn-custom-spa")).toBeTruthy();
  });

  it("opens ThemeDetailDrawer with metadata and without removed legacy sections", async () => {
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

    expect(screen.queryByText("Supported UI Slots")).toBeNull();
    expect(screen.queryByText("Supported Capabilities")).toBeNull();
    expect(screen.getByText("Requires theme_sdk ^2.0.0")).toBeTruthy();
    expect(
      screen.getByTestId("theme-detail-auto-update-custom-spa"),
    ).toBeTruthy();
    expect(
      screen.queryByTestId("theme-detail-sandbox-btn-custom-spa"),
    ).toBeNull();
    expect(screen.queryByText("App SPA")).toBeNull();
    expect(screen.queryByText("CSS Skin")).toBeNull();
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

  it("shows version history in ThemeDetailDrawer and rolls back via StepUpDialog", async () => {
    mockedRequest.mockImplementation(
      async (path: string, init?: { method?: string }) => {
        if (path === "/api/v1/console/appearance/themes") {
          return {
            themes: sampleThemes,
            assignments: [{ scope: "platform", theme_id: "builtin-default" }],
          };
        }
        if (path === "/api/v1/console/appearance/migration-reports") {
          return { reports: [] };
        }
        if (path === "/api/open/v1/themes/ocean-skin/packages") {
          return {
            packages: [
              {
                id: 2,
                theme_id: "ocean-skin",
                version: "1.2.0",
                digest: "sha256:new",
                installed_at: "2026-12-08T08:00:00Z",
              },
              {
                id: 1,
                theme_id: "ocean-skin",
                version: "1.1.0",
                digest: "sha256:old",
                installed_at: "2026-12-07T08:00:00Z",
              },
            ],
          };
        }
        if (path === "/api/v1/auth/mfa/status") {
          return { mfa_enabled: true, telegram_push_available: false };
        }
        if (path === "/api/v1/auth/step-up" && init?.method === "POST") {
          return { step_up_token: "step-up-rb-1", auth_method: "totp" };
        }
        if (
          path === "/api/open/v1/themes/ocean-skin/rollback" &&
          init?.method === "POST"
        ) {
          return { ok: true };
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
      expect(screen.getByTestId("theme-details-btn-ocean-skin")).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId("theme-details-btn-ocean-skin"));

    await waitFor(() => {
      expect(screen.getByTestId("theme-rollback-btn-1.1.0")).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId("theme-rollback-btn-1.1.0"));

    const totpInput = await screen.findByPlaceholderText("123456");
    fireEvent.change(totpInput, { target: { value: "654321" } });
    fireEvent.submit(totpInput.closest("form")!);

    await waitFor(() => {
      expect(mockedRequest).toHaveBeenCalledWith(
        "/api/open/v1/themes/ocean-skin/rollback",
        expect.objectContaining({
          method: "POST",
          headers: { "X-UrMail-Step-Up": "step-up-rb-1" },
          body: { version: "1.1.0" },
        }),
      );
    });
  });

  it("asks for step-up before changing a theme's auto-update setting", async () => {
    render(
      <MemoryRouter>
        <ThemesGalleryPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("theme-details-btn-ocean-skin")).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId("theme-details-btn-ocean-skin"));
    fireEvent.click(
      await screen.findByTestId("theme-detail-auto-update-ocean-skin"),
    );

    // Nothing is sent until the user re-verifies.
    expect(mockedRequest).not.toHaveBeenCalledWith(
      "/api/open/v1/themes/ocean-skin/auto-update",
      expect.anything(),
    );

    const totpInput = await screen.findByPlaceholderText("123456");
    fireEvent.change(totpInput, { target: { value: "123456" } });
    fireEvent.submit(totpInput.closest("form")!);

    await waitFor(() => {
      expect(mockedRequest).toHaveBeenCalledWith(
        "/api/open/v1/themes/ocean-skin/auto-update",
        expect.objectContaining({
          method: "POST",
          headers: { "X-UrMail-Step-Up": "step-up-tok-1" },
          body: { auto_update: expect.any(Boolean) },
        }),
      );
    });
  });

  it("inspects .urtheme package before upload and supports delete purge_data checkbox", async () => {
    mockedRequest.mockImplementation(
      async (path: string, init?: { method?: string }) => {
        if (path === "/api/v1/console/appearance/themes") {
          return {
            themes: sampleThemes,
            assignments: [{ scope: "platform", theme_id: "builtin-default" }],
          };
        }
        if (path === "/api/v1/console/appearance/migration-reports") {
          return { reports: [] };
        }
        if (path === "/api/open/v1/themes/inspect" && init?.method === "POST") {
          return {
            id: "nordic-skin",
            name: "Nordic Skin",
            version: "1.5.0",
            publisher: "urmail-official",
            signed: true,
            trusted: true,
            compatible: true,
          };
        }
        if (path === "/api/v1/auth/mfa/status") {
          return { mfa_enabled: true, telegram_push_available: false };
        }
        if (path === "/api/v1/auth/step-up" && init?.method === "POST") {
          return { step_up_token: "step-up-del-1", auth_method: "totp" };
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
      expect(screen.getByTestId("upload-theme-btn")).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId("upload-theme-btn"));

    const fileInput = await screen.findByLabelText("Theme package (.urtheme)");
    const fakeFile = new File(["PK\x03\x04nordic"], "nordic.urtheme", {
      type: "application/octet-stream",
    });
    Object.defineProperty(fakeFile, "arrayBuffer", {
      value: async () => new TextEncoder().encode("nordic").buffer,
    });
    fireEvent.change(fileInput, { target: { files: [fakeFile] } });

    await waitFor(() => {
      expect(screen.getByTestId("upload-theme-inspect-preview")).toBeTruthy();
    });
    expect(screen.getByText("Nordic Skin")).toBeTruthy();
    expect(screen.getByText("v1.5.0")).toBeTruthy();
    expect(screen.getByText("已签名 · 受信任发布者")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));

    // Delete dialog with purge_data checkbox
    fireEvent.click(screen.getByTestId("theme-delete-btn-ocean-skin"));
    const purgeCheckbox = await screen.findByTestId(
      "delete-theme-purge-checkbox",
    );
    expect(purgeCheckbox.getAttribute("data-state")).toBe("unchecked");
    fireEvent.click(purgeCheckbox);
    expect(purgeCheckbox.getAttribute("data-state")).toBe("checked");

    fireEvent.click(screen.getByTestId("delete-theme-confirm-btn"));

    const totpInput = await screen.findByPlaceholderText("123456");
    fireEvent.change(totpInput, { target: { value: "654321" } });
    fireEvent.submit(totpInput.closest("form")!);

    await waitFor(() => {
      expect(mockedRequest).toHaveBeenCalledWith(
        "/api/open/v1/themes/ocean-skin?purge_data=true",
        expect.objectContaining({
          method: "DELETE",
          headers: { "X-UrMail-Step-Up": "step-up-del-1" },
        }),
      );
    });
  });

  describe("activate (code-carrying themes need step-up)", () => {
    const publishCalls = () =>
      mockedRequest.mock.calls.filter(
        ([path]) => path === "/api/v1/console/appearance/publish",
      );
    const draftCalls = () =>
      mockedRequest.mock.calls.filter(
        ([path]) => path === "/api/v1/console/appearance/draft",
      );
    const discardCalls = () =>
      mockedRequest.mock.calls.filter(
        ([path]) => path === "/api/v1/console/appearance/discard",
      );

    /** Backend double: publish answers 403 STEP_UP_REQUIRED without a token. */
    const installActivateBackend = (publishFails?: "always") => {
      mockedRequest.mockImplementation(
        async (path: string, init?: { method?: string; body?: unknown }) => {
          if (path === "/api/v1/console/appearance/themes") {
            return {
              themes: sampleThemes,
              assignments: [{ scope: "platform", theme_id: "builtin-default" }],
            };
          }
          if (path === "/api/v1/console/appearance/migration-reports") {
            return { reports: [] };
          }
          if (path === "/api/v1/auth/mfa/status") {
            return { mfa_enabled: true, telegram_push_available: false };
          }
          if (path === "/api/v1/auth/step-up" && init?.method === "POST") {
            return { step_up_token: "step-up-act-1", auth_method: "totp" };
          }
          if (path === "/api/v1/console/appearance/publish") {
            const token = (init?.body as { step_up_token?: string } | undefined)
              ?.step_up_token;
            if (publishFails === "always" || !token) {
              throw new ApiRequestError(403, {
                error: { code: "STEP_UP_REQUIRED", message: "step-up needed" },
              });
            }
            return { revision: 2 };
          }
          return {};
        },
      );
    };

    const openActivate = async () => {
      render(
        <MemoryRouter>
          <ThemesGalleryPage />
        </MemoryRouter>,
      );
      const btn = await screen.findByTestId("theme-activate-btn-ocean-skin");
      fireEvent.click(btn);
    };

    it("re-verifies on STEP_UP_REQUIRED and retries only the publish with the token", async () => {
      installActivateBackend();
      await openActivate();

      const totpInput = await screen.findByPlaceholderText("123456");
      fireEvent.change(totpInput, { target: { value: "654321" } });
      fireEvent.submit(totpInput.closest("form")!);

      await waitFor(() => {
        expect(publishCalls()).toHaveLength(2);
      });
      expect(publishCalls()[0]?.[1]).toEqual(
        expect.objectContaining({ body: { scope: "platform" } }),
      );
      expect(publishCalls()[1]?.[1]).toEqual(
        expect.objectContaining({
          body: { scope: "platform", step_up_token: "step-up-act-1" },
        }),
      );
      // The draft is saved exactly once and nothing is rolled back.
      expect(draftCalls()).toHaveLength(1);
      expect(discardCalls()).toHaveLength(0);
    });

    it("discards the saved draft when the user cancels the verification", async () => {
      installActivateBackend();
      await openActivate();

      await screen.findByPlaceholderText("123456");
      fireEvent.click(screen.getByRole("button", { name: "action.cancel" }));

      await waitFor(() => {
        expect(discardCalls()).toHaveLength(1);
      });
      expect(discardCalls()[0]?.[1]).toEqual(
        expect.objectContaining({ body: { scope: "platform" } }),
      );
      expect(publishCalls()).toHaveLength(1);
    });

    it("discards the draft and does not loop when the retried publish fails again", async () => {
      installActivateBackend("always");
      await openActivate();

      const totpInput = await screen.findByPlaceholderText("123456");
      fireEvent.change(totpInput, { target: { value: "654321" } });
      fireEvent.submit(totpInput.closest("form")!);

      await waitFor(() => {
        expect(discardCalls()).toHaveLength(1);
      });
      // First attempt + exactly one retry, never a second prompt cycle.
      expect(publishCalls()).toHaveLength(2);
      expect(screen.queryByPlaceholderText("123456")).toBeNull();
    });

    it("does not prompt for themes that publish without step-up", async () => {
      mockedRequest.mockImplementation(async (path: string) => {
        if (path === "/api/v1/console/appearance/themes") {
          return {
            themes: sampleThemes,
            assignments: [{ scope: "platform", theme_id: "builtin-default" }],
          };
        }
        if (path === "/api/v1/console/appearance/migration-reports") {
          return { reports: [] };
        }
        if (path === "/api/v1/console/appearance/publish") {
          return { revision: 2 };
        }
        return {};
      });
      await openActivate();

      await waitFor(() => {
        expect(publishCalls()).toHaveLength(1);
      });
      expect(screen.queryByPlaceholderText("123456")).toBeNull();
      expect(discardCalls()).toHaveLength(0);
    });
  });
});
