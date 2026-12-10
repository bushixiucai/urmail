import { createContext, useContext } from "react";

export interface BuiltinAccess {
  tasks: boolean;
  notes: boolean;
}

export const BuiltinAccessContext = createContext<BuiltinAccess>({
  tasks: true,
  notes: true,
});
export const useBuiltinAccess = () => useContext(BuiltinAccessContext);

export function canOpenBuiltin(access: BuiltinAccess, path = ""): boolean {
  const app = path.split(/[/?#]/)[2];
  return app === "tasks" || app === "notes" ? access[app] : true;
}
