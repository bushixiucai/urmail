import {
  createContext,
  useContext,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import {
  defaultHookRegistry,
  HookRegistry,
  type FilterValidator,
} from "./registry";

const HookRegistryContext = createContext<HookRegistry>(defaultHookRegistry);

export function HookRegistryProvider({
  registry = defaultHookRegistry,
  children,
}: {
  registry?: HookRegistry;
  children: ReactNode;
}) {
  return (
    <HookRegistryContext.Provider value={registry}>
      {children}
    </HookRegistryContext.Provider>
  );
}

export function useHookRegistry(): HookRegistry {
  const registry = useContext(HookRegistryContext);
  useSyncExternalStore(
    registry.subscribe,
    registry.getVersion,
    registry.getVersion,
  );
  return registry;
}

export function useFilteredValue<T>(
  hookName: string,
  initialValue: T,
  ...args: unknown[]
): T {
  const registry = useHookRegistry();
  return registry.applyFilters<T>(hookName, initialValue, ...args);
}

/** `useFilteredValue` whose result must satisfy `validate` (else `initialValue`). */
export function useFilteredValueChecked<T>(
  hookName: string,
  initialValue: T,
  validate: FilterValidator<T>,
  ...args: unknown[]
): T {
  const registry = useHookRegistry();
  return registry.applyFiltersChecked<T>(
    hookName,
    initialValue,
    validate,
    ...args,
  );
}
