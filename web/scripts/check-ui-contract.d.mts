export interface UIContract {
  version: number;
  stable: Set<string>;
  internal: Set<string>;
  scopes: Map<string, Set<string>>;
  reservedPrefixes: string[];
  /** Optional per-slot metadata (`since`, `context`) from `uiSlots`. */
  uiSlots: Map<string, { since?: number; context?: string[] }>;
}

export interface Reference {
  name: string;
  kind: "attribute" | "variable";
  line: number;
  column: number;
}

export interface Violation extends Reference {
  file: string;
  code: "internal" | "dynamic" | "unregistered" | "wrong_scope";
  message: string;
}

export interface CliOptions {
  paths: string[];
  allow: string[];
  contract: string;
  context: "workspace" | "plugin-page" | undefined;
  json: boolean;
  help: boolean;
}

export const WEB_ROOT: string;
export const REPO_ROOT: string;
export const DEFAULT_CONTRACT_PATH: string;
export function loadContract(contractPath?: string): UIContract;
export function buildAllowList(entries: string[]): (name: string) => boolean;
export function findReferences(text: string, filePath?: string): Reference[];
export function contextOf(filePath: string): "workspace" | "plugin-page";
export function classify(
  ref: Reference,
  contract: UIContract,
  isAllowed?: (name: string) => boolean,
  context?: "workspace" | "plugin-page",
): { code: Violation["code"]; message: string } | null;
export function scanPaths(
  targets: string[],
  contract: UIContract,
  isAllowed?: (name: string) => boolean,
  forcedContext?: "workspace" | "plugin-page",
): { scanned: string[]; violations: Violation[] };
export function defaultTargets(repoRoot?: string): string[];
export function parseArgs(argv: string[]): CliOptions;
export function main(
  argv: string[],
  io?: { stdout?: (s: string) => void; stderr?: (s: string) => void },
): number;
