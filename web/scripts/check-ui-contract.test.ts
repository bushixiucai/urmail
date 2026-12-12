import { afterEach, beforeEach, describe, expect, it } from "vitest";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import {
  buildAllowList,
  classify,
  contextOf,
  defaultTargets,
  findReferences,
  loadContract,
  main,
  parseArgs,
  scanPaths,
} from "./check-ui-contract.mjs";

let tmp = "";

beforeEach(() => {
  tmp = fs.mkdtempSync(path.join(os.tmpdir(), "ui-contract-"));
});
afterEach(() => {
  fs.rmSync(tmp, { recursive: true, force: true });
});

function write(rel: string, content: string): string {
  const file = path.join(tmp, rel);
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, content);
  return file;
}

function run(argv: string[]) {
  let stdout = "";
  let stderr = "";
  const code = main(argv, {
    stdout: (s) => (stdout += s),
    stderr: (s) => (stderr += s),
  });
  return { code, stdout, stderr };
}

describe("loadContract", () => {
  it("loads the real contract manifest", () => {
    const contract = loadContract();
    expect(contract.version).toBe(2);
    expect(contract.stable.has("data-um-sidebar")).toBe(true);
    expect(contract.stable.has("--um-ink")).toBe(true);
    expect(contract.internal.has("data-um-extension-error")).toBe(true);
    expect(contract.reservedPrefixes).toContain("--um-ext-");
  });

  it("rejects manifests with an unknown stability", () => {
    const file = write(
      "bad.json",
      JSON.stringify({
        version: 1,
        attributes: [{ name: "data-um-x", stability: "maybe" }],
      }),
    );
    expect(() => loadContract(file)).toThrow(/unknown stability/);
  });

  it("exposes optional since/context of every real UI slot", () => {
    const { uiSlots } = loadContract();
    expect(uiSlots.size).toBe(19);
    expect(uiSlots.get("mail.reading.sidebar")).toEqual({
      since: 2,
      context: ["folder", "uid", "uid_validity"],
      surface: "button",
    });
    expect(uiSlots.get("contacts.card")).toEqual({
      since: 2,
      context: ["contact_id", "email", "display_name"],
      surface: "panel",
    });
    expect(uiSlots.get("mail.message.row.badge")?.surface).toBe("badge");
  });

  it("allows uiSlots without since/context but rejects malformed values", () => {
    const base = { version: 2, uiActions: ["a.b", "c.d"] };
    const ok = write(
      "slots-ok.json",
      JSON.stringify({ ...base, uiSlots: [{ name: "a.b" }] }),
    );
    expect(loadContract(ok).uiSlots.get("a.b")).toEqual({
      since: undefined,
      context: undefined,
      surface: undefined,
    });
    const bad = (slot: object, pattern: RegExp) => {
      const file = write(
        "slots-bad.json",
        JSON.stringify({ ...base, uiSlots: [slot] }),
      );
      expect(() => loadContract(file)).toThrow(pattern);
    };
    bad({ name: "a.b", since: "2" }, /"since" must be a positive integer/);
    bad({ name: "a.b", context: "uid" }, /"context" must be an array/);
    bad({ name: "x.y" }, /not listed in "uiActions"/);
    bad({ name: "a.b", surface: "iframe" }, /"surface" must be one of/);
    bad({ name: "a.b", context: ["Bad-Name"] }, /unique snake_case/);
    bad({ name: "a.b", context: ["uid", "uid"] }, /unique snake_case/);
  });
});

describe("findReferences", () => {
  it("finds attributes and variables with positions", () => {
    const refs = findReferences(
      `[data-um-sidebar] {\n  color: var(--um-ink);\n  border: 1px solid var(--brand-primary);\n}`,
      "a.css",
    );
    expect(refs.map((r) => [r.name, r.kind, r.line])).toEqual([
      ["data-um-sidebar", "attribute", 1],
      ["--um-ink", "variable", 2],
      ["--brand-primary", "variable", 3],
    ]);
  });

  it("ignores names inside CSS comments", () => {
    const refs = findReferences("/* --um-nope data-um-nope */\na{}", "a.css");
    expect(refs).toEqual([]);
  });

  it("does not match the tail of longer identifiers", () => {
    expect(findReferences("x--um-ink my-data-um-thing")).toEqual([]);
  });

  it("finds data-layout-* attributes and skips look-alike prefixes", () => {
    const refs = findReferences(
      `[data-layout-sidebar="floating"] { x: y }\nmy-data-layout-x`,
      "a.css",
    );
    expect(refs.map((r) => [r.name, r.kind])).toEqual([
      ["data-layout-sidebar", "attribute"],
    ]);
  });

  it("keeps a trailing dash for dynamically built names", () => {
    const [ref] = findReferences("const n = `--um-ext-${id}`;");
    expect(ref?.name).toBe("--um-ext-");
  });
});

describe("classify", () => {
  const contract = loadContract();
  const ref = (name: string) => ({
    name,
    kind: "variable" as const,
    line: 1,
    column: 1,
  });

  it("accepts stable items and the reserved extension namespace", () => {
    expect(classify(ref("--um-ground"), contract)).toBeNull();
    expect(classify(ref("--um-ext-my-accent"), contract)).toBeNull();
    expect(classify(ref("--um-ext-"), contract)).toBeNull();
  });

  it("flags internal, unregistered and dynamic names", () => {
    expect(classify(ref("--um-label-3"), contract)?.code).toBe("internal");
    expect(classify(ref("--um-nonexistent"), contract)?.code).toBe(
      "unregistered",
    );
    expect(classify(ref("--um-"), contract)?.code).toBe("dynamic");
  });

  it("covers the registered workbench layout attribute", () => {
    const attr = (name: string) => ({
      name,
      kind: "attribute" as const,
      line: 1,
      column: 1,
    });
    expect(contract.stable.has("data-layout-sidebar")).toBe(true);
    expect(classify(attr("data-layout-sidebar"), contract)).toBeNull();
    // The other layout axes exist but are core-internal; unknown ones are unregistered.
    expect(classify(attr("data-layout-list-row"), contract)?.code).toBe(
      "internal",
    );
    expect(classify(attr("data-layout-nope"), contract)?.code).toBe(
      "unregistered",
    );
  });

  it("honours --allow exact names and prefixes", () => {
    const allow = buildAllowList(["--um-glass-blur", "--um-shadow-*"]);
    expect(classify(ref("--um-glass-blur"), contract, allow)).toBeNull();
    expect(classify(ref("--um-shadow-md"), contract, allow)).toBeNull();
    expect(classify(ref("--um-made-up"), contract, allow)).not.toBeNull();
  });

  it("only accepts plugin-page variables in plugin pages", () => {
    // Defined by the plugin SDK base stylesheet only.
    expect(
      classify(ref("--um-bg"), contract, undefined, "plugin-page"),
    ).toBeNull();
    expect(
      classify(ref("--um-bg"), contract, undefined, "workspace")?.code,
    ).toBe("wrong_scope");
    // Defined in both documents.
    expect(
      classify(ref("--um-surface"), contract, undefined, "plugin-page"),
    ).toBeNull();
    expect(
      classify(ref("--um-surface"), contract, undefined, "workspace"),
    ).toBeNull();
    // Workspace-only variables are not available inside plugin pages.
    expect(
      classify(ref("--um-ground"), contract, undefined, "plugin-page")?.code,
    ).toBe("wrong_scope");
    // --allow still wins.
    expect(
      classify(
        ref("--um-bg"),
        contract,
        buildAllowList(["--um-bg"]),
        "workspace",
      ),
    ).toBeNull();
  });

  it("does not register variables the core never defines", () => {
    for (const name of [
      "--um-sidebar-width",
      "--um-accent",
      "--um-ink-faint",
    ]) {
      expect(
        classify(ref(name), contract, undefined, "plugin-page")?.code,
      ).toBe("unregistered");
    }
  });

  it("derives the scope from the plugin ui directory", () => {
    expect(contextOf("/r/plugins/tg/ui/index.html")).toBe("plugin-page");
    expect(contextOf("/r/plugins/tg/web/src/ui/x.tsx")).toBe("workspace");
    expect(contextOf("/r/themes/frost/assets/theme.css")).toBe("workspace");
  });
});

describe("scanPaths / main", () => {
  it("passes on a clean extension and exits 0", () => {
    write(
      "clean/assets/theme.css",
      `[data-urmail-skin="active"] [data-um-sidebar] { background: var(--um-surface); }\n:root { --um-ext-accent: red; }`,
    );
    const result = run([path.join(tmp, "clean")]);
    expect(result.code).toBe(0);
    expect(result.stdout).toContain("no violations");
  });

  it("reports violations with file:line and exits 1", () => {
    write(
      "dirty/ui.css",
      `a { color: var(--um-made-up); }\n[data-um-secret] { x: var(--um-label-1); }`,
    );
    const result = run([path.join(tmp, "dirty")]);
    expect(result.code).toBe(1);
    expect(result.stdout).toMatch(
      /ui\.css:1:\d+ {2}unregistered {2}--um-made-up/,
    );
    expect(result.stdout).toMatch(
      /ui\.css:2:\d+ {2}unregistered {2}data-um-secret/,
    );
    expect(result.stdout).toMatch(/ui\.css:2:\d+ {2}internal {2}--um-label-1/);
    expect(result.stderr).toContain("3 violation(s)");
  });

  it("applies the scope of the file location and --context", () => {
    write("plugins/a/ui/index.html", `<p style="color:var(--um-fg)">x</p>`);
    write("plugins/a/web/src/panel.tsx", `const s = "var(--um-fg)";`);
    const page = run([path.join(tmp, "plugins/a/ui")]);
    expect(page.code).toBe(0);
    const ws = run([path.join(tmp, "plugins/a/web")]);
    expect(ws.code).toBe(1);
    expect(ws.stdout).toMatch(/panel\.tsx:1:\d+ {2}wrong_scope {2}--um-fg/);
    expect(
      run([path.join(tmp, "plugins/a/web"), "--context", "plugin-page"]).code,
    ).toBe(0);
    expect(run(["--context", "bogus"]).code).toBe(2);
  });

  it("suppresses violations that are explicitly allowed", () => {
    write("dirty/ui.css", `a { color: var(--um-made-up); }`);
    expect(run([path.join(tmp, "dirty"), "--allow", "--um-made-up"]).code).toBe(
      0,
    );
    expect(run(["--allow=--um-made-*", path.join(tmp, "dirty")]).code).toBe(0);
  });

  it("skips node_modules and unknown file types when walking", () => {
    write("pkg/node_modules/dep/index.js", `"--um-made-up"`);
    write("pkg/readme.md", `--um-made-up`);
    write("pkg/ok.css", `a{color:var(--um-ink)}`);
    const { scanned, violations } = scanPaths(
      [path.join(tmp, "pkg")],
      loadContract(),
    );
    expect(violations).toEqual([]);
    expect(scanned.map((f) => path.basename(f))).toEqual(["ok.css"]);
  });

  it("scans an explicitly named file regardless of extension", () => {
    const file = write("notes.txt", `--um-made-up`);
    expect(scanPaths([file], loadContract()).violations).toHaveLength(1);
  });

  it("emits a machine-readable report with --json", () => {
    write("dirty/ui.css", `a { color: var(--um-made-up); }`);
    const result = run([path.join(tmp, "dirty"), "--json"]);
    expect(result.code).toBe(1);
    const report = JSON.parse(result.stdout) as {
      contractVersion: number;
      violations: { name: string }[];
    };
    expect(report.contractVersion).toBe(2);
    expect(report.violations.map((v) => v.name)).toEqual(["--um-made-up"]);
  });

  it("exits 2 on usage errors", () => {
    expect(run(["--bogus"]).code).toBe(2);
    expect(run([path.join(tmp, "missing")]).code).toBe(2);
    expect(run(["--allow"]).code).toBe(2);
    expect(run(["--contract", path.join(tmp, "nope.json"), tmp]).code).toBe(2);
  });
});

describe("defaults", () => {
  it("resolves plugin and theme targets next to the repository", () => {
    const root = path.join(tmp, "repo");
    fs.mkdirSync(root, { recursive: true });
    write("plugins/a/ui/index.html", "");
    write("plugins/a/frontend/src/x.ts", "");
    write("plugins/b/web/src/y.tsx", "");
    write("plugins/c/dist/z.js", "");
    write("themes/t/assets/theme.css", "");
    const targets = defaultTargets(root).map((t) => path.relative(tmp, t));
    expect(targets.sort()).toEqual(["plugins/a/ui", "themes/t/assets"]);
  });

  it("parses --allow lists and positional paths", () => {
    const opts = parseArgs(["--allow", "a,b", "x", "--allow=c", "y"]);
    expect(opts.allow).toEqual(["a", "b", "c"]);
    expect(opts.paths.map((p) => path.basename(p))).toEqual(["x", "y"]);
  });
});
