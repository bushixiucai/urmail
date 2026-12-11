import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { MailboxAIPanel } from "./mailbox-ai-panel";
const state = vi.hoisted(() => ({ request: vi.fn(), safeMode: false }));
vi.mock("./mailbox-api", async (original) => ({
  ...(await original<typeof import("./mailbox-api")>()),
  mailboxRequest: state.request,
}));
vi.mock("@/features/workspace/workspace-theme-context", () => ({
  useWorkspaceTheme: () => ({ safeMode: { active: state.safeMode } }),
}));
vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (s: string) => s,
    i18n: { resolvedLanguage: "en" },
  }),
}));
vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => String,
}));
afterEach(() => {
  state.safeMode = false;
  cleanup();
  vi.clearAllMocks();
});
async function expand() {
  const details = (await screen.findByText("workspace.ai.title")).closest(
    "details",
  )!;
  details.open = true;
  fireEvent(details, new Event("toggle"));
}
it("reads and deletes an existing default without submitting a task", async () => {
  let deleted = false;
  state.request.mockImplementation(
    async (path: string, opts?: { method?: string }) => {
      if (path.endsWith("/tasks"))
        return {
          tasks: [
            {
              task: "summary@1",
              app: "app",
              delegated: true,
              cloud_consent: false,
            },
          ],
        };
      if (path.endsWith("/summaries"))
        return {
          summaries: deleted
            ? []
            : [
                {
                  operation_id: "op",
                  result: { bullets: ["Already saved"] },
                  is_default: true,
                },
              ],
        };
      if (path.endsWith("/summaries/op") && opts?.method === "DELETE") {
        deleted = true;
        return;
      }
      throw new Error("unexpected request " + path);
    },
  );
  render(
    <MailboxAIPanel message={{ folder: "INBOX", uid: 4, uid_validity: 7 }} />,
  );
  await expand();
  await screen.findByText("Already saved");
  fireEvent.click(screen.getByText("workspace.ai.delete"));
  await waitFor(() => expect(screen.queryByText("Already saved")).toBeNull());
  expect(deleted).toBe(true);
  expect(
    state.request.mock.calls.some(([path]) => String(path).includes("/tasks/")),
  ).toBe(false);
});
it("requires explicit adoption and protects edits made after requesting a suggestion", async () => {
  const apply = vi.fn();
  state.request.mockImplementation(async (path: string) => {
    if (path.endsWith("/tasks"))
      return {
        tasks: [
          {
            task: "improve@1",
            app: "app",
            delegated: true,
            cloud_consent: true,
          },
        ],
      };
    if (path.endsWith("/tasks/improve@1"))
      return {
        status: "completed",
        result: { revised_text: "Reviewed suggestion" },
      };
    throw new Error("unexpected request " + path);
  });
  const view = render(<MailboxAIPanel draft="First draft" onAdopt={apply} />);
  await expand();
  fireEvent.click(await screen.findByText("workspace.ai.run"));
  await screen.findByText("Reviewed suggestion");
  expect(apply).not.toHaveBeenCalled();
  view.rerender(<MailboxAIPanel draft="Newer edit" onAdopt={apply} />);
  const adopt = screen.getByRole("button", {
    name: "workspace.ai.adopt",
  }) as HTMLButtonElement;
  expect(adopt.disabled).toBe(true);
  view.rerender(<MailboxAIPanel draft="First draft" onAdopt={apply} />);
  fireEvent.click(adopt);
  expect(apply).toHaveBeenCalledWith("Reviewed suggestion", undefined);
});
it("skips task fetches and hides generation buttons in safe mode while keeping saved summaries manageable", async () => {
  state.safeMode = true;
  let deleted = false;
  state.request.mockImplementation(
    async (path: string, opts?: { method?: string }) => {
      if (path.endsWith("/summaries"))
        return {
          summaries: deleted
            ? []
            : [
                {
                  operation_id: "op-safe",
                  result: { bullets: ["Saved in safe mode"] },
                  is_default: true,
                },
              ],
        };
      if (path.endsWith("/summaries/op-safe") && opts?.method === "DELETE") {
        deleted = true;
        return;
      }
      throw new Error("unexpected request " + path);
    },
  );
  render(
    <MailboxAIPanel message={{ folder: "INBOX", uid: 9, uid_validity: 3 }} />,
  );
  await expand();
  await screen.findByText("Saved in safe mode");
  expect(screen.queryByText("workspace.ai.run")).toBeNull();
  expect(screen.queryByText("workspace.ai.regenerate")).toBeNull();
  expect(
    state.request.mock.calls.some(([path]) => String(path).endsWith("/tasks")),
  ).toBe(false);
  fireEvent.click(screen.getByText("workspace.ai.delete"));
  await waitFor(() =>
    expect(screen.queryByText("Saved in safe mode")).toBeNull(),
  );
  expect(deleted).toBe(true);
});

it("renders nothing in reading mode when no AI tasks or saved summaries exist", async () => {
  state.request.mockImplementation(async (path: string) => {
    if (path.endsWith("/tasks")) return { tasks: [] };
    if (path.endsWith("/summaries")) return { summaries: [] };
    throw new Error("unexpected request " + path);
  });
  const { container } = render(
    <MailboxAIPanel message={{ folder: "INBOX", uid: 12, uid_validity: 5 }} />,
  );
  await waitFor(() => expect(container.firstChild).toBeNull());
});
