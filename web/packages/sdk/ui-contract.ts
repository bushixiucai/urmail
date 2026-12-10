/**
 * The UI contract version this core build implements.
 *
 * The contract is the stable UI surface core promises to extensions: the
 * `data-um-*` attributes and `--um-*` / `--brand-*` CSS variables listed in
 * `sdk/UI_CONTRACT.md` (machine-readable: `sdk/ui-contract.json`).
 *
 * Extensions declare the minimum version they were written against in
 * `compatibility.ui_contract` (an integer, defaulting to 1). Core only ever
 * adds items within a version; removing or re-purposing an item bumps this
 * constant. It is read-only: nothing at runtime may change it.
 */
export const CurrentUIContract = 1 as const;

/** UI contract version assumed when an extension does not declare one. */
export const DefaultUIContract = 1 as const;

/** Where an extension descriptor may carry its declared UI contract. */
export interface UIContractDeclaration {
  /** Mirrors `manifest.compatibility`. */
  compatibility?: { ui_contract?: unknown } | null;
  /** Flat alias of `compatibility.ui_contract`. */
  ui_contract?: unknown;
}

/**
 * Reads the declared contract version. `compatibility.ui_contract` wins over
 * the flat alias; an undeclared version is `DefaultUIContract`. Returns `null`
 * when a value is declared but is not a positive integer.
 */
export function declaredUIContract(
  declaration: UIContractDeclaration,
): number | null {
  const raw = declaration.compatibility?.ui_contract ?? declaration.ui_contract;
  if (raw === undefined || raw === null) return DefaultUIContract;
  if (typeof raw !== "number" || !Number.isInteger(raw) || raw < 1) {
    return null;
  }
  return raw;
}

export type UIContractCheck =
  | { compatible: true; declared: number }
  | {
      compatible: false;
      declared: number | null;
      reason: "unsupported_version" | "invalid_declaration";
    };

/** Whether an extension's declared contract can run on this core build. */
export function checkUIContract(
  declaration: UIContractDeclaration,
): UIContractCheck {
  const declared = declaredUIContract(declaration);
  if (declared === null) {
    return { compatible: false, declared, reason: "invalid_declaration" };
  }
  if (declared > CurrentUIContract) {
    return { compatible: false, declared, reason: "unsupported_version" };
  }
  return { compatible: true, declared };
}

export class IncompatibleUIContractError extends Error {
  readonly declared: number | null;
  readonly current: number;
  constructor(namespace: string, check: UIContractCheck) {
    const declared = check.declared;
    super(
      check.compatible
        ? `${namespace} is compatible with UI contract ${CurrentUIContract}`
        : check.reason === "invalid_declaration"
          ? `${namespace} declares an invalid compatibility.ui_contract`
          : `${namespace} requires UI contract ${String(declared)}, but this core provides ${CurrentUIContract}`,
    );
    this.name = "IncompatibleUIContractError";
    this.declared = declared;
    this.current = CurrentUIContract;
  }
}
