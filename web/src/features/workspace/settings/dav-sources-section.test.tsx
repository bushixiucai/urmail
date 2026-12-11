import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { DAVSourcesSection } from "./dav-sources-section";

const state = vi.hoisted(() => ({ request: vi.fn(), safeMode: false }));
vi.mock("@/features/webmail/mailbox-api", () => ({
  getMailboxAddress: () => "member@example.test",
  mailboxRequest: state.request,
}));
vi.mock("../workspace-theme-context", () => ({
  useWorkspaceTheme: () => ({ safeMode: { active: state.safeMode } }),
}));
vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: { language: "en" } }),
}));
afterEach(() => {
  cleanup();
  state.request.mockReset();
  state.safeMode = false;
});

function renderSettings() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  state.request.mockImplementation((url: string) =>
    Promise.resolve(
      url.endsWith("/providers")
        ? {
            providers: [
              {
                plugin_id: "dav-fixture",
                id: "people",
                name: "Directory",
                kind: "contacts",
              },
            ],
          }
        : { sources: [] },
    ),
  );
  render(
    <QueryClientProvider client={client}>
      <DAVSourcesSection />
    </QueryClientProvider>,
  );
}

it("binds a selected source without forwarding DAV credentials", async () => {
  renderSettings();
  const providerOption = await screen.findByRole("option", {
    name: /Directory/,
  });
  expect(providerOption.textContent).not.toContain("people");
  expect(screen.getByTestId("dav-sources-empty")).toBeTruthy();
  fireEvent.change(screen.getByLabelText("workspace.dav.password"), {
    target: { value: "never-forward" },
  });
  fireEvent.change(screen.getByRole("combobox"), {
    target: { value: "provider:contacts/dav-fixture/people" },
  });
  expect(screen.queryByLabelText("workspace.dav.password")).toBeNull();
  fireEvent.change(screen.getByLabelText("workspace.dav.name"), {
    target: { value: "Partners" },
  });
  fireEvent.click(screen.getByRole("button", { name: "workspace.dav.bind" }));
  await waitFor(() =>
    expect(state.request).toHaveBeenCalledWith(
      "/api/v1/workspace/dav-sources",
      {
        method: "POST",
        body: {
          kind: "contacts",
          name: "Partners",
          plugin_id: "dav-fixture",
          provider_id: "people",
        },
      },
    ),
  );
});

it("keeps native DAV binding available in safe mode", async () => {
  state.safeMode = true;
  renderSettings();
  await waitFor(() => expect(state.request).toHaveBeenCalled());
  expect(screen.getByLabelText("workspace.dav.endpoint")).toBeTruthy();
  expect(
    state.request.mock.calls.some(([url]) => url.endsWith("/providers")),
  ).toBe(false);
});
