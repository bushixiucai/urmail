import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter } from "react-router-dom";
import { MailboxStandaloneRead } from "./mailbox-standalone-read";
import type { MessageDetail } from "./mailbox-api";

const mockGetMessage = vi.fn();
const mockHasMailboxSession = vi.fn();
const mockUseOptionalAuth = vi.fn();

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (_k: string, fallback?: string) => fallback || _k,
  }),
}));

vi.mock("@/app/auth-context", () => ({
  useOptionalAuth: () => mockUseOptionalAuth(),
}));

vi.mock("./mailbox-api", async () => {
  const actual =
    await vi.importActual<typeof import("./mailbox-api")>("./mailbox-api");
  return {
    ...actual,
    getMessage: (...args: unknown[]) => mockGetMessage(...args),
    hasMailboxSession: () => mockHasMailboxSession(),
  };
});

function makeMessage(overrides: Partial<MessageDetail> = {}): MessageDetail {
  return {
    uid: 38919,
    uid_validity: 42,
    subject: "Newsletter",
    from: [{ name: "Sender", email: "news@example.test" }],
    to: [{ email: "alice@example.test" }],
    date: "2026-12-12T10:00:00Z",
    flags: ["\\Seen"],
    size: 1024,
    html: '<p>Hello</p><img src="/api/v1/mailbox/images/proxy?u=abc&sig=xyz" alt="banner">',
    notes: [],
    attachments: [],
    ...overrides,
  };
}

beforeEach(() => {
  mockHasMailboxSession.mockReturnValue(true);
  mockUseOptionalAuth.mockReturnValue(null);
  mockGetMessage.mockReset();
});

afterEach(() => {
  cleanup();
});

describe("MailboxStandaloneRead", () => {
  it("requests loadImages='auto' on initial load and hides banner when server auto-loaded proxied images", async () => {
    mockGetMessage.mockResolvedValueOnce(makeMessage());

    render(
      <MemoryRouter
        initialEntries={["/workspace/mail/read?folder=b64.SU5CT1g&uid=38919"]}
      >
        <MailboxStandaloneRead />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(mockGetMessage).toHaveBeenCalledWith(
        "b64.SU5CT1g",
        38919,
        expect.objectContaining({ loadImages: "auto" }),
      );
    });

    const iframe = await screen.findByTitle("Newsletter");
    expect(iframe.getAttribute("srcDoc")).toContain(
      "/api/v1/mailbox/images/proxy?u=abc&amp;sig=xyz",
    );
    expect(screen.queryByTestId("remote-images-banner")).toBeNull();
  });

  it("shows remote-images-banner only when blocked and reloads with loadImages=true on click", async () => {
    mockGetMessage
      .mockResolvedValueOnce(
        makeMessage({
          html: "<p>Blocked</p>",
          notes: ["remote_images_blocked"],
        }),
      )
      .mockResolvedValueOnce(
        makeMessage({
          html: '<p>Loaded</p><img src="/api/v1/mailbox/images/proxy?u=abc&sig=xyz">',
          notes: [],
        }),
      );

    render(
      <MemoryRouter
        initialEntries={["/workspace/mail/read?folder=b64.SU5CT1g&uid=38919"]}
      >
        <MailboxStandaloneRead />
      </MemoryRouter>,
    );

    const banner = await screen.findByTestId("remote-images-banner");
    expect(banner).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Load Images" }));

    await waitFor(() => {
      expect(mockGetMessage).toHaveBeenLastCalledWith(
        "b64.SU5CT1g",
        38919,
        expect.objectContaining({ loadImages: true }),
      );
    });

    await waitFor(() => {
      expect(screen.queryByTestId("remote-images-banner")).toBeNull();
    });
  });

  it("starts immediately when unified workspace auth has a mailbox even without localStorage mailbox session", async () => {
    mockHasMailboxSession.mockReturnValue(false);
    mockUseOptionalAuth.mockReturnValue({
      mailbox: { id: 1, address: "alice@example.test" },
    });
    mockGetMessage.mockResolvedValueOnce(makeMessage());

    render(
      <MemoryRouter
        initialEntries={["/workspace/mail/read?folder=b64.SU5CT1g&uid=38919"]}
      >
        <MailboxStandaloneRead />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(mockGetMessage).toHaveBeenCalledTimes(1);
    });
  });
});
