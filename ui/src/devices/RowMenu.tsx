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
  // Where the button was when the menu was placed.
  const placedAt = useRef<{ top: number; right: number } | null>(null);
  useLayoutEffect(() => {
    if (!open || trigger.current === null) return;
    const at = trigger.current.getBoundingClientRect();
    placedAt.current = { top: at.top, right: at.right };
    const height = menu.current?.scrollHeight ?? 0;
    const roomBelow = window.innerHeight - at.bottom - 12, roomAbove = at.top - 12;
    // Below when it fits there or there is more room below; otherwise above.
    // Where neither side fits it, it scrolls within the larger one.
    const below = height <= roomBelow || roomBelow >= roomAbove;
    // Its right edge meets the button's, unless that would push it past the
    // window's left edge.
    const width = menu.current?.offsetWidth ?? 0;
    const across = at.right - width < 8 ? { left: 8 } : { right: Math.max(8, window.innerWidth - at.right) };
    setPlace({ position: "fixed", ...across, maxHeight: Math.max(48, below ? roomBelow : roomAbove), overflowY: "auto",
      ...(below ? { top: at.bottom + 4 } : { bottom: window.innerHeight - at.top + 4 }) });
  }, [open, trigger]);

  useEffect(() => {
    if (!open) return;
    // Focus must not scroll the table behind it: a scroll closes the menu.
    menu.current?.querySelector<HTMLButtonElement>("[role=menuitem]:not(:disabled)")?.focus({ preventScroll: true });
    const outside = (event: MouseEvent) => {
      const target = event.target as Node;
      if (!menu.current?.contains(target) && !trigger.current?.contains(target)) setOpen(false);
    };
    // Scrolling the page or the table, or resizing the window, can move the
    // button away from the menu; then it closes. A scroll that leaves the
    // button where it was, or one inside the menu, does not.
    const moved = (event: Event) => {
      if (event.target instanceof Node && menu.current?.contains(event.target)) return;
      const at = trigger.current?.getBoundingClientRect();
      const was = placedAt.current;
      if (at === undefined || was === null || Math.abs(at.top - was.top) > 1 || Math.abs(at.right - was.right) > 1 || event.type === "resize") {
        // Keyboard focus in the closing menu goes back to its button.
        const focused = menu.current?.contains(document.activeElement) === true;
        setOpen(false);
        if (focused) trigger.current?.focus({ preventScroll: true });
      }
    };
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
    const move = (to: number) => { event.preventDefault(); entries[(to + entries.length) % entries.length]?.focus({ preventScroll: true }); };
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
// to where it was opened from, or to fallback if that is gone; Tab stays
// inside.
export function FixDialog({ labelledBy, onClose, fallback, busy = false, children }: { labelledBy: string; onClose: () => void; fallback?: RefObject<HTMLElement | null>; busy?: boolean; children: ReactNode }) {
  // While a change is being applied the dialog stays open, so its outcome
  // is shown where it was asked for.
  const close = () => { if (!busy) onClose(); };
  const box = useRef<HTMLDivElement>(null);
  const opener = useRef<Element | null>(null);
  useEffect(() => {
    opener.current = document.activeElement;
    box.current?.querySelector<HTMLElement>("h2[tabindex]")?.focus();
    return () => {
      // An opener a filter has since hidden cannot take focus.
      if (opener.current instanceof HTMLElement && opener.current.isConnected && opener.current.closest("[hidden]") === null) opener.current.focus();
      else fallback?.current?.focus();
    };
  }, [fallback]);
  // Focus stays in the dialog: a control removed by a refresh would leave it
  // on the page body, and the page behind must not take it.
  useEffect(() => {
    const keep = () => { if (box.current !== null && !box.current.contains(document.activeElement)) box.current.focus(); };
    const observer = new MutationObserver(keep);
    if (box.current !== null) observer.observe(box.current, { childList: true, subtree: true, attributes: true, attributeFilter: ["disabled"] });
    const outside = (event: FocusEvent) => { if (event.target instanceof Node && !box.current?.contains(event.target)) keep(); };
    document.addEventListener("focusin", outside);
    return () => { observer.disconnect(); document.removeEventListener("focusin", outside); };
  }, []);
  function onKeyDown(event: KeyboardEvent<HTMLDivElement>): void {
    if (event.key === "Escape") { event.preventDefault(); close(); return; }
    if (event.key !== "Tab") return;
    const focusable = [...(box.current?.querySelectorAll<HTMLElement>("button:not(:disabled), select:not(:disabled), input:not(:disabled), [tabindex='0']") ?? [])];
    const first = focusable[0], last = focusable[focusable.length - 1];
    if (first === undefined || last === undefined) { event.preventDefault(); return; }
    const at = focusable.indexOf(document.activeElement as HTMLElement);
    // From a heading or other untabbable element, Tab goes to the first
    // control and Shift+Tab to the last; at either end it wraps.
    if (at === -1) { event.preventDefault(); (event.shiftKey ? last : first).focus(); }
    else if (event.shiftKey && at === 0) { event.preventDefault(); last.focus(); }
    else if (!event.shiftKey && at === focusable.length - 1) { event.preventDefault(); first.focus(); }
  }
  return <div className="fix-dialog-backdrop" onMouseDown={(event) => { if (event.target === event.currentTarget) close(); }}>
    <div ref={box} className="fix-dialog" role="dialog" aria-modal="true" aria-labelledby={labelledBy} tabIndex={-1} onKeyDown={onKeyDown}>
      {children}
      <button type="button" className="quiet-button fix-dialog-close" disabled={busy} onClick={close}>Close</button>
    </div>
  </div>;
}
