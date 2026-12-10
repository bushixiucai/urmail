import type { ReactNode } from "react";
import { ExtensionErrorBoundary } from "./error-boundary";

export interface ExtensionNodeListProps {
  /**
   * Result of an extension filter that yields `ReactNode[]`. Anything that is
   * not an array is ignored, so a misbehaving filter cannot break rendering.
   */
  nodes: unknown;
  /** Diagnostic label, usually `filter:<hook name>`. */
  namespace: string;
  /** Retries failed nodes when this value changes (for example the selected item id). */
  resetKey?: unknown;
}

/**
 * Renders the ReactNode array produced by an extension filter with one error
 * boundary per node: a throwing contribution disappears on its own while the
 * core UI and the other contributions keep rendering.
 */
export function ExtensionNodeList({
  nodes,
  namespace,
  resetKey,
}: ExtensionNodeListProps) {
  if (!Array.isArray(nodes) || nodes.length === 0) {
    return null;
  }
  return (
    <>
      {(nodes as ReactNode[]).map((node, index) => (
        <ExtensionErrorBoundary
          key={index}
          namespace={namespace}
          resetKey={resetKey}
        >
          {node}
        </ExtensionErrorBoundary>
      ))}
    </>
  );
}
