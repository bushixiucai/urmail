import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { AliasListPage } from "./alias-list-page";
import { request } from "@/lib/api/client";

vi.mock("@/lib/api/client", () => ({ request: vi.fn() }));
vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}));
afterEach(() => {
  cleanup();
  vi.resetAllMocks();
});
it("clears inherited sender grants on a recipient edit and accepts only an explicitly reviewed sender list", async () => {
  const alias = {
    id: 4,
    domain_id: 3,
    domain_fqdn: "urmail.test",
    local_part: "staff",
    target: "alice@urmail.test",
    kind: "alias",
    active: true,
    sender_logins: ["alice@urmail.test"],
  };
  vi.mocked(request).mockImplementation(async (path, options) => {
    if (options?.method === "PATCH") return {};
    return path.startsWith("/api/v1/domains")
      ? { domains: [{ id: 3, fqdn: "urmail.test" }] }
      : { aliases: [alias] };
  });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <AliasListPage />
    </QueryClientProvider>,
  );
  fireEvent.click(await screen.findByRole("button", { name: "action.edit" }));
  const editSender = screen
    .getAllByLabelText("page.aliases.field_sender_logins")
    .at(-1)!;
  expect(editSender).toHaveProperty("value", "alice@urmail.test");
  fireEvent.change(
    screen.getByRole("textbox", { name: "page.aliases.field_target" }),
    { target: { value: "bob@urmail.test" } },
  );
  expect(editSender).toHaveProperty("value", "");
  expect(screen.getByRole("status").textContent).toBe(
    "page.aliases.sender_grants_revoked_on_edit",
  );
  fireEvent.change(editSender, {
    target: { value: "BOB@urmail.test; bob@urmail.test" },
  });
  fireEvent.click(screen.getByRole("button", { name: "action.save" }));
  await waitFor(() =>
    expect(request).toHaveBeenCalledWith(
      "/api/v1/aliases/4",
      expect.objectContaining({
        method: "PATCH",
        body: expect.objectContaining({ sender_logins: ["bob@urmail.test"] }),
      }),
    ),
  );
  await waitFor(() =>
    expect(
      screen.queryByRole("textbox", { name: "page.aliases.field_target" }),
    ).toBeNull(),
  );
  fireEvent.click(
    await screen.findByRole("button", { name: "page.aliases.add" }),
  );
  fireEvent.click(
    screen.getByRole("checkbox", { name: "page.aliases.catchall" }),
  );
  expect(
    screen.getByLabelText("page.aliases.field_sender_logins"),
  ).toHaveProperty("disabled", true);
});
