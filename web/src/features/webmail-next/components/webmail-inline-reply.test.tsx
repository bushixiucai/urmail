import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { WebmailInlineReply } from "./webmail-inline-reply";

const mocks = vi.hoisted(() => ({
  saveDraft: vi.fn(),
  openStandaloneCompose: vi.fn(),
  sendMail: vi.fn(),
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}));

vi.mock("./webmail-editor-tiptap", () => ({
  WebmailEditorTiptap: ({
    onChange,
  }: {
    onChange?: (html: string, text: string) => void;
  }) => (
    <textarea
      data-testid="mock-editor"
      onChange={(e) => onChange?.(`<p>${e.target.value}</p>`, e.target.value)}
    />
  ),
}));

vi.mock("@/features/webmail/mailbox-standalone-compose", () => ({
  openStandaloneCompose: (...args: unknown[]) =>
    mocks.openStandaloneCompose(...args),
}));

vi.mock("@/features/webmail/mailbox-api", async (original) => ({
  ...(await original<typeof import("@/features/webmail/mailbox-api")>()),
  hasMailboxSession: () => true,
  listMailboxIdentities: async () => [],
  listMailboxSnippets: async () => [],
  getMailboxSettings: async () => ({}),
  saveDraft: (...args: unknown[]) => mocks.saveDraft(...args),
  sendMail: (...args: unknown[]) => mocks.sendMail(...args),
}));

beforeEach(() => {
  vi.clearAllMocks();
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

it("pop-out window reuses openStandaloneCompose with body and draft ref", async () => {
  render(
    <WebmailInlineReply
      initialTo={["alice@example.test"]}
      initialSubject="Re: Hello"
      initialText="Draft body"
      undoDelaySeconds={0}
      onSent={vi.fn()}
      onDiscard={vi.fn()}
      onPopOutDock={vi.fn()}
    />,
  );

  fireEvent.click(screen.getByTitle("webmail_next.popout_window"));
  expect(mocks.openStandaloneCompose).toHaveBeenCalledWith({
    to: "alice@example.test",
    subject: "Re: Hello",
    body: "Draft body",
    folder: undefined,
    uid: undefined,
  });
});

it("serializes autosave and persistDraft so send reuses the saved draft uid", async () => {
  vi.useFakeTimers();
  let resolveFirstSave!: (val: {
    saved: boolean;
    uid: number;
    uid_validity: number;
    name_enc: string;
  }) => void;
  mocks.saveDraft
    .mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveFirstSave = resolve;
        }),
    )
    .mockResolvedValueOnce({
      saved: true,
      uid: 42,
      uid_validity: 99,
      name_enc: "Drafts",
    });

  render(
    <WebmailInlineReply
      initialTo={["bob@example.test"]}
      initialSubject="Re: Sync"
      undoDelaySeconds={0}
      onSent={vi.fn()}
      onDiscard={vi.fn()}
      onPopOutDock={vi.fn()}
    />,
  );

  fireEvent.change(screen.getByTestId("mock-editor"), {
    target: { value: "Updated body" },
  });

  await act(async () => {
    vi.advanceTimersByTime(2000);
  });
  expect(mocks.saveDraft).toHaveBeenCalledTimes(1);

  // Trigger send while autosave is still in flight; persistDraft must wait.
  fireEvent.click(screen.getByTestId("inline-reply-send-button"));
  expect(mocks.saveDraft).toHaveBeenCalledTimes(1);

  await act(async () => {
    resolveFirstSave({
      saved: true,
      uid: 42,
      uid_validity: 99,
      name_enc: "Drafts",
    });
  });

  expect(mocks.saveDraft).toHaveBeenCalledTimes(2);
  expect(mocks.saveDraft.mock.calls[1][0]).toMatchObject({
    uid: 42,
    uid_validity: 99,
  });
});
