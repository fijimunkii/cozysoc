import { useEffect, useId, useLayoutEffect, useRef, useState, type CSSProperties, type KeyboardEvent, type ReactNode, type RefObject } from "react";

export type RowMenuItem = { label: string; onSelect: () => void; disabled?: boolean };

// A record's menu: a "⋯" button, or a right-click on its row, opens a short
// list of actions. Arrow keys move through it, Escape or Tab closes it, and
// focus returns to the button.
export function RowMenu({ label, items, open, setOpen, trigger }: {
  label: string;
  items: RowMenuItem[];
  open: boolean;
  setOpen: (open: boolean) => void;
  trigger: RefObject<HTMLButtonElement | null>;
}) {
  const menu = useRef<HTMLDivElement>(null);
  const id = useId();
  // The menu is placed against the window, under its button, so a scrolling
  // table cannot clip it; it flips above the button near the bottom edge.
  const [place, setPlace] = useState<CSSProperties>({});
  useLayoutEffect(() => {
    if (!open || trigger.current === null) return;
    const at = trigger.current.getBoundingClientRect();
    const height = menu.current?.offsetHeight ?? 0;
    const below = at.bottom + 4 + height <= window.innerHeight;
    setPlace({ position: "fixed", right: Math.max(8, window.innerWidth - at.right), ...(below ? { top: at.bottom + 4 } : { bottom: window.innerHeight - at.top + 4 }) });
  }, [open, trigger]);

  useEffect(() => {
    if (!open) return;
    menu.current?.querySelector<HTMLButtonElement>("[role=menuitem]:not(:disabled)")?.focus();
    const outside = (event: MouseEvent) => {
      const target = event.target as Node;
      if (!menu.current?.contains(target) && !trigger.current?.contains(target)) setOpen(false);
    };
    const moved = () => setOpen(false);
    document.addEventListener("mousedown", outside);
    window.addEventListener("resize", moved);
    window.addEventListener("scroll", moved, true);
    return () => { document.removeEventListener("mousedown", outside); window.removeEventListener("resize", moved); window.removeEventListener("scroll", moved, true); };
  }, [open, setOpen, trigger]);

  function close(returnFocus: boolean): void {
    setOpen(false);
    if (returnFocus) trigger.current?.focus();
  }

  function onKeyDown(event: KeyboardEvent<HTMLDivElement>): void {
    const entries = [...(menu.current?.querySelectorAll<HTMLButtonElement>("[role=menuitem]:not(:disabled)") ?? [])];
    const at = entries.indexOf(document.activeElement as HTMLButtonElement);
    const move = (to: number) => { event.preventDefault(); entries[(to + entries.length) % entries.length]?.focus(); };
    if (event.key === "ArrowDown") move(at + 1);
    else if (event.key === "ArrowUp") move(at - 1);
    else if (event.key === "Home") move(0);
    else if (event.key === "End") move(entries.length - 1);
    else if (event.key === "Escape") { event.preventDefault(); close(true); }
    else if (event.key === "Tab") close(false);
  }

  return <span className="row-menu">
    <button ref={trigger} type="button" className="row-menu-button" aria-label={label} aria-haspopup="menu" aria-expanded={open} aria-controls={open ? id : undefined}
      onClick={() => setOpen(!open)}><span aria-hidden="true">⋯</span></button>
    {open ? <div ref={menu} id={id} role="menu" aria-label={label} className="row-menu-list" style={place} onKeyDown={onKeyDown}>
      {items.map((item) => <button key={item.label} type="button" role="menuitem" disabled={item.disabled} onClick={() => { close(true); item.onSelect(); }}>{item.label}</button>)}
    </div> : null}
  </span>;
}

// A modal over the page for one record's fix. Escape or Close returns focus
// to where it was opened from; Tab stays inside.
export function FixDialog({ labelledBy, onClose, children }: { labelledBy: string; onClose: () => void; children: ReactNode }) {
  const box = useRef<HTMLDivElement>(null);
  const opener = useRef<Element | null>(null);
  useEffect(() => {
    opener.current = document.activeElement;
    box.current?.querySelector<HTMLElement>("h2[tabindex]")?.focus();
    return () => { if (opener.current instanceof HTMLElement && opener.current.isConnected) opener.current.focus(); };
  }, []);
  function onKeyDown(event: KeyboardEvent<HTMLDivElement>): void {
    if (event.key === "Escape") { event.preventDefault(); onClose(); return; }
    if (event.key !== "Tab") return;
    const focusable = [...(box.current?.querySelectorAll<HTMLElement>("button:not(:disabled), select:not(:disabled), input:not(:disabled), [tabindex='0']") ?? [])];
    const first = focusable[0], last = focusable[focusable.length - 1];
    if (first === undefined || last === undefined) return;
    if (event.shiftKey && (document.activeElement === first || !box.current?.contains(document.activeElement))) { event.preventDefault(); last.focus(); }
    else if (!event.shiftKey && document.activeElement === last) { event.preventDefault(); first.focus(); }
  }
  return <div className="fix-dialog-backdrop" onMouseDown={(event) => { if (event.target === event.currentTarget) onClose(); }}>
    <div ref={box} className="fix-dialog" role="dialog" aria-modal="true" aria-labelledby={labelledBy} onKeyDown={onKeyDown}>
      <button type="button" className="quiet-button fix-dialog-close" onClick={onClose}>Close</button>
      {children}
    </div>
  </div>;
}
