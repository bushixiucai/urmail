import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { WorkspaceShell } from "./workspace-shell";
import {
  WorkspaceAppsPlaceholder,
  WorkspaceNotesPlaceholder,
  WorkspaceTasksPlaceholder,
} from "./workspace-placeholders";

const authState = {
  isAuthenticated: true,
  isAdmin: false,
  admin: null as null | { is_super_admin: boolean },
  user: { id: 1, email: "member@acme.test", display_name: "Member", locale: "en" },
  logout: vi.fn(),
};

vi.mock("@/app/auth-context", () => ({
  useOptionalAuth: () => authState,
}));

vi.mock("@/components/brand/public-brand", () => ({
  usePublicBrand: () => ({ name: "Acme Workspace", theme: {} }),
  BrandAppearance: () => null,
  safeBrandURL: () => undefined,
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (k: string) => k }),
}));

afterEach(() => {
  cleanup();
  authState.isAdmin = false;
  authState.admin = null;
});

describe("WorkspaceShell", () => {
  it("renders all 6 app switcher rail items and hides Admin Console for regular members", () => {
    render(
      <MemoryRouter initialEntries={["/workspace/mail"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceShell />}>
            <Route path="mail" element={<div>Mail App View</div>} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.getByTestId("workspace-nav-mail").getAttribute("href")).toBe(
      "/workspace/mail",
    );
    expect(
      screen.getByTestId("workspace-nav-calendar").getAttribute("href"),
    ).toBe("/workspace/calendar");
    expect(
      screen.getByTestId("workspace-nav-contacts").getAttribute("href"),
    ).toBe("/workspace/contacts");
    expect(screen.getByTestId("workspace-nav-tasks").getAttribute("href")).toBe(
      "/workspace/tasks",
    );
    expect(screen.getByTestId("workspace-nav-notes").getAttribute("href")).toBe(
      "/workspace/notes",
    );
    expect(screen.getByTestId("workspace-nav-apps").getAttribute("href")).toBe(
      "/workspace/apps",
    );

    expect(screen.queryByTestId("workspace-nav-console")).toBeNull();
    expect(screen.getByTestId("workspace-user-email").textContent).toBe(
      "member@acme.test",
    );
    expect(screen.getByText("Mail App View")).toBeTruthy();
  });

  it("shows Admin Console link when user is an admin", () => {
    authState.isAdmin = true;

    render(
      <MemoryRouter initialEntries={["/workspace/tasks"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceShell />}>
            <Route path="tasks" element={<WorkspaceTasksPlaceholder />} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    const consoleNav = screen.getByTestId("workspace-nav-console");
    expect(consoleNav.getAttribute("href")).toBe("/console");
    expect(screen.getByTestId("workspace-tasks-view")).toBeTruthy();
  });

  it("renders Notes and Apps placeholders with pluginId", () => {
    render(
      <MemoryRouter initialEntries={["/workspace/apps/urmail-ai"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceShell />}>
            <Route path="notes" element={<WorkspaceNotesPlaceholder />} />
            <Route
              path="apps/:pluginId"
              element={<WorkspaceAppsPlaceholder />}
            />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.getByTestId("workspace-apps-view")).toBeTruthy();
    expect(screen.getByText("workspace.apps.plugin_label")).toBeTruthy();
  });
});
