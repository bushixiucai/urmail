import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { defaultHookRegistry } from "@urmail/hooks";
import { useAddressBooks } from "@urmail/sdk";
import { WorkspaceContactsPage } from "./workspace-contacts-page";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (k: string) => k }),
}));

vi.mock("./org-directory-view", () => ({
  OrgDirectoryView: () => {
    const { addressBooks } = useAddressBooks();
    return (
      <div data-testid="mock-org-directory">
        Org View
        <ul data-testid="mock-sources">
          {addressBooks.map((b) => (
            <li key={b.id}>{b.name}</li>
          ))}
        </ul>
      </div>
    );
  },
}));

vi.mock(
  "@/features/webmail-next/components/contacts/webmail-contacts-workspace",
  () => ({
    WebmailContactsWorkspace: ({
      hideBackToMail,
    }: {
      hideBackToMail?: boolean;
    }) => (
      <div
        data-testid="mock-personal-contacts"
        data-hide-back={String(Boolean(hideBackToMail))}
      >
        Personal Contacts
      </div>
    ),
  }),
);

afterEach(() => {
  cleanup();
});

describe("WorkspaceContactsPage", () => {
  it("defaults to org directory tab and switches to personal contacts", async () => {
    render(
      <MemoryRouter initialEntries={["/workspace/contacts"]}>
        <Routes>
          <Route
            path="/workspace/contacts"
            element={<WorkspaceContactsPage />}
          />
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.getByTestId("mock-org-directory")).toBeTruthy();
    expect(screen.queryByTestId("mock-personal-contacts")).toBeNull();

    fireEvent.click(screen.getByTestId("contacts-tab-personal"));
    const personal = await screen.findByTestId("mock-personal-contacts");
    expect(personal).toBeTruthy();
    expect(personal.getAttribute("data-hide-back")).toBe("true");
  });

  it("respects ?tab=personal on initial load", async () => {
    render(
      <MemoryRouter initialEntries={["/workspace/contacts?tab=personal"]}>
        <Routes>
          <Route
            path="/workspace/contacts"
            element={<WorkspaceContactsPage />}
          />
        </Routes>
      </MemoryRouter>,
    );

    expect(await screen.findByTestId("mock-personal-contacts")).toBeTruthy();
    expect(screen.queryByTestId("mock-org-directory")).toBeNull();
  });

  it("re-derives contacts.sources when a filter is registered after mount", async () => {
    render(
      <MemoryRouter initialEntries={["/workspace/contacts"]}>
        <Routes>
          <Route
            path="/workspace/contacts"
            element={<WorkspaceContactsPage />}
          />
        </Routes>
      </MemoryRouter>,
    );
    expect(screen.queryByText("Late Source")).toBeNull();

    let off = () => {};
    await act(async () => {
      off = defaultHookRegistry.addFilter(
        "contacts.sources",
        "plugin:late-contacts",
        (sources: Array<{ id: string; name: string }>) => [
          ...sources,
          { id: "late", name: "Late Source" },
        ],
      );
    });
    expect(await screen.findByText("Late Source")).toBeTruthy();

    await act(async () => {
      off();
    });
    expect(screen.queryByText("Late Source")).toBeNull();
  });
});
