import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter } from "react-router-dom";
import { ThemesSection } from "./themes-section";
import { request } from "@/lib/api/client";
import type { ThemeAssignmentRecord, ThemeRecord } from "./types";

const authMock = vi.hoisted(() => ({
  value: null as null | {
    hasAnyPermission: (...perms: string[]) => boolean;
    hasPermission: (perm: string) => boolean;
    isSuperAdmin: boolean;
  },
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string) => key,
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

describe("ThemesSection", () => {
  const sampleThemes: ThemeRecord[] = [
    {
      id: "ocean-skin",
      theme_type: "skin",
      active_version: "1.2.0",
      publisher: "acme-design",
      is_builtin: false,
      auto_update: false,
      status: "running",
      warning_untested: true,
      tokens: {
        "--vellum-ground": "#e6f4f9",
        "--vellum-cta": "#0284c7",
      },
      manifest: {
        schema_version: 1,
        kind: "theme",
        theme_type: "skin",
        id: "ocean-skin",
        name: "Ocean Skin",
        version: "1.2.0",
        publisher: "acme-design",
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
        failed_contracts: [
          {
            kind: "theme_sdk",
            id: "theme_sdk",
            required: "^2.0.0",
            actual: "1.0.0",
          },
        ],
      },
      manifest: {
        schema_version: 1,
        kind: "theme",
        theme_type: "app",
        id: "custom-spa",
        name: "Custom App SPA",
        version: "2.0.0",
        publisher: "third-party",
      },
    },
    {
      id: "horizon-app",
      theme_type: "app",
      active_version: "1.0.0",
      publisher: "urmail-official",
      is_builtin: false,
      auto_update: false,
      status: "running",
      manifest: {
        schema_version: 1,
        kind: "theme",
        theme_type: "app",
        id: "horizon-app",
        name: "Horizon App SPA",
        version: "1.0.0",
        publisher: "urmail-official",
      },
    },
  ];

  const sampleAssignments: ThemeAssignmentRecord[] = [
    { scope: "platform", theme_id: "builtin-vellum" },
    { scope: "domain", domain_id: 42, theme_id: "ocean-skin" },
  ];

  beforeEach(() => {
    mockedRequest.mockReset();
    mockedRequest.mockImplementation(async (path: string) => {
      if (path === "/api/open/v1/themes") {
        // Deliberately omit builtin-vellum to verify UI ensures it is visible.
        return { themes: sampleThemes };
      }
      if (path === "/api/open/v1/themes/assignments") {
        return { assignments: sampleAssignments };
      }
      if (path === "/api/v1/domains?page_size=100") {
        return { domains: [{ id: 42, name: "example.com" }] };
      }
      if (path === "/api/v1/auth/mfa/status") {
        return { mfa_enabled: false };
      }
      if (path === "/api/v1/auth/step-up") {
        return { step_up_token: "stepup-tok-123", auth_method: "password" };
      }
      return { ok: true };
    });
  });

  afterEach(() => {
    cleanup();
    authMock.value = null;
  });

  it("ensures builtin-vellum is visible and renders type, risk, and status badges", async () => {
    render(
      <MemoryRouter>
        <ThemesSection />
      </MemoryRouter>,
    );

    const vellumRow = await screen.findByTestId("theme-row-builtin-vellum");
    expect(vellumRow).toBeTruthy();
    expect(
      within(vellumRow).getByText("page.open_platform.themes.type_skin"),
    ).toBeTruthy();
    expect(
      within(vellumRow).getByText("page.open_platform.themes.risk_low"),
    ).toBeTruthy();
    expect(
      within(vellumRow).getByText("page.open_platform.themes.builtin_badge"),
    ).toBeTruthy();

    const skinRow = screen.getByTestId("theme-row-ocean-skin");
    expect(
      within(skinRow).getByText("page.open_platform.themes.type_skin"),
    ).toBeTruthy();
    expect(
      within(skinRow).getByText("page.open_platform.themes.risk_low"),
    ).toBeTruthy();
    expect(
      within(skinRow).getByText("page.open_platform.themes.status_running"),
    ).toBeTruthy();
    expect(
      within(skinRow).getByText("page.open_platform.themes.warning_untested"),
    ).toBeTruthy();

    const appRow = screen.getByTestId("theme-row-custom-spa");
    expect(
      within(appRow).getByText("page.open_platform.themes.type_app"),
    ).toBeTruthy();
    expect(
      within(appRow).getByText("page.open_platform.themes.risk_high"),
    ).toBeTruthy();
    expect(
      within(appRow).getByText(
        "page.open_platform.themes.status_disabled_incompatible",
      ),
    ).toBeTruthy();
  });

  it("opens Live Skin Preview modal with skin CSS tokens and /webmail/?preview_theme link", async () => {
    render(
      <MemoryRouter>
        <ThemesSection />
      </MemoryRouter>,
    );

    await screen.findByTestId("theme-row-ocean-skin");
    fireEvent.click(screen.getByTestId("theme-preview-btn-ocean-skin"));

    const card = await screen.findByTestId("theme-preview-card-ocean-skin");
    expect(card.style.getPropertyValue("--vellum-ground")).toBe("#e6f4f9");
    expect(card.style.getPropertyValue("--vellum-cta")).toBe("#0284c7");

    const link = screen.getByTestId(
      "theme-preview-webmail-link-ocean-skin",
    ) as HTMLAnchorElement;
    expect(link.getAttribute("href")).toBe("/webmail/?preview_theme=ocean-skin");
  });

  it("supports platform and domain assignment with step-up MFA", async () => {
    render(
      <MemoryRouter>
        <ThemesSection />
      </MemoryRouter>,
    );

    await screen.findByTestId("theme-row-ocean-skin");

    // 1. Platform assignment
    fireEvent.click(screen.getByTestId("theme-assign-btn-ocean-skin"));
    fireEvent.click(
      await screen.findByText("page.open_platform.themes.assign_proceed"),
    );

    await waitFor(() => {
      expect(screen.getByText("page.open_platform.step_up.title")).toBeTruthy();
    });
    const pwInput = document.querySelector(
      'input[type="password"]',
    ) as HTMLInputElement;
    fireEvent.change(pwInput, { target: { value: "secret-pass" } });
    fireEvent.click(screen.getByText("page.open_platform.step_up.confirm"));

    await waitFor(() => {
      expect(mockedRequest).toHaveBeenCalledWith(
        "/api/open/v1/themes/ocean-skin/assign",
        {
          method: "POST",
          headers: { "X-UrMail-Step-Up": "stepup-tok-123" },
          body: { scope: "platform" },
        },
      );
    });

    // 2. Domain assignment
    fireEvent.click(screen.getByTestId("theme-assign-btn-ocean-skin"));
    const domainRadio = await screen.findByText(
      "page.open_platform.themes.scope_domain",
    );
    fireEvent.click(domainRadio);
    fireEvent.click(
      screen.getByText("page.open_platform.themes.assign_proceed"),
    );

    await waitFor(() => {
      expect(screen.getByText("page.open_platform.step_up.title")).toBeTruthy();
    });
    const pwInput2 = document.querySelector(
      'input[type="password"]',
    ) as HTMLInputElement;
    fireEvent.change(pwInput2, { target: { value: "secret-pass" } });
    fireEvent.click(screen.getByText("page.open_platform.step_up.confirm"));

    await waitFor(() => {
      expect(mockedRequest).toHaveBeenCalledWith(
        "/api/open/v1/themes/ocean-skin/assign",
        {
          method: "POST",
          headers: { "X-UrMail-Step-Up": "stepup-tok-123" },
          body: { scope: "domain", domain_id: 42 },
        },
      );
    });
  });

  it("protects builtin-vellum from deletion while allowing custom theme deletion with step-up", async () => {
    render(
      <MemoryRouter>
        <ThemesSection />
      </MemoryRouter>,
    );

    await screen.findByTestId("theme-row-builtin-vellum");

    const builtinDeleteBtn = screen.getByTestId(
      "theme-delete-btn-builtin-vellum",
    ) as HTMLButtonElement;
    expect(builtinDeleteBtn.disabled).toBe(true);
    fireEvent.click(builtinDeleteBtn);
    expect(screen.queryByText("page.open_platform.step_up.title")).toBeNull();

    const customDeleteBtn = screen.getByTestId(
      "theme-delete-btn-ocean-skin",
    ) as HTMLButtonElement;
    expect(customDeleteBtn.disabled).toBe(false);
    fireEvent.click(customDeleteBtn);

    await waitFor(() => {
      expect(screen.getByText("page.open_platform.step_up.title")).toBeTruthy();
    });
    const pwInput = document.querySelector(
      'input[type="password"]',
    ) as HTMLInputElement;
    fireEvent.change(pwInput, { target: { value: "secret-pass" } });
    fireEvent.click(screen.getByText("page.open_platform.step_up.confirm"));

    await waitFor(() => {
      expect(mockedRequest).toHaveBeenCalledWith(
        "/api/open/v1/themes/ocean-skin",
        {
          method: "DELETE",
          headers: { "X-UrMail-Step-Up": "stepup-tok-123" },
        },
      );
    });
  });

  it("renders app theme screenshot preview, fallback placeholder, and triggers sandbox preview session", async () => {
    const openSpy = vi
      .spyOn(window, "open")
      .mockImplementation(() => null);

    try {
      render(
        <MemoryRouter>
          <ThemesSection />
        </MemoryRouter>,
      );

      await screen.findByTestId("theme-row-horizon-app");
      fireEvent.click(screen.getByTestId("theme-preview-btn-horizon-app"));

      const img = (await screen.findByTestId(
        "theme-preview-screenshot-horizon-app",
      )) as HTMLImageElement;
      expect(img.getAttribute("src")).toBe(
        "/api/v1/console/themes/horizon-app/preview.png",
      );
      expect(
        screen.getByText("page.open_platform.themes.preview_sandbox_notice"),
      ).toBeTruthy();

      // Trigger screenshot onError fallback placeholder
      fireEvent.error(img);
      expect(
        await screen.findByTestId(
          "theme-preview-screenshot-fallback-horizon-app",
        ),
      ).toBeTruthy();

      // Trigger Try in My Session (Sandbox Preview)
      fireEvent.click(
        screen.getByTestId("theme-preview-session-btn-horizon-app"),
      );

      await waitFor(() => {
        expect(mockedRequest).toHaveBeenCalledWith(
          "/api/v1/console/themes/horizon-app/preview-session",
          { method: "POST" },
        );
      });
      await waitFor(() => {
        expect(openSpy).toHaveBeenCalledWith("/webmail/", "_blank", "noopener");
      });
    } finally {
      openSpy.mockRestore();
    }
  });

  it("shows explicit high-risk confirmation note in Step-up MFA dialog when assigning an app theme", async () => {
    render(
      <MemoryRouter>
        <ThemesSection />
      </MemoryRouter>,
    );

    await screen.findByTestId("theme-row-horizon-app");
    fireEvent.click(screen.getByTestId("theme-assign-btn-horizon-app"));
    expect(
      await screen.findByText("page.open_platform.themes.app_spa_warning"),
    ).toBeTruthy();
    fireEvent.click(
      screen.getByText("page.open_platform.themes.assign_proceed"),
    );

    await waitFor(() => {
      expect(
        screen.getByText("page.open_platform.themes.step_up_app_assign_title"),
      ).toBeTruthy();
      expect(
        screen.getByText("page.open_platform.themes.step_up_app_assign_desc"),
      ).toBeTruthy();
    });

    const pwInput = document.querySelector(
      'input[type="password"]',
    ) as HTMLInputElement;
    fireEvent.change(pwInput, { target: { value: "secret-pass" } });
    fireEvent.click(screen.getByText("page.open_platform.step_up.confirm"));

    await waitFor(() => {
      expect(mockedRequest).toHaveBeenCalledWith(
        "/api/open/v1/themes/horizon-app/assign",
        {
          method: "POST",
          headers: { "X-UrMail-Step-Up": "stepup-tok-123" },
          body: { scope: "platform" },
        },
      );
    });
  });
});
