import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { cleanup, render } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter } from "react-router-dom";
import * as mailboxApi from "@/features/webmail/mailbox-api";
import { ClientGuidesPage, allGuideKeys } from "./client-guides-page";

// Same mock pattern as the webmail feature tests.
vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (k: string) => k }),
}));
vi.mock("@/components/brand/public-brand", () => ({
  usePublicBrand: () => ({
    slug: "default",
    name: "urMail",
    mail_host: "mail.example.test",
    theme: {},
  }),
}));

const localesRoot = resolve(__dirname, "../../../../internal/i18n/locales");

function loadLocale(file: string): Record<string, string> {
  return JSON.parse(readFileSync(resolve(localesRoot, file), "utf8"));
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe("client guides page", () => {
  it("renders every guide key in both locales consistently", () => {
    const en = loadLocale("en.json");
    const zh = loadLocale("zh-CN.json");
    for (const key of allGuideKeys()) {
      expect(en[key], `en.json missing ${key}`).toBeTruthy();
      expect(zh[key], `zh-CN.json missing ${key}`).toBeTruthy();
      expect(en[key]).not.toEqual(zh[key]);
    }
  });

  it("renders all client sections and server details", () => {
    const view = render(
      <MemoryRouter>
        <ClientGuidesPage />
      </MemoryRouter>,
    );
    expect(view.getByText("page.guides.title")).toBeTruthy();
    for (const key of allGuideKeys()) {
      expect(view.getAllByText(key).length).toBeGreaterThan(0);
    }
    expect(view.getByText("mail.example.test")).toBeTruthy();
    expect(view.getByText("page.guides.ports")).toBeTruthy();
    expect(view.container.querySelector('a[href="/webmail/help"]')).toBeNull();
  });

  it("links authenticated users to App Passwords and Workspace Mail without looping to /webmail/help", () => {
    vi.spyOn(mailboxApi, "hasMailboxSession").mockReturnValue(true);
    const view = render(
      <MemoryRouter>
        <ClientGuidesPage />
      </MemoryRouter>,
    );
    expect(
      view.container.querySelector('a[href="/workspace/settings?tab=account"]'),
    ).toBeTruthy();
    expect(
      view.container.querySelector('a[href="/workspace/mail"]'),
    ).toBeTruthy();
    expect(view.container.querySelector('a[href="/webmail/help"]')).toBeNull();
  });
});
