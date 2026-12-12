import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { OrganizationPage } from "./organization-page";

const mocks = vi.hoisted(() => ({
  request: vi.fn(),
  permissions: ["mailboxes:read", "mailboxes:write"] as string[],
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: { defaultValue?: string }) =>
      opts?.defaultValue ?? key,
  }),
}));

vi.mock("@/app/auth-context", () => ({
  useAuth: () => ({
    hasPermission: (p: string) => mocks.permissions.includes(p),
  }),
}));

vi.mock("@/lib/api/client", () => ({
  request: mocks.request,
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    err instanceof Error ? err.message : "error",
}));

vi.mock("@/components/ui/toast", () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}));

function renderOrgPage(initialEntry = "/console/organization") {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[initialEntry]}>
        <OrganizationPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("OrganizationPage", () => {
  beforeEach(() => {
    mocks.permissions = ["mailboxes:read", "mailboxes:write"];
    mocks.request.mockImplementation(
      async (url: string, opts?: { method?: string; body?: unknown }) => {
        if (url.startsWith("/api/v1/mailboxes")) {
          return {
            mailboxes: [
              { id: 101, email: "alice@acme.test", display_name: "Alice" },
              { id: 102, email: "bob@acme.test", display_name: "Bob" },
            ],
          };
        }
        if (
          url === "/api/v1/org/departments" &&
          (!opts?.method || opts.method === "GET")
        ) {
          return {
            departments: [
              {
                id: 1,
                parent_id: null,
                name: "Engineering",
                slug: "engineering",
                sort_order: 1,
                manager_mailbox_id: 101,
                manager_email: "alice@acme.test",
                member_count: 1,
              },
              {
                id: 2,
                parent_id: 1,
                name: "Platform",
                slug: "platform",
                sort_order: 2,
                member_count: 0,
              },
            ],
          };
        }
        if (url === "/api/v1/org/departments/1/members") {
          return {
            members: [
              {
                department_id: 1,
                mailbox_id: 101,
                email: "alice@acme.test",
                display_name: "Alice",
                is_primary: true,
                title: "VP Eng",
              },
            ],
          };
        }
        if (
          url === "/api/v1/org/groups" &&
          (!opts?.method || opts.method === "GET")
        ) {
          return {
            groups: [
              {
                id: 10,
                name: "Core Team",
                slug: "core-team",
                description: "Core maintainers",
                alias_email: "core@acme.test",
                sync_alias: true,
                member_count: 1,
              },
            ],
          };
        }
        if (url === "/api/v1/org/groups/10/members") {
          return {
            members: [
              {
                group_id: 10,
                mailbox_id: 102,
                email: "bob@acme.test",
                display_name: "Bob",
                role: "owner",
              },
            ],
          };
        }
        if (
          url === "/api/v1/org/directory-settings" &&
          (!opts?.method || opts.method === "GET")
        ) {
          return { visibility_policy: "all" };
        }
        return {};
      },
    );
  });

  afterEach(() => {
    cleanup();
    mocks.request.mockReset();
  });

  it("renders department tree, loads members on click, and creates a department", async () => {
    renderOrgPage();

    await waitFor(() => {
      expect(screen.getByText("Engineering")).toBeTruthy();
      expect(screen.getByText("Platform")).toBeTruthy();
    });

    fireEvent.click(screen.getByText("Engineering"));
    await waitFor(() => {
      expect(screen.getByText("Alice")).toBeTruthy();
      expect(screen.getByText("alice@acme.test · VP Eng")).toBeTruthy();
    });
    expect(screen.queryByText(/排序:/)).toBeNull();

    // Removing a member requires confirmation before firing DELETE
    fireEvent.click(screen.getByRole("button", { name: "移除成员" }));
    expect(
      mocks.request.mock.calls.some(
        ([url, opts]) =>
          url === "/api/v1/org/departments/1/members/101" &&
          opts?.method === "DELETE",
      ),
    ).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: "移除" }));
    await waitFor(() => {
      expect(mocks.request).toHaveBeenCalledWith(
        "/api/v1/org/departments/1/members/101",
        expect.objectContaining({ method: "DELETE" }),
      );
    });

    fireEvent.click(screen.getByRole("button", { name: "新建部门" }));
    const nameInput = screen.getByPlaceholderText("例如：研发部");
    fireEvent.change(nameInput, { target: { value: "Design" } });

    fireEvent.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => {
      expect(mocks.request).toHaveBeenCalledWith(
        "/api/v1/org/departments",
        expect.objectContaining({
          method: "POST",
          body: expect.objectContaining({
            name: "Design",
            slug: "design",
          }),
        }),
      );
    });
  });

  it("renders groups tab, creates a group with alias sync, and views group members", async () => {
    renderOrgPage("/console/organization?tab=groups");

    await waitFor(() => {
      expect(screen.getByText("Core Team")).toBeTruthy();
      expect(screen.getByText("core@acme.test")).toBeTruthy();
    });

    fireEvent.click(screen.getByText("Core Team"));
    await waitFor(() => {
      expect(screen.getByText("Bob")).toBeTruthy();
    });

    fireEvent.click(screen.getByRole("button", { name: "新建群组" }));
    fireEvent.change(screen.getByPlaceholderText("例如：产品设计组"), {
      target: { value: "Security" },
    });
    fireEvent.change(screen.getByPlaceholderText("design@example.test"), {
      target: { value: "security@acme.test" },
    });
    fireEvent.click(screen.getByRole("switch", { name: "同步为邮件别名" }));
    fireEvent.click(screen.getByRole("button", { name: "保存" }));

    await waitFor(() => {
      expect(mocks.request).toHaveBeenCalledWith(
        "/api/v1/org/groups",
        expect.objectContaining({
          method: "POST",
          body: expect.objectContaining({
            name: "Security",
            slug: "security",
            alias_email: "security@acme.test",
            sync_alias: true,
          }),
        }),
      );
    });
  });

  it("updates directory visibility policy via /api/v1/org/directory-settings", async () => {
    renderOrgPage("/console/organization?tab=visibility");

    await waitFor(() => {
      expect(screen.getByTestId("visibility-option-all")).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId("visibility-option-domain"));
    fireEvent.click(screen.getByRole("button", { name: "保存" }));

    await waitFor(() => {
      expect(mocks.request).toHaveBeenCalledWith(
        "/api/v1/org/directory-settings",
        expect.objectContaining({
          method: "PUT",
          body: { visibility_policy: "domain" },
        }),
      );
    });
  });

  it("renders ForbiddenState when user lacks mailboxes:read permission", () => {
    mocks.permissions = [];
    renderOrgPage();
    expect(screen.queryByText("组织架构")).toBeNull();
  });
});
