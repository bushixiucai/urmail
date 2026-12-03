import { describe, it, expect } from "vitest";
import { isWebmailNextEnabled, setWebmailNextEnabled } from "./feature-flag";

describe("Webmail Next Feature Flag", () => {
  it("always enables single-track Vellum v2", () => {
    expect(isWebmailNextEnabled()).toBe(true);
    expect(isWebmailNextEnabled(null)).toBe(true);
    expect(isWebmailNextEnabled({ webmail_version: "legacy" })).toBe(true);
    expect(isWebmailNextEnabled({ webmail_version: "next" })).toBe(true);
    setWebmailNextEnabled(false);
    expect(isWebmailNextEnabled()).toBe(true);
  });
});
