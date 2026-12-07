import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { PluginVisibilityPanel } from "./plugin-visibility-panel";

const mocks = vi.hoisted(() => ({
  request: vi.fn(),
  toastSuccess: vi.fn(),
  toastError: vi.fn(),
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: Record<string, unknown>) =>
      (opts?.defaultValue as string | undefined) ?? key,
  }),
}));

vi.mock("@/lib/api/client", () => ({
  request: mocks.request,
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (_err: unknown, fallback: string) => fallback,
}));

vi.mock("@/components/ui/toast", () => ({
  toast: {
    success: mocks.toastSuccess,
    error: mocks.toastError,
  },
}));

describe("PluginVisibilityPanel", () => {
  beforeEach(() => {
    mocks.request.mockReset();
    mocks.toastSuccess.mockReset();
    mocks.toastError.mockReset();
  });

  afterEach(() => {
    cleanup();
  });

  it("loads visibility policy and saves updated targets via PUT /api/v1/plugins/:id/visibility", async () => {
    mocks.request.mockImplementation(
      async (url: string, init?: RequestInit) => {
        if (
          url === "/api/v1/plugins/urmail-ai/visibility" &&
          (!init?.method || init.method === "GET")
        ) {
          return {
            plugin_id: "urmail-ai",
            visibility_mode: "domains",
            target_ids: ["acme.test"],
          };
        }
        if (
          url === "/api/v1/plugins/urmail-ai/visibility" &&
          init?.method === "PUT"
        ) {
          return init.body;
        }
        return {};
      },
    );

    render(
      <PluginVisibilityPanel pluginId="urmail-ai" pluginName="urMail AI" />,
    );

    await waitFor(() => {
      expect(screen.getByTestId("plugin-visibility-target-list")).toBeTruthy();
    });
    expect(
      screen.getByTestId("plugin-visibility-target-list").textContent,
    ).toContain("acme.test");

    const input = screen.getByTestId("plugin-visibility-targets-input");
    fireEvent.change(input, { target: { value: "corp.test" } });
    fireEvent.click(screen.getByTestId("plugin-visibility-add-target-btn"));

    fireEvent.click(screen.getByTestId("plugin-visibility-save-btn"));

    await waitFor(() => {
      expect(mocks.request).toHaveBeenCalledWith(
        "/api/v1/plugins/urmail-ai/visibility",
        {
          method: "PUT",
          body: {
            visibility_mode: "domains",
            target_ids: ["acme.test", "corp.test"],
          },
        },
      );
    });
    expect(mocks.toastSuccess).toHaveBeenCalled();
  });
});
