import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useWorkspaceRowBadges, WorkspaceUIActions } from "./ui-actions";

const mocks = vi.hoisted(() => ({
  mailboxRequest: vi.fn(),
  loadTextdomain: vi.fn(),
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: "en", resolvedLanguage: "en" },
  }),
}));

vi.mock("@/features/webmail/mailbox-api", () => ({
  mailboxRequest: mocks.mailboxRequest,
  getMailboxAddress: () => "alice@acme.test",
}));

vi.mock("@urmail/i18n", () => ({
  loadTextdomain: mocks.loadTextdomain,
}));

vi.mock("@/components/ui/toast", () => ({
  toast: Object.assign(vi.fn(), { error: vi.fn(), success: vi.fn() }),
}));

interface ListedAction {
  plugin_id: string;
  id: string;
  point: string;
  label_key: string;
  page?: string;
}

function mockBackend(
  actions: ListedAction[],
  badges: (body: { uids: number[] }) => unknown = () => ({ badges: {} }),
) {
  mocks.mailboxRequest.mockImplementation(
    async (url: string, init?: { body?: { uids: number[] } }) => {
      if (url === "/api/v1/workspace/ui-actions") return { actions };
      if (url.endsWith("/badges")) return badges(init!.body!);
      return undefined;
    },
  );
}

function wrapper() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return function Wrapper({ children }: { children: ReactNode }) {
    return (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    );
  };
}

function badgeCalls() {
  return mocks.mailboxRequest.mock.calls.filter(([url]) =>
    String(url).endsWith("/badges"),
  );
}

beforeEach(() => {
  mocks.mailboxRequest.mockReset();
  mocks.loadTextdomain.mockReset();
  mocks.loadTextdomain.mockResolvedValue({
    "badge.vip": "VIP",
    "action.label": "Sync",
  });
});

afterEach(cleanup);

describe("WorkspaceUIActions display modes", () => {
  const actions: ListedAction[] = [
    {
      plugin_id: "crm",
      id: "card",
      point: "contacts.card",
      label_key: "action.label",
      page: "ui/card.html",
    },
    {
      plugin_id: "crm",
      id: "sync",
      point: "contacts.card",
      label_key: "action.label",
    },
  ];

  it("renders page actions inline as sandboxed panels and keeps page-less actions as buttons", async () => {
    mockBackend(actions);
    const Wrapper = wrapper();
    render(
      <Wrapper>
        <WorkspaceUIActions
          point="contacts.card"
          display="panel"
          context={{ contact_id: "7" }}
        />
      </Wrapper>,
    );
    const iframe = (await screen.findByTestId(
      "workspace-app-iframe-crm",
    )) as HTMLIFrameElement;
    expect(iframe.getAttribute("sandbox")).toBe("allow-scripts allow-forms");
    expect(iframe.getAttribute("src")).toBe("/_plugin-ui/crm/card.html");
    expect(screen.getAllByRole("button")).toHaveLength(1);
  });

  it("keeps page actions as buttons in the default button mode", async () => {
    mockBackend(actions);
    const Wrapper = wrapper();
    render(
      <Wrapper>
        <WorkspaceUIActions point="contacts.card" context={{}} />
      </Wrapper>,
    );
    await waitFor(() => expect(screen.getAllByRole("button")).toHaveLength(2));
    expect(screen.queryByTestId("workspace-app-iframe-crm")).toBeNull();
  });

  it("renders nothing when no app contributes to the slot", async () => {
    mockBackend([]);
    const Wrapper = wrapper();
    const { container } = render(
      <Wrapper>
        <WorkspaceUIActions point="home.widgets" display="panel" context={{}} />
      </Wrapper>,
    );
    await waitFor(() => expect(mocks.mailboxRequest).toHaveBeenCalled());
    expect(container.textContent).toBe("");
  });
});

describe("useWorkspaceRowBadges", () => {
  const badgeAction: ListedAction = {
    plugin_id: "crm",
    id: "vip",
    point: "mail.message.row.badge",
    label_key: "badge.vip",
  };

  function Harness({ uids }: { uids: number[] }) {
    const badges = useWorkspaceRowBadges({
      folder: "INBOX",
      uidValidity: 9,
      uids,
    });
    return (
      <ul>
        {[...badges.entries()].map(([uid, list]) => (
          <li key={uid} data-testid={`badge-${uid}`}>
            {list.map((b) => `${b.label}:${b.tone}`).join(",")}
          </li>
        ))}
      </ul>
    );
  }

  it("makes ONE batch call per page and resolves labels from the app's textdomain", async () => {
    mockBackend([badgeAction], () => ({
      badges: {
        "5": { label_key: "badge.vip", tone: "danger" },
        "6": { label_key: "badge.vip", tone: "weird" },
        "7": { label_key: "unknown.key", tone: "info" },
      },
    }));
    const Wrapper = wrapper();
    render(
      <Wrapper>
        <Harness uids={[7, 6, 5, 5]} />
      </Wrapper>,
    );
    expect((await screen.findByTestId("badge-5")).textContent).toBe(
      "VIP:danger",
    );
    // Unknown tones degrade to neutral; unresolved label keys are dropped.
    expect(screen.getByTestId("badge-6").textContent).toBe("VIP:neutral");
    expect(screen.queryByTestId("badge-7")).toBeNull();
    const calls = badgeCalls();
    expect(calls).toHaveLength(1);
    expect(calls[0][0]).toBe("/api/v1/workspace/ui-actions/crm/vip/badges");
    expect(calls[0][1].body).toEqual({
      folder: "INBOX",
      uid_validity: 9,
      uids: [5, 6, 7],
    });
  });

  it("caps the batch at 100 UIDs", async () => {
    mockBackend([badgeAction]);
    const Wrapper = wrapper();
    const uids = Array.from({ length: 250 }, (_, i) => i + 1);
    render(
      <Wrapper>
        <Harness uids={uids} />
      </Wrapper>,
    );
    await waitFor(() => expect(badgeCalls()).toHaveLength(1));
    expect(badgeCalls()[0][1].body.uids).toHaveLength(100);
  });

  it("does not call again for the same page on re-render (cache)", async () => {
    mockBackend([badgeAction]);
    const Wrapper = wrapper();
    const { rerender } = render(
      <Wrapper>
        <Harness uids={[1, 2]} />
      </Wrapper>,
    );
    await waitFor(() => expect(badgeCalls()).toHaveLength(1));
    rerender(
      <Wrapper>
        <Harness uids={[2, 1]} />
      </Wrapper>,
    );
    await new Promise((r) => setTimeout(r, 30));
    expect(badgeCalls()).toHaveLength(1);
  });

  it("ignores page actions and failed or throttled lookups", async () => {
    mocks.mailboxRequest.mockImplementation(async (url: string) => {
      if (url === "/api/v1/workspace/ui-actions") {
        return {
          actions: [
            badgeAction,
            { ...badgeAction, id: "panel", page: "ui/x.html" },
          ],
        };
      }
      throw Object.assign(new Error("budget"), { status: 429 });
    });
    const Wrapper = wrapper();
    const { container } = render(
      <Wrapper>
        <Harness uids={[1]} />
      </Wrapper>,
    );
    await waitFor(() => expect(badgeCalls()).toHaveLength(1));
    expect(container.querySelectorAll("li")).toHaveLength(0);
  });

  it("makes no request without a folder or UIDs", async () => {
    mockBackend([badgeAction]);
    const Wrapper = wrapper();
    render(
      <Wrapper>
        <Harness uids={[]} />
      </Wrapper>,
    );
    await waitFor(() => expect(mocks.mailboxRequest).toHaveBeenCalled());
    await new Promise((r) => setTimeout(r, 30));
    expect(badgeCalls()).toHaveLength(0);
  });
});
