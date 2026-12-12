// CI guard: extensions may only depend on the published UI contract.
//
// The contract (sdk/ui-contract.json, prose in sdk/UI_CONTRACT.md) lists the
// stable `data-um-*` / `data-layout-*` attributes and `--um-*` / `--brand-*` CSS variables that
// core promises to keep. This script scans extension sources (plugin UIs and
// theme assets) and fails when they reference anything else:
//
//   - an unregistered name              -> violation (not part of the contract)
//   - an `internal` item                -> violation (exists, but unsupported)
//   - a variable defined only for the other scope (see below)
//                                       -> violation (`wrong_scope`)
//   - a `--um-ext-*` variable           -> fine (extension-owned namespace)
//   - a name passed through `--allow`   -> fine (explicit, reviewed exception)
//
// Scopes: variables are either available in the `workspace` document (core UI,
// theme stylesheets) or in `plugin-page` documents (iframe pages that load the
// plugin SDK base stylesheet), or both. Files under `plugins/<id>/ui/` are
// treated as plugin pages, everything else as the workspace; `--context` forces
// one for all scanned paths.
//
// Usage:
//   node scripts/check-ui-contract.mjs                 scan the default dirs
//   node scripts/check-ui-contract.mjs <dir|file>...   scan the given paths
//   node scripts/check-ui-contract.mjs --allow --um-x,data-um-y <dir>
//
// Options:
//   --allow <list>     comma separated names (a trailing `*` allows a prefix);
//                      may be repeated, `--allow=<list>` works too
//   --contract <file>  contract manifest (default: sdk/ui-contract.json)
//   --context <name>   force the scope: workspace | plugin-page
//   --json             print a machine-readable report
//   -h, --help         show this help
//
// Default scan dirs (relative to the repository root, i.e. the parent of web/):
//   ../plugins/*/ui
//   ../themes/*/assets
//
// Exit codes: 0 = clean, 1 = violations found, 2 = usage / IO error.
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const SCRIPT_DIR = path.dirname(fileURLToPath(import.meta.url));
export const WEB_ROOT = path.resolve(SCRIPT_DIR, "..");
export const REPO_ROOT = path.resolve(WEB_ROOT, "..");
export const DEFAULT_CONTRACT_PATH = path.join(
  REPO_ROOT,
  "sdk",
  "ui-contract.json",
);

const SCANNED_EXTENSIONS = new Set([
  ".css",
  ".scss",
  ".less",
  ".html",
  ".htm",
  ".js",
  ".mjs",
  ".cjs",
  ".jsx",
  ".ts",
  ".tsx",
  ".vue",
  ".svelte",
]);
const SKIPPED_DIRS = new Set(["node_modules", ".git", "coverage"]);
const MAX_FILE_BYTES = 4 * 1024 * 1024;

// `data-layout-*` are the workbench layout axes (only the registered ones are stable).
const ATTRIBUTE_RE = /data-(?:um|layout)-[a-z0-9-]*[a-z0-9]/g;
// A trailing `-` is kept: `--um-ext-${id}` is a dynamically built name.
const VARIABLE_RE = /--(?:um|brand)-[a-z0-9-]*/g;

/** Loads and validates the contract manifest. */
export function loadContract(contractPath = DEFAULT_CONTRACT_PATH) {
  const raw = JSON.parse(fs.readFileSync(contractPath, "utf8"));
  if (!Number.isInteger(raw.version) || raw.version < 1) {
    throw new Error(`${contractPath}: "version" must be a positive integer`);
  }
  const stable = new Set();
  const internal = new Set();
  /** @type {Map<string, Set<string>>} name -> scopes it is available in */
  const scopes = new Map();
  for (const item of [...(raw.attributes ?? []), ...(raw.cssVariables ?? [])]) {
    if (typeof item?.name !== "string") {
      throw new Error(`${contractPath}: every item needs a string "name"`);
    }
    scopes.set(item.name, new Set(item.scopes ?? ["workspace"]));
    if (item.stability === "stable") stable.add(item.name);
    else if (item.stability === "internal") internal.add(item.name);
    else {
      throw new Error(
        `${contractPath}: "${item.name}" has unknown stability "${item.stability}"`,
      );
    }
  }
  const reservedPrefixes = (raw.reservedPrefixes ?? []).map((p) => p.prefix);
  const uiSlots = loadUISlots(raw, contractPath);
  return {
    version: raw.version,
    stable,
    internal,
    scopes,
    reservedPrefixes,
    uiSlots,
  };
}

/** How the host renders a UI slot (see sdk/UI_CONTRACT.md). */
export const UI_SLOT_SURFACES = ["button", "panel", "badge"];

/**
 * Validates the declarative UI extension points. `uiActions` is the name list;
 * `uiSlots` (optional, additive) carries per-slot `since` (integer),
 * `context` (field names the slot passes to the extension, string[]) and
 * `surface` ("button" | "panel" | "badge": how the host renders the slot).
 * All fields are optional per slot; unknown fields are tolerated (add-only).
 * @returns {Map<string, {since?: number, context?: string[], surface?: string}>}
 */
function loadUISlots(raw, contractPath) {
  const known = new Set(raw.uiActions ?? []);
  const slots = new Map();
  for (const slot of raw.uiSlots ?? []) {
    if (typeof slot?.name !== "string") {
      throw new Error(
        `${contractPath}: every uiSlots item needs a string "name"`,
      );
    }
    if (known.size > 0 && !known.has(slot.name)) {
      throw new Error(
        `${contractPath}: uiSlots "${slot.name}" is not listed in "uiActions"`,
      );
    }
    if (slots.has(slot.name)) {
      throw new Error(`${contractPath}: duplicate uiSlots "${slot.name}"`);
    }
    if (
      slot.since !== undefined &&
      !(Number.isInteger(slot.since) && slot.since >= 1)
    ) {
      throw new Error(
        `${contractPath}: uiSlots "${slot.name}" "since" must be a positive integer`,
      );
    }
    if (
      slot.context !== undefined &&
      !(
        Array.isArray(slot.context) &&
        slot.context.every((field) => typeof field === "string" && field !== "")
      )
    ) {
      throw new Error(
        `${contractPath}: uiSlots "${slot.name}" "context" must be an array of field names`,
      );
    }
    if (
      slot.context !== undefined &&
      (slot.context.some((field) => !/^[a-z][a-z0-9_]*$/.test(field)) ||
        new Set(slot.context).size !== slot.context.length)
    ) {
      throw new Error(
        `${contractPath}: uiSlots "${slot.name}" "context" fields must be unique snake_case names`,
      );
    }
    if (
      slot.surface !== undefined &&
      !UI_SLOT_SURFACES.includes(slot.surface)
    ) {
      throw new Error(
        `${contractPath}: uiSlots "${slot.name}" "surface" must be one of ${UI_SLOT_SURFACES.join(", ")}`,
      );
    }
    slots.set(slot.name, {
      since: slot.since,
      context: slot.context,
      surface: slot.surface,
    });
  }
  return slots;
}

/** Builds a predicate for `--allow` entries (`name` or `prefix*`). */
export function buildAllowList(entries) {
  const exact = new Set();
  const prefixes = [];
  for (const entry of entries) {
    const value = entry.trim();
    if (!value) continue;
    if (value.endsWith("*")) prefixes.push(value.slice(0, -1));
    else exact.add(value);
  }
  return (name) => exact.has(name) || prefixes.some((p) => name.startsWith(p));
}

function stripBlockComments(text) {
  // Keep line breaks so reported line numbers stay accurate.
  return text.replace(/\/\*[\s\S]*?\*\//g, (m) => m.replace(/[^\n]/g, " "));
}

/**
 * Finds every contract-relevant name in `text`.
 * @returns {{name: string, kind: "attribute" | "variable", line: number, column: number}[]}
 */
export function findReferences(text, filePath = "") {
  const source = filePath.endsWith(".css") ? stripBlockComments(text) : text;
  const refs = [];
  const lineStarts = [0];
  for (let i = 0; i < source.length; i += 1) {
    if (source[i] === "\n") lineStarts.push(i + 1);
  }
  const locate = (index) => {
    let lo = 0;
    let hi = lineStarts.length - 1;
    while (lo < hi) {
      const mid = (lo + hi + 1) >> 1;
      if (lineStarts[mid] <= index) lo = mid;
      else hi = mid - 1;
    }
    return { line: lo + 1, column: index - lineStarts[lo] + 1 };
  };
  for (const [re, kind] of [
    [ATTRIBUTE_RE, "attribute"],
    [VARIABLE_RE, "variable"],
  ]) {
    re.lastIndex = 0;
    let match;
    while ((match = re.exec(source)) !== null) {
      const before = match.index > 0 ? source[match.index - 1] : "";
      // Skip tails of longer identifiers such as `---um-x` or `my--um-x`.
      if (kind === "variable" && /[a-z0-9-]/i.test(before)) continue;
      if (kind === "attribute" && /[a-z0-9_-]/i.test(before)) continue;
      refs.push({ name: match[0], kind, ...locate(match.index) });
    }
  }
  return refs.sort((a, b) => a.line - b.line || a.column - b.column);
}

/** Scope of a file: `plugins/<id>/ui/**` files are plugin (iframe) pages. */
export function contextOf(filePath) {
  const parts = filePath.split(/[\\/]/);
  for (let i = parts.length - 3; i >= 0; i--) {
    if (parts[i] === "plugins" && parts[i + 2] === "ui") return "plugin-page";
  }
  return "workspace";
}

/** Classifies one reference against the contract. */
export function classify(
  ref,
  contract,
  isAllowed = () => false,
  context = "workspace",
) {
  const { name } = ref;
  if (isAllowed(name)) return null;
  if (contract.stable.has(name)) {
    const available = contract.scopes?.get(name);
    if (!available || available.has(context)) return null;
    return {
      code: "wrong_scope",
      message: `${name} is only defined in ${[...available].join(" / ")} documents, not in ${context} ones`,
    };
  }
  if (contract.reservedPrefixes.some((prefix) => name.startsWith(prefix))) {
    return null;
  }
  if (contract.internal.has(name)) {
    return {
      code: "internal",
      message: `${name} is internal to core and not part of UI contract ${contract.version}`,
    };
  }
  if (name.endsWith("-")) {
    return {
      code: "dynamic",
      message: `${name}… is built dynamically and cannot be verified; use the reserved --um-ext-* namespace or --allow it explicitly`,
    };
  }
  return {
    code: "unregistered",
    message: `${name} is not part of UI contract ${contract.version}`,
  };
}

function* walk(target) {
  let stat;
  try {
    stat = fs.statSync(target);
  } catch {
    return;
  }
  if (stat.isFile()) {
    yield target;
    return;
  }
  if (!stat.isDirectory()) return;
  for (const entry of fs.readdirSync(target, { withFileTypes: true })) {
    if (entry.isDirectory()) {
      if (SKIPPED_DIRS.has(entry.name)) continue;
      yield* walk(path.join(target, entry.name));
    } else if (entry.isFile()) {
      yield path.join(target, entry.name);
    }
  }
}

/**
 * Scans files/directories and returns the violations.
 * Explicitly named files are always scanned; files found while walking a
 * directory are filtered by extension.
 */
export function scanPaths(
  targets,
  contract,
  isAllowed = () => false,
  forcedContext = undefined,
) {
  const violations = [];
  const scanned = [];
  for (const target of targets) {
    const explicitFile = fs.existsSync(target) && fs.statSync(target).isFile();
    for (const file of walk(target)) {
      if (!explicitFile && !SCANNED_EXTENSIONS.has(path.extname(file))) {
        continue;
      }
      if (fs.statSync(file).size > MAX_FILE_BYTES) continue;
      scanned.push(file);
      const text = fs.readFileSync(file, "utf8");
      const context = forcedContext ?? contextOf(file);
      for (const ref of findReferences(text, file)) {
        const problem = classify(ref, contract, isAllowed, context);
        if (problem) {
          violations.push({
            file,
            line: ref.line,
            column: ref.column,
            name: ref.name,
            kind: ref.kind,
            ...problem,
          });
        }
      }
    }
  }
  return { scanned, violations };
}

/** Default scan targets: official plugin UIs and theme assets. */
export function defaultTargets(repoRoot = REPO_ROOT) {
  const targets = [];
  const pluginsDir = path.join(repoRoot, "..", "plugins");
  const themesDir = path.join(repoRoot, "..", "themes");
  const children = (dir) => {
    try {
      return fs
        .readdirSync(dir, { withFileTypes: true })
        .filter((e) => e.isDirectory() && e.name !== "node_modules")
        .map((e) => path.join(dir, e.name));
    } catch {
      return [];
    }
  };
  for (const plugin of children(pluginsDir)) {
    for (const rel of ["ui"]) {
      const dir = path.join(plugin, rel);
      if (fs.existsSync(dir)) targets.push(dir);
    }
  }
  for (const themeDir of children(themesDir)) {
    const dir = path.join(themeDir, "assets");
    if (fs.existsSync(dir)) targets.push(dir);
  }
  return targets;
}

function parseContext(value) {
  if (value !== "workspace" && value !== "plugin-page") {
    throw new Error(`--context must be "workspace" or "plugin-page"`);
  }
  return value;
}

/** Parses argv (without node and script). Throws on bad usage. */
export function parseArgs(argv) {
  const options = {
    paths: [],
    allow: [],
    contract: DEFAULT_CONTRACT_PATH,
    context: undefined,
    json: false,
    help: false,
  };
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === "-h" || arg === "--help") options.help = true;
    else if (arg === "--json") options.json = true;
    else if (arg === "--allow" || arg === "--contract" || arg === "--context") {
      const value = argv[i + 1];
      if (value === undefined) throw new Error(`${arg} needs a value`);
      i += 1;
      if (arg === "--allow") options.allow.push(...value.split(","));
      else if (arg === "--context") options.context = parseContext(value);
      else options.contract = path.resolve(value);
    } else if (arg.startsWith("--allow=")) {
      options.allow.push(...arg.slice("--allow=".length).split(","));
    } else if (arg.startsWith("--context=")) {
      options.context = parseContext(arg.slice("--context=".length));
    } else if (arg.startsWith("--contract=")) {
      options.contract = path.resolve(arg.slice("--contract=".length));
    } else if (arg.startsWith("-") && arg !== "-") {
      throw new Error(`unknown option ${arg}`);
    } else {
      options.paths.push(path.resolve(arg));
    }
  }
  return options;
}

const HELP = `Usage: check-ui-contract.mjs [options] [dir|file ...]

Checks that extension sources only use the published UI contract
(data-um-* / data-layout-* attributes and --um-* / --brand-* CSS variables).

Options:
  --allow <list>     comma separated names to accept (trailing * = prefix)
  --contract <file>  contract manifest (default: sdk/ui-contract.json)
  --context <name>   force the scope: workspace | plugin-page (default:
                     plugins/<id>/ui/** are plugin pages, the rest workspace)
  --json             print a machine-readable report
  -h, --help         show this help

Without paths the official plugin UIs and theme assets are scanned.
`;

/**
 * Runs the checker. `io` allows tests to capture output.
 * @returns {number} the process exit code
 */
export function main(argv, io = {}) {
  const out = io.stdout ?? ((s) => process.stdout.write(s));
  const err = io.stderr ?? ((s) => process.stderr.write(s));
  let options;
  try {
    options = parseArgs(argv);
  } catch (error) {
    err(`check-ui-contract: ${error.message}\n${HELP}`);
    return 2;
  }
  if (options.help) {
    out(HELP);
    return 0;
  }

  let contract;
  try {
    contract = loadContract(options.contract);
  } catch (error) {
    err(`check-ui-contract: cannot load contract: ${error.message}\n`);
    return 2;
  }

  const usingDefaults = options.paths.length === 0;
  const targets = usingDefaults ? defaultTargets() : options.paths;
  if (!usingDefaults) {
    const missing = targets.filter((t) => !fs.existsSync(t));
    if (missing.length > 0) {
      err(`check-ui-contract: path not found: ${missing.join(", ")}\n`);
      return 2;
    }
  } else if (targets.length === 0) {
    err(
      "check-ui-contract: no default scan directories found (../plugins, ../themes); pass paths explicitly\n",
    );
    return 2;
  }

  const { scanned, violations } = scanPaths(
    targets,
    contract,
    buildAllowList(options.allow),
    options.context,
  );

  if (options.json) {
    out(
      `${JSON.stringify(
        {
          contractVersion: contract.version,
          targets,
          filesScanned: scanned.length,
          violations: violations.map((v) => ({
            ...v,
            file: path.relative(process.cwd(), v.file),
          })),
        },
        null,
        2,
      )}\n`,
    );
    return violations.length > 0 ? 1 : 0;
  }

  for (const v of violations) {
    out(
      `${path.relative(process.cwd(), v.file)}:${v.line}:${v.column}  ${v.code}  ${v.message}\n`,
    );
  }
  if (violations.length > 0) {
    const names = new Set(violations.map((v) => v.name));
    err(
      `check-ui-contract: ${violations.length} violation(s), ${names.size} distinct name(s) in ${scanned.length} file(s) scanned (UI contract ${contract.version})\n`,
    );
    return 1;
  }
  out(
    `check-ui-contract: ${scanned.length} file(s) scanned, no violations (UI contract ${contract.version})\n`,
  );
  return 0;
}

const isEntrypoint =
  process.argv[1] &&
  path.resolve(process.argv[1]) === fileURLToPath(import.meta.url);
if (isEntrypoint) {
  process.exitCode = main(process.argv.slice(2));
}
