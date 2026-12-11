import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter } from "react-router-dom";
import { CustomizerPage } from "./customizer-page";
import * as appearanceApi from "./api";
import { request } from "@/lib/api/client";
import type {
  AppearanceSettingsRecord,
  AppearanceSettingsResponse,
} from "./types";

const authMock = vi.hoisted(() => ({
  value: {
    isSuperAdmin: true,
    domainScope: "all" as "all" | "selected",
    allowedDomainIds: [] as number[],
    hasPermission: () => true,
    hasAnyPermission: () => true,
  },
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (_key: string, opts?: { defaultValue?: string }) =>
      opts?.defaultValue ?? _key,
    i18n: { language: "en" },
  }),
}));

vi.mock("@/app/auth-context", () => ({
  useAuth: () => authMock.value,
}));

vi.mock("@/lib/api/client", () => ({
  request: vi.fn(),
  ApiRequestError: class MockApiRequestError extends Error {},
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    err instanceof Error ? err.message : "Error",
}));

vi.mock("@/components/ui/toast", () => ({
  useToast: () => ({
    toast: vi.fn(),
    toasts: [],
    dismiss: vi.fn(),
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
    onVerified: (token: string, authMethod: string) => void;
  }) =>
    open ? (
      <div data-testid="step-up-dialog">
        <button
          type="button"
          onClick={() => onVerified("stepup-tok-123", "totp")}
        >
          Verify Step-Up
        </button>
        <button type="button" onClick={() => onOpenChange(false)}>
          Dismiss Step-Up
        </button>
      </div>
    ) : null,
}));

vi.mock("./api", () => ({
  getAppearanceSettings: vi.fn(),
  saveAppearanceDraft: vi.fn(),
  publishAppearance: vi.fn(),
  discardAppearanceDraft: vi.fn(),
  resetDomainInheritance: vi.fn(),
  uploadAppearanceAsset: vi.fn(),
}));

function makeSettingsResponse(): AppearanceSettingsResponse {
  const themeId = "builtin-default";
  const baseSettings: AppearanceSettingsRecord = {
    id: 1,
    scope: "platform",
    domain_id: null,
    theme_id: themeId,
    draft_theme_id: null,
    identity: {
      site_name: "Initial Mail",
      primary_color_light: "#2563eb",
      primary_color_dark: "#60a5fa",
    },
    identity_draft: null,
    revision: 3,
    updated_at: "2026-12-07T00:00:00Z",
  };
  return {
    settings: baseSettings,
    platform_baseline: baseSettings,
    theme_options: {
      id: 1,
      scope: "platform",
      domain_id: null,
      theme_id: themeId,
      options: {
        radius: "standard",
        font_stack: "system",
        color_mode_default: "light",
        layout: {
          sidebar: "full",
          list_row: "two_line",
          reading_pane: "flat",
          compose: "dock",
          topbar: "standalone",
        },
      },
      options_draft: null,
      revision: 3,
      updated_at: "2026-12-07T00:00:00Z",
    },
    platform_options: {
      id: 1,
      scope: "platform",
      domain_id: null,
      theme_id: themeId,
      options: {},
      revision: 3,
      updated_at: "2026-12-07T00:00:00Z",
    },
    effective: {
      theme_id: themeId,
      identity: baseSettings.identity,
      options: {},
    },
  };
}

describe("CustomizerPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(request).mockResolvedValue({
      domains: [{ id: 10, name: "example.com" }],
    });
    vi.mocked(appearanceApi.getAppearanceSettings).mockResolvedValue(
      makeSettingsResponse(),
    );
    vi.mocked(appearanceApi.saveAppearanceDraft).mockResolvedValue({
      settings: {
        ...makeSettingsResponse().settings,
        revision: 4,
      },
      theme_options: makeSettingsResponse().theme_options,
    });
    vi.mocked(appearanceApi.publishAppearance).mockResolvedValue({
      ...makeSettingsResponse().settings,
      revision: 5,
    });
  });

  afterEach(() => {
    cleanup();
  });

  it("loads legacy settings and saves a branding draft without layout controls", async () => {
    render(
      <MemoryRouter>
        <CustomizerPage />
      </MemoryRouter>,
    );

    const siteNameInput = (await screen.findByLabelText(
      "Site Name",
    )) as HTMLInputElement;
    await waitFor(() => {
      expect(siteNameInput.value).toBe("Initial Mail");
    });

    fireEvent.change(siteNameInput, { target: { value: "Updated Mail" } });

    expect(
      screen.queryByRole("button", { name: "Layout Variants" }),
    ).toBeNull();

    // Save draft
    fireEvent.click(screen.getByRole("button", { name: "Save Draft" }));

    await waitFor(() => {
      expect(appearanceApi.saveAppearanceDraft).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: "platform",
          domain_id: null,
          theme_id: "builtin-default",
          identity_draft: expect.objectContaining({
            site_name: "Updated Mail",
          }),
        }),
      );
    });
    const saved = vi
      .mocked(appearanceApi.saveAppearanceDraft)
      .mock.calls.at(-1)?.[0];
    expect(saved?.options_draft).not.toHaveProperty("layout");
  });

  it("publishes appearance settings without requiring step-up verification", async () => {
    render(
      <MemoryRouter>
        <CustomizerPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(
        (screen.getByLabelText("Site Name") as HTMLInputElement).value,
      ).toBe("Initial Mail");
    });

    expect(
      screen.queryByRole("button", { name: "User Self-Selection" }),
    ).toBeNull();
    expect(screen.queryByLabelText("Active Theme")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Publish" }));

    await waitFor(() => {
      expect(appearanceApi.publishAppearance).toHaveBeenCalledWith({
        scope: "platform",
        domain_id: null,
        expected_revision: 3,
        step_up_token: undefined,
      });
    });
    expect(screen.queryByTestId("step-up-dialog")).toBeNull();
  });

  it("re-verifies and retries the publish once when the backend requires step-up", async () => {
    const stepUpRequired = Object.assign(new Error("step-up required"), {
      code: "STEP_UP_REQUIRED",
      status: 403,
    });
    vi.mocked(appearanceApi.publishAppearance)
      .mockRejectedValueOnce(stepUpRequired)
      .mockResolvedValueOnce({
        ...makeSettingsResponse().settings,
        revision: 5,
      });

    render(
      <MemoryRouter>
        <CustomizerPage />
      </MemoryRouter>,
    );
    await waitFor(() => {
      expect(
        (screen.getByLabelText("Site Name") as HTMLInputElement).value,
      ).toBe("Initial Mail");
    });

    fireEvent.click(screen.getByRole("button", { name: "Publish" }));
    fireEvent.click(await screen.findByText("Verify Step-Up"));

    await waitFor(() => {
      expect(appearanceApi.publishAppearance).toHaveBeenCalledTimes(2);
    });
    expect(
      vi
        .mocked(appearanceApi.publishAppearance)
        .mock.calls.map(([payload]) => payload.step_up_token),
    ).toEqual([undefined, "stepup-tok-123"]);
    await waitFor(() => {
      expect(screen.queryByTestId("step-up-dialog")).toBeNull();
    });
  });

  it("does not retry the publish when the step-up dialog is dismissed", async () => {
    vi.mocked(appearanceApi.publishAppearance).mockRejectedValueOnce(
      Object.assign(new Error("step-up required"), {
        code: "STEP_UP_REQUIRED",
      }),
    );

    render(
      <MemoryRouter>
        <CustomizerPage />
      </MemoryRouter>,
    );
    await waitFor(() => {
      expect(
        (screen.getByLabelText("Site Name") as HTMLInputElement).value,
      ).toBe("Initial Mail");
    });

    fireEvent.click(screen.getByRole("button", { name: "Publish" }));
    fireEvent.click(await screen.findByText("Dismiss Step-Up"));

    await waitFor(() => {
      expect(screen.queryByTestId("step-up-dialog")).toBeNull();
    });
    expect(appearanceApi.publishAppearance).toHaveBeenCalledTimes(1);
  });

  it("passes fetched tokens to preview frame with builtin-default themeId", async () => {
    const builtinTokens = {
      light: { "--um-ground": "#f4f7fb", "--brand-primary": "#0284c7" },
      dark: { "--um-ground": "#0b111e", "--brand-primary": "#38bdf8" },
    };
    vi.mocked(appearanceApi.getAppearanceSettings).mockResolvedValue({
      ...makeSettingsResponse(),
      tokens: builtinTokens,
    });

    const postMessageSpy = vi.fn();

    render(
      <MemoryRouter initialEntries={["/console/appearance"]}>
        <CustomizerPage />
      </MemoryRouter>,
    );

    const iframe = screen.getByTitle("Appearance Preview") as HTMLIFrameElement;
    Object.defineProperty(iframe, "contentWindow", {
      value: { postMessage: postMessageSpy },
      configurable: true,
    });

    await waitFor(() => {
      expect(postMessageSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          type: "urmail:appearance-preview",
          themeId: "builtin-default",
          tokens: builtinTokens,
        }),
        window.location.origin,
      );
    });
  });

  it("saves dirty draft and publishes with returned revision", async () => {
    render(
      <MemoryRouter>
        <CustomizerPage />
      </MemoryRouter>,
    );

    const siteNameInput = (await screen.findByLabelText(
      "Site Name",
    )) as HTMLInputElement;
    await waitFor(() => {
      expect(siteNameInput.value).toBe("Initial Mail");
    });

    fireEvent.change(siteNameInput, { target: { value: "Dirty Mail" } });
    fireEvent.click(screen.getByRole("button", { name: "Publish" }));

    await waitFor(() => {
      expect(appearanceApi.saveAppearanceDraft).toHaveBeenCalled();
      expect(appearanceApi.publishAppearance).toHaveBeenCalledWith({
        scope: "platform",
        domain_id: null,
        expected_revision: 4,
        step_up_token: undefined,
      });
    });
  });

  it("renders Left Panel and Right Panel as direct siblings inside the lg:flex-row root container", async () => {
    const { container } = render(
      <MemoryRouter>
        <CustomizerPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(
        (screen.getByLabelText("Site Name") as HTMLInputElement).value,
      ).toBe("Initial Mail");
    });

    const rootContainer = container.querySelector(".lg\\:flex-row");
    expect(rootContainer).not.toBeNull();

    const topBar = screen.getByTestId("customizer-sticky-topbar");
    const leftPanel = topBar.parentElement;
    const iframe = screen.getByTitle("Appearance Preview");
    const rightPanel = iframe.parentElement?.parentElement;

    expect(leftPanel).not.toBeNull();
    expect(rightPanel).not.toBeNull();
    expect(leftPanel?.parentElement).toBe(rootContainer);
    expect(rightPanel?.parentElement).toBe(rootContainer);
    expect(leftPanel).not.toBe(rightPanel);
  });

  it("posts preview snapshot to iframe when receiving urmail:appearance-preview-ready from same origin", async () => {
    const postMessageSpy = vi.fn();

    render(
      <MemoryRouter>
        <CustomizerPage />
      </MemoryRouter>,
    );

    const iframe = screen.getByTitle("Appearance Preview") as HTMLIFrameElement;
    Object.defineProperty(iframe, "contentWindow", {
      value: { postMessage: postMessageSpy },
      configurable: true,
    });

    await waitFor(() => {
      expect(
        (screen.getByLabelText("Site Name") as HTMLInputElement).value,
      ).toBe("Initial Mail");
    });

    postMessageSpy.mockClear();

    fireEvent(
      window,
      new MessageEvent("message", {
        origin: window.location.origin,
        data: { type: "urmail:appearance-preview-ready" },
      }),
    );

    await waitFor(() => {
      expect(postMessageSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          type: "urmail:appearance-preview",
        }),
        window.location.origin,
      );
    });
  });
});
