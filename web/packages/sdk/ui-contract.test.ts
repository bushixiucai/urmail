import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { readFileSync, readdirSync, statSync } from "node:fs";
import { join, relative, resolve } from "node:path";
import {
  CurrentUIContract,
  IncompatibleUIContractError,
  checkUIContract,
  declaredUIContract,
  loadWorkspaceExtensions,
  unloadAllWorkspaceExtensions,
  type LoadedExtensionModule,
} from "./index";
import { resetWorkspaceExtensionStateForTests } from "./esm-loader";

const repoRoot = resolve(__dirname, "..", "..", "..");
const webRoot = resolve(repoRoot, "web");

interface ContractJSON {
  version: number;
  attributes: {
    name: string;
    stability: string;
    on?: string;
    values?: string[];
  }[];
  cssVariables: {
    name: string;
    stability: string;
    scopes: string[];
    definedIn: string[];
  }[];
  tokenNamePattern: string;
  regions: { name: string }[];
}

const contract = JSON.parse(
  readFileSync(resolve(repoRoot, "sdk", "ui-contract.json"), "utf8"),
) as ContractJSON;

describe("CurrentUIContract", () => {
  it("is version 1 and matches sdk/ui-contract.json", () => {
    expect(CurrentUIContract).toBe(1);
    expect(contract.version).toBe(CurrentUIContract);
  });
});

describe("declaredUIContract / checkUIContract", () => {
  it("treats an undeclared contract as version 1", () => {
    expect(declaredUIContract({})).toBe(1);
    expect(checkUIContract({})).toEqual({ compatible: true, declared: 1 });
  });

  it("prefers compatibility.ui_contract over the flat alias", () => {
    expect(
      declaredUIContract({ compatibility: { ui_contract: 1 }, ui_contract: 9 }),
    ).toBe(1);
    expect(declaredUIContract({ ui_contract: 1 })).toBe(1);
  });

  it("rejects versions newer than the core provides", () => {
    expect(checkUIContract({ compatibility: { ui_contract: 2 } })).toEqual({
      compatible: false,
      declared: 2,
      reason: "unsupported_version",
    });
  });

  it("rejects declarations that are not positive integers", () => {
    for (const bad of [0, -1, 1.5, "1", true, Number.NaN]) {
      const result = checkUIContract({ compatibility: { ui_contract: bad } });
      expect(result.compatible).toBe(false);
      if (!result.compatible) expect(result.reason).toBe("invalid_declaration");
    }
  });
});

describe("loadWorkspaceExtensions UI contract gate", () => {
  beforeEach(() => {
    vi.spyOn(console, "warn").mockImplementation(() => {});
  });
  afterEach(() => {
    unloadAllWorkspaceExtensions();
    resetWorkspaceExtensionStateForTests();
    vi.restoreAllMocks();
  });

  it("refuses and logs extensions that need a newer contract, without importing them", async () => {
    const imported: string[] = [];
    const result = await loadWorkspaceExtensions({
      pathname: "/workspace",
      extensions: [
        {
          id: "future",
          kind: "plugin",
          entryUrl: "/ext/future.js",
          compatibility: { ui_contract: CurrentUIContract + 1 },
        },
        {
          id: "future-theme",
          kind: "theme",
          entryUrl: "/ext/future-theme.js",
          ui_contract: CurrentUIContract + 1,
        },
        {
          id: "current",
          kind: "plugin",
          entryUrl: "/ext/current.js",
          compatibility: { ui_contract: CurrentUIContract },
        },
        { id: "undeclared", kind: "plugin", entryUrl: "/ext/undeclared.js" },
      ],
      importer: async (url): Promise<LoadedExtensionModule> => {
        imported.push(url);
        return { activate: () => {} };
      },
    });

    expect(result.loaded.sort()).toEqual([
      "plugin:current",
      "plugin:undeclared",
    ]);
    expect(imported.some((url) => url.includes("future"))).toBe(false);

    const refused = result.failed.filter((f) => f.incompatible);
    expect(refused.map((f) => f.id).sort()).toEqual([
      "plugin:future",
      "theme:future-theme",
    ]);
    for (const failure of refused) {
      expect(failure.error).toBeInstanceOf(IncompatibleUIContractError);
      expect(failure.timedOut).toBeUndefined();
    }
    const warnings = vi.mocked(console.warn).mock.calls.flat().join("\n");
    expect(warnings).toContain("plugin:future requires UI contract 2");
    expect(warnings).toContain("theme:future-theme requires UI contract 2");
  });

  it("refuses a malformed ui_contract declaration", async () => {
    const result = await loadWorkspaceExtensions({
      pathname: "/workspace",
      extensions: [
        {
          id: "weird",
          kind: "plugin",
          entryUrl: "/ext/weird.js",
          compatibility: { ui_contract: "latest" },
        },
      ],
      importer: async () => ({ activate: () => {} }),
    });
    expect(result.loaded).toEqual([]);
    expect(result.failed[0]?.incompatible).toBe(true);
  });
});

// ---------------------------------------------------------------------------
// Drift guard: sdk/ui-contract.json must describe the real code.
// ---------------------------------------------------------------------------

function walk(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    if (name === "node_modules" || name === "dist") continue;
    const full = join(dir, name);
    if (statSync(full).isDirectory()) walk(full, out);
    else if (/\.(ts|tsx|css)$/.test(name) && !/\.(test|spec)\./.test(name)) {
      out.push(full);
    }
  }
  return out;
}

const PLUGIN_SDK_ASSETS = "internal/api/handlers/plugin_sdk_assets.go";
const THEME_DEFAULT_CSS = "web/src/features/webmail-next/theme-default.css";
const THEME_TOKENS_GO = "internal/services/integration/theme/tokens.go";
const BUILTIN_THEME_DIR = "internal/services/integration/theme/builtin";

/** Names a source file defines (`--x: …`) or sets at runtime (`setIfValid("--x")`). */
function definedVariables(text: string): Set<string> {
  const out = new Set<string>();
  for (const m of text.matchAll(/(--(?:um|brand)-[a-z0-9-]*[a-z0-9])\s*:/g)) {
    out.add(m[1] ?? "");
  }
  for (const m of text.matchAll(/setIfValid\("(--(?:um|brand)-[a-z0-9-]+)"/g)) {
    out.add(m[1] ?? "");
  }
  return out;
}

function walkAny(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    const full = join(dir, name);
    if (statSync(full).isDirectory()) walkAny(full, out);
    else if (/\.(css|json|html|go)$/.test(name) && !name.endsWith("_test.go")) {
      out.push(full);
    }
  }
  return out;
}

describe("sdk/ui-contract.json matches the core definition sources", () => {
  const pluginCss = definedVariables(
    readFileSync(resolve(repoRoot, PLUGIN_SDK_ASSETS), "utf8"),
  );
  const listed = new Map(contract.cssVariables.map((v) => [v.name, v]));

  it("classifies every variable the plugin SDK base stylesheet defines", () => {
    expect(pluginCss.size).toBeGreaterThan(20);
    const unclassified = [...pluginCss].filter((name) => !listed.has(name));
    expect(unclassified).toEqual([]);
  });

  it("marks exactly the variables the plugin SDK defines as plugin-page scoped", () => {
    for (const variable of contract.cssVariables) {
      const definesInPlugin = pluginCss.has(variable.name);
      expect(
        variable.scopes.includes("plugin-page"),
        `${variable.name}: plugin-page scope must match ${PLUGIN_SDK_ASSETS}`,
      ).toBe(definesInPlugin);
      expect(
        variable.definedIn.includes(PLUGIN_SDK_ASSETS),
        `${variable.name}: definedIn must name ${PLUGIN_SDK_ASSETS}`,
      ).toBe(definesInPlugin);
    }
  });

  it("only names definition files that really define the variable", () => {
    for (const variable of contract.cssVariables) {
      expect(variable.definedIn.length).toBeGreaterThan(0);
      for (const rel of variable.definedIn) {
        const defined = definedVariables(
          readFileSync(resolve(repoRoot, rel), "utf8"),
        );
        expect(
          defined.has(variable.name),
          `${variable.name} is not defined in ${rel}`,
        ).toBe(true);
      }
      if (variable.scopes.includes("workspace")) {
        expect(variable.definedIn).toContain(THEME_DEFAULT_CSS);
      }
    }
  });

  it("registers no variable without a core definition", () => {
    // Dynamic or theme-private names must stay out of the contract.
    for (const name of ["--um-sidebar-width", "--um-accent"]) {
      expect(listed.has(name), `${name} has no core definition`).toBe(false);
    }
  });

  it("classifies every variable the built-in theme assets define", () => {
    const dir = resolve(repoRoot, BUILTIN_THEME_DIR);
    const defined = new Set<string>();
    for (const file of walkAny(dir)) {
      for (const name of definedVariables(readFileSync(file, "utf8"))) {
        defined.add(name);
      }
    }
    expect([...defined].filter((name) => !listed.has(name))).toEqual([]);
  });

  it("uses the server token allow-list pattern for every variable name", () => {
    const goSource = readFileSync(resolve(repoRoot, THEME_TOKENS_GO), "utf8");
    const goPattern =
      /tokenNamePattern = regexp\.MustCompile\(`([^`]+)`\)/.exec(goSource)?.[1];
    expect(goPattern).toBe(contract.tokenNamePattern);
    const pattern = new RegExp(contract.tokenNamePattern);
    for (const variable of contract.cssVariables) {
      expect(pattern.test(variable.name), variable.name).toBe(true);
    }
  });
});

describe("sdk/ui-contract.json matches the code", () => {
  const files = [
    ...walk(join(webRoot, "src")),
    ...walk(join(webRoot, "packages")),
  ];
  const source = files.map((file) => ({
    file: relative(webRoot, file),
    text: readFileSync(file, "utf8"),
  }));
  const attrsInCode = new Set<string>();
  const varsDefinedInCss = new Set<string>();
  for (const { text, file } of source) {
    for (const m of text.matchAll(/data-um-[a-z0-9-]+/g)) attrsInCode.add(m[0]);
    if (file.endsWith(".css")) {
      for (const m of text.matchAll(
        /(--(?:um|brand)-[a-z0-9-]*[a-z0-9])\s*:/g,
      )) {
        varsDefinedInCss.add(m[1]);
      }
    }
  }

  it("lists every data-um-* attribute the core renders, and nothing else", () => {
    const listed = new Set(
      contract.attributes
        .map((a) => a.name)
        .filter((name) => name.startsWith("data-um-")),
    );
    expect([...attrsInCode].sort()).toEqual([...listed].sort());
  });

  it("lists every data-layout-* attribute the workbench renders, with the values the code supports", () => {
    const layoutInCode = new Set<string>();
    for (const { text } of source) {
      for (const m of text.matchAll(/\bdata-layout-[a-z0-9-]*[a-z0-9]/g)) {
        layoutInCode.add(m[0]);
      }
    }
    const listedLayout = contract.attributes.filter((a) =>
      a.name.startsWith("data-layout-"),
    );
    expect([...layoutInCode].sort()).toEqual(
      listedLayout.map((a) => a.name).sort(),
    );

    const workbench = source.find((s) =>
      s.file.endsWith("webmail-next-workbench.tsx"),
    )?.text;
    const themeTokens = source.find((s) =>
      s.file.endsWith("webmail-next/theme-tokens.ts"),
    )?.text;
    const defaultCss = source.find((s) =>
      s.file.endsWith("webmail-next/theme-default.css"),
    )?.text;
    for (const attr of listedLayout) {
      expect(attr.on).toBe("data-um-workspace");
      expect(workbench, attr.name).toContain(`${attr.name}={`);
      // Every documented value has a rule in the default theme.
      for (const value of attr.values ?? []) {
        expect(
          defaultCss,
          `${attr.name}="${value}" has no rule in theme-default.css`,
        ).toContain(`[${attr.name}="${value}"]`);
      }
    }
    // The stable sidebar axis matches the `ThemeSidebarLayout` union exactly.
    const sidebar = listedLayout.find((a) => a.name === "data-layout-sidebar");
    expect(sidebar?.stability).toBe("stable");
    const union = /ThemeSidebarLayout =\s*([^;]+);/.exec(themeTokens ?? "")?.[1];
    const unionValues = [...(union ?? "").matchAll(/"([a-z_]+)"/g)].map(
      (m) => m[1],
    );
    expect((sidebar?.values ?? []).slice().sort()).toEqual(unionValues.sort());
  });

  it("defines every stable workspace CSS variable in the default theme", () => {
    const stable = contract.cssVariables
      .filter((v) => v.stability === "stable" && v.scopes.includes("workspace"))
      .map((v) => v.name);
    for (const name of stable) {
      expect(varsDefinedInCss.has(name), `${name} is not defined in CSS`).toBe(
        true,
      );
    }
  });

  it("classifies every variable the default theme defines", () => {
    const listed = new Set(contract.cssVariables.map((v) => v.name));
    const unclassified = [...varsDefinedInCss].filter((v) => !listed.has(v));
    expect(unclassified).toEqual([]);
  });

  it("lists every Region the core mounts", () => {
    const mounted = new Set<string>();
    for (const { text } of source) {
      for (const m of text.matchAll(
        /<Region[^>]*?\bname=(?:"([^"]+)"|\{`([^`]+)`\})/g,
      )) {
        const name = m[1] ?? m[2] ?? "";
        mounted.add(name.replace(/\$\{[^}]+\}/g, "<plugin_id>"));
      }
    }
    // The app region is mounted through a variable (`workspace.app.${pluginId}`).
    mounted.add("workspace.app.<plugin_id>");
    expect(mounted.size).toBeGreaterThan(10);
    const listed = new Set(contract.regions.map((r) => r.name));
    for (const name of mounted) {
      if (name === "regionName") continue;
      expect(
        listed.has(name),
        `${name} is mounted but not in the contract`,
      ).toBe(true);
    }
    for (const name of listed) {
      const present =
        name === "workspace.app.<plugin_id>"
          ? source.some(({ text }) =>
              text.includes("workspace.app.${pluginId}"),
            )
          : source.some(({ text }) => text.includes(`"${name}"`));
      expect(present, `${name} is listed but never mounted`).toBe(true);
    }
  });
});
