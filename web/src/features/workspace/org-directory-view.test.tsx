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
import { OrgDirectoryView } from "./org-directory-view";

const mocks = vi.hoisted(() => ({
  mailboxRequest: vi.fn(),
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: { defaultValue?: string }) =>
      opts?.defaultValue ?? key,
  }),
}));

vi.mock("@/features/webmail/mailbox-api", () => ({
  mailboxRequest: mocks.mailboxRequest,
  // Read by the `directory.person.card` plugin slot; no session → no plugin UI.
  getMailboxAddress: () => null,
}));

function renderDirectory() {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <OrgDirectoryView />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("OrgDirectoryView", () => {
  beforeEach(() => {
    mocks.mailboxRequest.mockImplementation(async (url: string) => {
      if (url === "/api/v1/mailbox/directory/tree") {
        return {
          departments: [
            {
              id: 1,
              parent_id: null,
              name: "Engineering",
              slug: "engineering",
              sort_order: 1,
              member_count: 2,
              children: [
                {
                  id: 2,
                  parent_id: 1,
                  name: "Platform",
                  slug: "platform",
                  sort_order: 1,
                  member_count: 1,
                },
              ],
            },
          ],
        };
      }
      if (url === "/api/v1/mailbox/directory/groups") {
        return {
          groups: [
            {
              id: 10,
              name: "Core Team",
              slug: "core-team",
              member_count: 1,
            },
          ],
        };
      }
      if (url.startsWith("/api/v1/mailbox/directory/members")) {
        return {
          members: [
            {
              mailbox_id: 101,
              email: "alice@acme.test",
              display_name: "Alice Chen",
              title: "Staff Engineer",
              department_id: 2,
              department_name: "Platform",
              group_ids: [10],
            },
            {
              mailbox_id: 102,
              address: "bob@acme.test",
              display_name: "Bob Li",
              title: "Product Manager",
              department_id: 1,
              department_name: "Engineering",
              group_ids: [],
            },
          ],
        };
      }
      return {};
    });
  });

  afterEach(() => {
    cleanup();
    mocks.mailboxRequest.mockReset();
  });

  it("renders department tree, group filter, and colleague cards with Send Mail and Assign Task links", async () => {
    renderDirectory();

    await waitFor(() => {
      expect(screen.getByTestId("directory-dept-1")).toBeTruthy();
      expect(screen.getByTestId("directory-dept-2")).toBeTruthy();
      expect(screen.getByTestId("directory-group-10")).toBeTruthy();
      expect(screen.getByText("Alice Chen")).toBeTruthy();
      expect(screen.getByText("Bob Li")).toBeTruthy();
    });

    const aliceCard = screen.getByTestId("colleague-card-101");
    const mailLink = aliceCard.querySelector(
      'a[href="/workspace/mail/compose?to=alice%40acme.test"]',
    );
    const taskLink = aliceCard.querySelector(
      'a[href="/workspace/tasks?new=1&assignee=alice%40acme.test"]',
    );
    expect(mailLink).toBeTruthy();
    expect(taskLink).toBeTruthy();

    const bobCard = screen.getByTestId("colleague-card-102");
    expect(
      bobCard.querySelector(
        'a[href="/workspace/mail/compose?to=bob%40acme.test"]',
      ),
    ).toBeTruthy();
    expect(
      bobCard.querySelector(
        'a[href="/workspace/tasks?new=1&assignee=bob%40acme.test"]',
      ),
    ).toBeTruthy();
  });

  it("filters colleagues by search query, department, and group", async () => {
    renderDirectory();

    await waitFor(() => {
      expect(screen.getByText("Alice Chen")).toBeTruthy();
      expect(screen.getByText("Bob Li")).toBeTruthy();
    });

    // Search filter
    const searchInput =
      screen.getByPlaceholderText("搜索姓名、邮箱、职位或部门...");
    fireEvent.change(searchInput, { target: { value: "Staff" } });
    await waitFor(() => {
      expect(screen.getByText("Alice Chen")).toBeTruthy();
      expect(screen.queryByText("Bob Li")).toBeNull();
    });

    fireEvent.change(searchInput, { target: { value: "" } });
    await waitFor(() => {
      expect(screen.getByText("Bob Li")).toBeTruthy();
    });

    // Department filter
    fireEvent.click(screen.getByTestId("directory-dept-2"));
    await waitFor(() => {
      expect(mocks.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/mailbox/directory/members?department_id=2",
        expect.anything(),
      );
      expect(screen.getByText("Alice Chen")).toBeTruthy();
      expect(screen.queryByText("Bob Li")).toBeNull();
    });

    // Group filter
    fireEvent.click(screen.getByTestId("directory-group-10"));
    await waitFor(() => {
      expect(mocks.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/mailbox/directory/members?group_id=10",
        expect.anything(),
      );
      expect(screen.getByText("Alice Chen")).toBeTruthy();
      expect(screen.queryByText("Bob Li")).toBeNull();
    });
  });

  it("hides header when hideHeader is true and lets users clear deep-linked member filter", async () => {
    const onClear = vi.fn();
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter>
          <OrgDirectoryView
            initialMemberId={101}
            hideHeader
            onClearMemberFilter={onClear}
          />
        </MemoryRouter>
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("colleague-card-101")).toBeTruthy();
    });
    expect(screen.queryByRole("heading", { level: 1 })).toBeNull();
    expect(screen.queryByTestId("colleague-card-102")).toBeNull();
    expect(screen.getByTestId("directory-member-filter-chip")).toBeTruthy();

    fireEvent.click(screen.getByTestId("directory-member-filter-clear"));
    expect(onClear).toHaveBeenCalledTimes(1);
    await waitFor(() => {
      expect(screen.getByTestId("colleague-card-102")).toBeTruthy();
    });
  });
});
