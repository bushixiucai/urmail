import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter } from "react-router-dom";
import { MailboxStandaloneCompose } from "./mailbox-standalone-compose";

const mockNavigate = vi.fn();

vi.mock("react-router-dom", async () => {
  const actual =
    await vi.importActual<typeof import("react-router-dom")>(
      "react-router-dom",
    );
  return {
    ...actual,
    useNavigate: () => mockNavigate,
  };
});

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (_k: string, fallback?: string) => fallback || _k,
  }),
}));

vi.mock("./mailbox-standalone-read", () => ({
  useStandaloneSessionHandover: () => ({
    sessionReady: true,
    handoverTimedOut: false,
  }),
}));

vi.mock("./mailbox-compose-dialog", () => ({
  MailboxComposeDialog: ({
    onOpenChange,
    onSent,
  }: {
    onOpenChange: (open: boolean) => void;
    onSent: () => void;
  }) => (
    <button
      type="button"
      onClick={() => {
        onOpenChange(false);
        onSent();
      }}
    >
      mock-send
    </button>
  ),
  composeFromSavedDraft: vi.fn(),
  draftFromMessage: vi.fn(),
}));

afterEach(() => {
  cleanup();
  mockNavigate.mockReset();
});

describe("MailboxStandaloneCompose", () => {
  it("navigates back at most once when send triggers both onOpenChange(false) and onSent()", async () => {
    const originalHistory = window.history;
    Object.defineProperty(window, "history", {
      value: { ...originalHistory, length: 3 },
      configurable: true,
    });
    const originalOpener = window.opener;
    Object.defineProperty(window, "opener", {
      value: null,
      configurable: true,
    });

    try {
      render(
        <MemoryRouter>
          <MailboxStandaloneCompose />
        </MemoryRouter>,
      );

      const sendBtn = await screen.findByRole("button", { name: "mock-send" });
      fireEvent.click(sendBtn);

      expect(mockNavigate).toHaveBeenCalledTimes(1);
      expect(mockNavigate).toHaveBeenCalledWith(-1);
    } finally {
      Object.defineProperty(window, "history", {
        value: originalHistory,
        configurable: true,
      });
      Object.defineProperty(window, "opener", {
        value: originalOpener,
        configurable: true,
      });
    }
  });
});
