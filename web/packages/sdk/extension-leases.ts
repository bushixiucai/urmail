/**
 * Extension namespace leases.
 *
 * A lease represents the right of one loaded extension namespace
 * (`plugin:<id>` / `theme:<id>`) to register hooks, regions, templates and to
 * call the extension API. The host acquires a lease before importing an
 * extension module and revokes it when the extension is unloaded or when its
 * load times out / fails. Because a dynamic `import()` cannot be cancelled, a
 * module that finishes executing late (after its lease was revoked) can no
 * longer register anything: every registration path checks the lease.
 *
 * The `generation` is a monotonically increasing token identifying the load
 * run that created the lease, so a stale run can never revive a lease that
 * belongs to a newer run of the same namespace.
 */

export interface ExtensionLease {
  readonly namespace: string;
  readonly generation: number;
  isActive(): boolean;
  revoke(): void;
}

/** Extension namespaces must look like `plugin:<id>` or `theme:<id>`. */
const EXTENSION_NAMESPACE_RE =
  /^(plugin|theme):[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/;

const activeLeases = new Map<string, ExtensionLease>();

export function isExtensionNamespace(namespace: string): boolean {
  return EXTENSION_NAMESPACE_RE.test(namespace);
}

export function isThemeNamespace(namespace: string): boolean {
  return namespace.startsWith("theme:");
}

export function acquireExtensionLease(
  namespace: string,
  generation: number,
): ExtensionLease {
  if (!isExtensionNamespace(namespace)) {
    throw new Error(`Invalid extension namespace: ${namespace}`);
  }
  // A new lease for the same namespace supersedes (revokes) the previous one.
  activeLeases.get(namespace)?.revoke();

  let active = true;
  const lease: ExtensionLease = {
    namespace,
    generation,
    isActive: () => active,
    revoke: () => {
      active = false;
      if (activeLeases.get(namespace) === lease) {
        activeLeases.delete(namespace);
      }
    },
  };
  activeLeases.set(namespace, lease);
  return lease;
}

export function getExtensionLease(
  namespace: string,
): ExtensionLease | undefined {
  return activeLeases.get(namespace);
}

export function listLeasedNamespaces(): string[] {
  return Array.from(activeLeases.keys());
}

export function revokeExtensionLease(namespace: string): void {
  activeLeases.get(namespace)?.revoke();
}

export function revokeAllExtensionLeases(): void {
  for (const lease of Array.from(activeLeases.values())) {
    lease.revoke();
  }
}

/** True when a lease for `namespace` is currently held by a loaded/loading extension. */
export function isNamespaceLeased(namespace: string): boolean {
  return activeLeases.get(namespace)?.isActive() ?? false;
}

export type HookRegistrationKind = "filter" | "action";

const TEMPLATE_HOOK_PREFIX = "theme.template:";

/**
 * Decides whether an extension may register `hookName` under `namespace`.
 *
 * Rules:
 * - the namespace must be `plugin:<id>` or `theme:<id>` (reserved namespaces
 *   such as `core`, `urmail*` or `theme.template*` are therefore rejected);
 * - when a lease is supplied it must still be active; when `lease` is
 *   `undefined` the namespace must be currently leased by the loader; `null`
 *   means "unbound context" (unit tests / host-created contexts) and skips
 *   the active-set check while keeping the format and template rules;
 * - `theme.template:*` filters may only be registered by `theme:` namespaces.
 *
 * Rejections are logged with `console.warn` and never throw.
 */
export function checkExtensionHookRegistration(
  kind: HookRegistrationKind,
  hookName: string,
  namespace: string,
  lease?: ExtensionLease | null,
): boolean {
  if (typeof namespace !== "string" || !isExtensionNamespace(namespace)) {
    console.warn(
      `[sdk/extension] Rejected ${kind} "${hookName}": namespace "${String(namespace)}" is reserved or malformed (expected plugin:<id> or theme:<id>).`,
    );
    return false;
  }
  if (lease) {
    if (lease.namespace !== namespace || !lease.isActive()) {
      return false;
    }
  } else if (lease === undefined && !isNamespaceLeased(namespace)) {
    console.warn(
      `[sdk/extension] Rejected ${kind} "${hookName}": namespace "${namespace}" is not a currently loaded extension.`,
    );
    return false;
  }
  if (
    typeof hookName === "string" &&
    hookName.startsWith(TEMPLATE_HOOK_PREFIX) &&
    !isThemeNamespace(namespace)
  ) {
    console.warn(
      `[sdk/extension] Rejected ${kind} "${hookName}" from "${namespace}": template hooks are reserved for theme namespaces.`,
    );
    return false;
  }
  return true;
}
