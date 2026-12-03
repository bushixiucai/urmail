import { useState } from "react";

/** Keys include mailbox and generation so a recycled IMAP UID cannot inherit selection. */
export function useRangeSelection(keys: string[]) {
  const [selected, setSelected] = useState(new Set<string>());
  const [anchor, setAnchor] = useState<string | null>(null);

  function toggle(key: string, range = false) {
    const start = anchor === null ? -1 : keys.indexOf(anchor);
    const end = keys.indexOf(key);
    if (end < 0) return;
    setSelected((previous) => {
      const next = new Set(previous);
      if (range && start >= 0) {
        for (const value of keys.slice(
          Math.min(start, end),
          Math.max(start, end) + 1,
        ))
          next.add(value);
      } else if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
    setAnchor(key);
  }
  function clear() {
    setSelected(new Set());
    setAnchor(null);
  }
  return {
    selected,
    toggle,
    selectAll: () => setSelected(new Set(keys)),
    clear,
    setSelected,
  };
}
