import { useCallback, useLayoutEffect, useState } from "react";

// The rendered width of an element, followed as it resizes. Before layout,
// and where ResizeObserver is missing (as in tests), it is `fallback`. The
// returned ref is a callback, so an element that appears later (as when a
// chart first renders empty) is measured too.
export function useWidth<T extends HTMLElement>(fallback: number) {
  const [element, setElement] = useState<T | null>(null);
  const [width, setWidth] = useState(fallback);
  const ref = useCallback((node: T | null) => setElement(node), []);
  useLayoutEffect(() => {
    if (element === null) return;
    const measure = () => {
      const next = Math.round(element.getBoundingClientRect().width);
      if (next > 0) setWidth(next);
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, [element]);
  return [ref, width] as const;
}
