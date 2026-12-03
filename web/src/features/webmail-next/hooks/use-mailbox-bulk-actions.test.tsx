import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import {
  applyMailboxSelection,
  prepareMailboxSelection,
} from "@/features/webmail/mailbox-api";
import { useMailboxBulkActions } from "./use-mailbox-bulk-actions";

vi.mock("@/features/webmail/mailbox-api", () => ({
  applyMailboxSelection: vi.fn(),
  prepareMailboxSelection: vi.fn(),
}));
vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, params: Record<string, unknown> = {}) =>
      key + (params.scope ? ` ${params.scope} ${params.count}` : ""),
  }),
}));
const seenByWorkbench = vi.fn();
const refreshed = vi.fn();
const ref = { folder_enc: "Trash", uid_validity: 9, uid: 42 };
const snapshot = {
  token: "preview",
  count: 2,
  trash_count: 2,
  contains_probe: true,
};
const page = {
  token: "next",
  applied: 1,
  failed: 0,
  uncertain: 0,
  remaining: 1,
  results: [],
};
afterEach(() => {
  cleanup();
  vi.resetAllMocks();
});
function Fixture() {
  const operations = useMailboxBulkActions({
    archive: "Archive",
    probe: ref,
    onApplied: seenByWorkbench,
    onSettled: refreshed,
  });
  return (
    <>
      <button
        onClick={() =>
          void operations.execute("expunge", {
            folder: "Trash",
            label: "Wastebasket",
          })
        }
      >
        Empty
      </button>
      <button
        onClick={() =>
          void operations.execute("read", {
            folder: "Archive",
            label: "Archive",
          })
        }
      >
        All read
      </button>
      <button
        onClick={() =>
          void operations.execute("trash", {
            refs: [ref],
            label: "Saved search",
          })
        }
      >
        Remove
      </button>
      {operations.feedback}
    </>
  );
}
it("previews and confirms the specific folder, advances rotating tokens and clears the removed reading target only on completion", async () => {
  vi.mocked(prepareMailboxSelection).mockResolvedValue(snapshot);
  vi.mocked(applyMailboxSelection)
    .mockResolvedValueOnce(page)
    .mockResolvedValueOnce({ ...page, token: "done", remaining: 0 });
  render(<Fixture />);
  fireEvent.click(screen.getByText("Empty"));
  const dialog = await screen.findByRole("dialog");
  expect(prepareMailboxSelection).toHaveBeenCalledWith({
    folder: "Trash",
    empty_trash: true,
    probe: ref,
    q: undefined,
  });
  expect(dialog.textContent).toContain("Wastebasket 2");
  expect(applyMailboxSelection).not.toHaveBeenCalled();
  fireEvent.click(
    within(dialog).getByRole("button", {
      name: "webmail_next.permanent_delete_confirm",
    }),
  );
  await waitFor(() => expect(refreshed).toHaveBeenCalledTimes(1));
  expect(applyMailboxSelection).toHaveBeenNthCalledWith(
    1,
    "preview",
    "expunge",
    { folder: "Trash", to: undefined },
  );
  expect(applyMailboxSelection).toHaveBeenNthCalledWith(2, "next", "expunge", {
    folder: "Trash",
    to: undefined,
  });
  expect(seenByWorkbench).toHaveBeenCalledWith("expunge", [ref]);
});
it("cancelling folder mark-all leaves unloaded and loaded messages untouched", async () => {
  vi.mocked(prepareMailboxSelection).mockResolvedValue(snapshot);
  render(<Fixture />);
  fireEvent.click(screen.getByText("All read"));
  expect(await screen.findByRole("dialog")).toBeTruthy();
  expect(prepareMailboxSelection).toHaveBeenCalledWith({
    folder: "Archive",
    probe: ref,
    q: "is:unseen",
  });
  fireEvent.click(screen.getByRole("button", { name: "action.cancel" }));
  expect(applyMailboxSelection).not.toHaveBeenCalled();
});
it("keeps permanent and recoverable deletion separate in a mixed selection", async () => {
  vi.mocked(prepareMailboxSelection).mockResolvedValue({
    ...snapshot,
    trash_count: 1,
  });
  render(<Fixture />);
  fireEvent.click(screen.getByText("Remove"));
  expect(await screen.findByText("webmail_next.bulk_mixed_trash")).toBeTruthy();
  expect(applyMailboxSelection).not.toHaveBeenCalled();
});
