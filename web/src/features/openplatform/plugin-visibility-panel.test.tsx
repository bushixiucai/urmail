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

  it("loads visibility policy and org options and saves domain_ids via PUT /api/v1/plugins/:id/visibility", async () => {
    mocks.request.mockImplementation(
      async (url: string, init?: RequestInit) => {
        if (
          url === "/api/v1/plugins/urmail-ai/visibility" &&
          (!init?.method || init.method === "GET")
        ) {
          return {
            plugin_id: "urmail-ai",
            visibility_mode: "domains",
            domain_ids: [10],
            department_ids: [],
            group_ids: [],
          };
        }
        if (url === "/api/v1/domains?page_size=100") {
          return {
            domains: [
              { id: 10, fqdn: "acme.test" },
              { id: 20, fqdn: "corp.test" },
            ],
          };
        }
        if (url === "/api/v1/org/departments") {
          return { departments: [{ id: 100, name: "Engineering" }] };
        }
        if (url === "/api/v1/org/groups") {
          return { groups: [{ id: 200, name: "All Hands" }] };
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
      expect(
        screen.getByTestId("plugin-visibility-domains-section"),
      ).toBeTruthy();
    });
    expect(
      screen.getByTestId("plugin-visibility-domains-section").textContent,
    ).toContain("acme.test");
    expect(
      screen.getByTestId("plugin-visibility-domains-section").textContent,
    ).toContain("corp.test");

    fireEvent.click(screen.getByTestId("plugin-visibility-domains-option-20"));
    fireEvent.click(screen.getByTestId("plugin-visibility-save-btn"));

    await waitFor(() => {
      expect(mocks.request).toHaveBeenCalledWith(
        "/api/v1/plugins/urmail-ai/visibility",
        {
          method: "PUT",
          body: {
            visibility_mode: "domains",
            domain_ids: [10, 20],
            department_ids: [],
            group_ids: [],
          },
        },
      );
    });
    expect(mocks.toastSuccess).toHaveBeenCalled();
  });
});
