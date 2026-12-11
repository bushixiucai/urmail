import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { useAddressBooks } from "@urmail/sdk";
import { WorkspaceContactsPage } from "./workspace-contacts-page";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (k: string) => k }),
}));

vi.mock("./org-directory-view", () => ({
  OrgDirectoryView: ({ hideHeader }: { hideHeader?: boolean }) => {
    const { addressBooks } = useAddressBooks();
    return (
      <div
        data-testid="mock-org-directory"
        data-hide-header={String(Boolean(hideHeader))}
      >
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
      embedded,
    }: {
      hideBackToMail?: boolean;
      embedded?: boolean;
    }) => (
      <div
        data-testid="mock-personal-contacts"
        data-hide-back={String(Boolean(hideBackToMail))}
        data-embedded={String(Boolean(embedded))}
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

    expect(
      screen.getByRole("heading", { level: 1, name: "workspace.nav.contacts" }),
    ).toBeTruthy();
    const orgDir = screen.getByTestId("mock-org-directory");
    expect(orgDir).toBeTruthy();
    expect(orgDir.getAttribute("data-hide-header")).toBe("true");
    expect(screen.queryByTestId("mock-personal-contacts")).toBeNull();

    fireEvent.click(
      screen.getByRole("tab", { name: "workspace.contacts.tab_personal" }),
    );
    const personal = await screen.findByTestId("mock-personal-contacts");
    expect(personal).toBeTruthy();
    expect(personal.getAttribute("data-hide-back")).toBe("true");
    expect(personal.getAttribute("data-embedded")).toBe("true");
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
});
