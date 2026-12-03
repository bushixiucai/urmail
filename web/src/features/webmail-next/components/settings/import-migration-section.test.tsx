import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, expect, it, vi } from "vitest";
import { ImportMigrationSection } from "./import-migration-section";
import * as api from "@/features/webmail/mailbox-people-api";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}));
vi.mock("@/features/webmail/mailbox-people-api", () => ({
  peopleImportHistory: vi.fn(async () => ({ imports: [] })),
  previewPeopleImport: vi.fn(),
  commitPeopleImport: vi.fn(),
  downloadPeopleFile: vi.fn(),
}));
afterEach(cleanup);

it("submits the reviewed file and digest and invalidates the preview after a mode change", async () => {
  const preview = {
    digest: "digest-one",
    valid: 1,
    added: 1,
    skipped: 0,
    errors: [],
    committed: false,
  };
  vi.mocked(api.previewPeopleImport).mockResolvedValue(preview);
  vi.mocked(api.commitPeopleImport).mockResolvedValue({
    ...preview,
    committed: true,
  });
  const { container } = render(<ImportMigrationSection />);
  const commit = screen.getByText(
    "settings.import.commit_btn",
  ) as HTMLButtonElement;
  const showPreview = screen.getByText(
    "settings.import.preview_btn",
  ) as HTMLButtonElement;
  const file = new File(["contacts"], "contacts.csv");
  Object.defineProperty(file, "text", { value: async () => "contacts" });
  fireEvent.change(container.querySelector("input[type=file]")!, {
    target: { files: [file] },
  });
  await waitFor(() => expect(showPreview.disabled).toBe(false));
  expect(commit.disabled).toBe(true);
  fireEvent.click(showPreview);
  await waitFor(() => expect(commit.disabled).toBe(false));
  fireEvent.change(screen.getAllByRole("combobox")[1], {
    target: { value: "keep_both" },
  });
  expect(commit.disabled).toBe(true);
  fireEvent.click(showPreview);
  await waitFor(() => expect(commit.disabled).toBe(false));
  fireEvent.click(commit);
  await waitFor(() =>
    expect(api.commitPeopleImport).toHaveBeenCalledWith(
      {
        kind: "contacts",
        format: "csv",
        content: "contacts",
        mode: "keep_both",
        digest: preview.digest,
      },
      "import-csv-digest-one",
    ),
  );
  expect(commit.disabled).toBe(true);
});

it("invalidates people and calendar React Query caches after commit", async () => {
  const preview = {
    digest: "digest-two",
    valid: 2,
    added: 2,
    skipped: 0,
    errors: [],
    committed: false,
  };
  vi.mocked(api.previewPeopleImport).mockResolvedValue(preview);
  vi.mocked(api.commitPeopleImport).mockResolvedValue({
    ...preview,
    committed: true,
  });

  const client = new QueryClient();
  const invalidateSpy = vi.spyOn(client, "invalidateQueries");
  const { container } = render(
    <QueryClientProvider client={client}>
      <ImportMigrationSection />
    </QueryClientProvider>,
  );

  const file = new File(["BEGIN:VCARD"], "contacts.vcf");
  Object.defineProperty(file, "text", { value: async () => "BEGIN:VCARD" });
  fireEvent.change(container.querySelector("input[type=file]")!, {
    target: { files: [file] },
  });

  const showPreview = screen.getByText(
    "settings.import.preview_btn",
  ) as HTMLButtonElement;
  await waitFor(() => expect(showPreview.disabled).toBe(false));
  fireEvent.click(showPreview);

  const commit = screen.getByText(
    "settings.import.commit_btn",
  ) as HTMLButtonElement;
  await waitFor(() => expect(commit.disabled).toBe(false));
  fireEvent.click(commit);

  await waitFor(() => {
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: ["people-contacts"],
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: ["people-groups"],
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: ["people-events"],
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: ["people-calendars"],
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: ["contact-duplicates"],
    });
  });
});
