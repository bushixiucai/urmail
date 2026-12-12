import { beforeEach, describe, expect, it, vi } from "vitest";

const h = vi.hoisted(() => ({
  request: vi.fn(),
  mailboxRequest: vi.fn(),
}));

vi.mock("@/lib/api/client", () => ({ request: h.request }));
vi.mock("@/features/webmail/mailbox-api", () => ({
  mailboxRequest: h.mailboxRequest,
}));

import {
  approveDeclarativeApp,
  declarativePaths,
  disableDeclarativeApp,
  enableDeclarativeApp,
  exportDeclarativeApp,
  getDeclarativeApp,
  importDeclarativeApp,
  listDeclarativeApps,
  listDeclarativeVersions,
  parseManifestDocument,
  previewDeclarativeApp,
  rollbackDeclarativeApp,
  uninstallDeclarativeApp,
} from "./api";

// These assertions mirror internal/services/gateway/declarative_admin.go (and
// its PG test). Changing a route, body field or header here without changing
// the backend (or vice versa) is exactly the drift this file guards against.
const BASE = "/api/open/v1/declarative-apps";
const STEP_UP = { headers: { "X-UrMail-Step-Up": "tok" } };

describe("declarative admin API contract", () => {
  beforeEach(() => {
    h.request.mockReset();
    h.mailboxRequest.mockReset();
    h.request.mockResolvedValue({});
  });

  it("only uses routes the backend serves (no /pending, no /image)", () => {
    expect(declarativePaths.admin.list).toBe(BASE);
    expect(declarativePaths.admin.preview).toBe(`${BASE}/preview`);
    expect(declarativePaths.admin.import).toBe(BASE);
    expect(Object.keys(declarativePaths.admin).sort()).toEqual([
      "approve",
      "disable",
      "enable",
      "export",
      "import",
      "item",
      "list",
      "preview",
      "rollback",
      "versions",
    ]);
    expect(Object.keys(declarativePaths.member).sort()).toEqual([
      "actions",
      "query",
      "views",
    ]);
  });

  it("lists apps from {apps} without paging parameters", async () => {
    h.request.mockResolvedValue({ apps: [{ id: "local.a" }] });
    expect(await listDeclarativeApps()).toEqual([{ id: "local.a" }]);
    expect(h.request).toHaveBeenCalledWith(BASE, { cache: "no-store" });
    h.request.mockResolvedValue({});
    expect(await listDeclarativeApps()).toEqual([]);
  });

  it("previews with {manifest} and unwraps {preview}", async () => {
    h.request.mockResolvedValue({ preview: { valid: true, digest: "d" } });
    const res = await previewDeclarativeApp({ id: "local.a" });
    expect(res).toEqual({ valid: true, digest: "d" });
    expect(h.request).toHaveBeenCalledWith(`${BASE}/preview`, {
      method: "POST",
      body: { manifest: { id: "local.a" } },
    });
  });

  it("imports with {manifest, digest} and no Step-Up header unless a token exists", async () => {
    await importDeclarativeApp({ id: "local.a" }, "sha256:d");
    expect(h.request).toHaveBeenLastCalledWith(BASE, {
      method: "POST",
      body: { manifest: { id: "local.a" }, digest: "sha256:d" },
    });
    await importDeclarativeApp({ id: "local.a" }, "sha256:d", "tok");
    expect(h.request).toHaveBeenLastCalledWith(BASE, {
      method: "POST",
      ...STEP_UP,
      body: { manifest: { id: "local.a" }, digest: "sha256:d" },
    });
  });

  it("reads one app (with pending_*) from GET {id}", async () => {
    h.request.mockResolvedValue({
      plugin: { id: "local.a/b" },
      unsigned: true,
      pending_digest: "sha256:p",
    });
    const res = await getDeclarativeApp("local.a/b");
    expect(res.pending_digest).toBe("sha256:p");
    expect(h.request).toHaveBeenCalledWith(`${BASE}/local.a%2Fb`, {
      cache: "no-store",
    });
  });

  it("approves with {digest} and Step-Up", async () => {
    await approveDeclarativeApp("local.a", "sha256:p", "tok");
    expect(h.request).toHaveBeenCalledWith(`${BASE}/local.a/approve`, {
      method: "POST",
      ...STEP_UP,
      body: { digest: "sha256:p" },
    });
  });

  it("enables (Step-Up) and disables without a body", async () => {
    await enableDeclarativeApp("local.a", "tok");
    expect(h.request).toHaveBeenLastCalledWith(`${BASE}/local.a/enable`, {
      method: "POST",
      ...STEP_UP,
    });
    await disableDeclarativeApp("local.a");
    expect(h.request).toHaveBeenLastCalledWith(`${BASE}/local.a/disable`, {
      method: "POST",
    });
  });

  it("lists versions from {versions}", async () => {
    h.request.mockResolvedValue({ versions: [{ version: "1.0.0" }] });
    expect(await listDeclarativeVersions("local.a")).toEqual([
      { version: "1.0.0" },
    ]);
    expect(h.request).toHaveBeenCalledWith(`${BASE}/local.a/versions`, {
      cache: "no-store",
    });
  });

  it("rolls back with {version} and Step-Up", async () => {
    await rollbackDeclarativeApp("local.a", "1.0.0", "tok");
    expect(h.request).toHaveBeenCalledWith(`${BASE}/local.a/rollback`, {
      method: "POST",
      ...STEP_UP,
      body: { version: "1.0.0" },
    });
  });

  it("exports {plugin_id, version, digest, manifest}", async () => {
    h.request.mockResolvedValue({
      plugin_id: "local.a",
      version: "1.0.0",
      digest: "sha256:x",
      manifest: { id: "local.a" },
    });
    const res = await exportDeclarativeApp("local.a");
    expect(res.manifest).toEqual({ id: "local.a" });
    expect(h.request).toHaveBeenCalledWith(`${BASE}/local.a/export`, {
      cache: "no-store",
    });
  });

  it("uninstalls with DELETE {id} and Step-Up", async () => {
    await uninstallDeclarativeApp("local.a", "tok");
    expect(h.request).toHaveBeenCalledWith(`${BASE}/local.a`, {
      method: "DELETE",
      ...STEP_UP,
    });
  });

  it("parses pasted text into a manifest object or null", () => {
    expect(parseManifestDocument('{"id":"local.a"}')).toEqual({
      id: "local.a",
    });
    expect(parseManifestDocument("not json")).toBeNull();
    expect(parseManifestDocument("[1]")).toBeNull();
    expect(parseManifestDocument("null")).toBeNull();
    expect(parseManifestDocument('"x"')).toBeNull();
  });
});
