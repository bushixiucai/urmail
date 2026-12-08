import { describe, expect, it } from "vitest";
import { compareSemver } from "./semver";

describe("compareSemver", () => {
  it("compares major, minor, and patch versions", () => {
    expect(compareSemver("1.3.0", "1.1.1")).toBe(1);
    expect(compareSemver("1.1.1", "1.3.0")).toBe(-1);
    expect(compareSemver("2.0.0", "1.9.9")).toBe(1);
    expect(compareSemver("1.2.3", "1.2.3")).toBe(0);
    expect(compareSemver("1.2", "1.2.0")).toBe(0);
  });

  it("handles optional v prefix and whitespace", () => {
    expect(compareSemver("v1.3.0", "1.1.1")).toBe(1);
    expect(compareSemver("V1.2.3", "v1.2.3")).toBe(0);
    expect(compareSemver(" v1.0.0 ", "1.0.1")).toBe(-1);
  });

  it("ignores build metadata per SemVer 2.0.0", () => {
    expect(compareSemver("1.0.0+build.1", "1.0.0+build.2")).toBe(0);
    expect(compareSemver("v1.2.0+20261208", "1.2.0")).toBe(0);
    expect(compareSemver("1.2.0-beta.1+exp.sha", "1.2.0-beta.1")).toBe(0);
  });

  it("orders prerelease versions before release versions", () => {
    expect(compareSemver("1.0.0-alpha", "1.0.0")).toBe(-1);
    expect(compareSemver("1.0.0", "1.0.0-rc.1")).toBe(1);
    expect(compareSemver("1.0.0-1", "1.0.0-alpha")).toBe(-1);
    expect(compareSemver("1.0.0-alpha", "1.0.0-alpha.1")).toBe(-1);
    expect(compareSemver("1.0.0-alpha.1", "1.0.0-alpha.beta")).toBe(-1);
    expect(compareSemver("1.0.0-alpha.beta", "1.0.0-beta")).toBe(-1);
    expect(compareSemver("1.0.0-beta", "1.0.0-beta.2")).toBe(-1);
    expect(compareSemver("1.0.0-beta.2", "1.0.0-beta.11")).toBe(-1);
    expect(compareSemver("1.0.0-beta.11", "1.0.0-rc.1")).toBe(-1);
    expect(compareSemver("1.0.0-rc.1", "1.0.0")).toBe(-1);
  });
});
