import { useLayoutEffect, useRef, useState, useSyncExternalStore, type RefObject } from "react";
import type { CheckUnavailable } from "./check-unavailable";

// What became of the last decision a check card sent: the approval or
// decline on its way, its result, an outcome that could not be confirmed
// (traffic may have been sent), or the controller refusing it. A card is
// started over on a return to the tab and taken down when its page is left
// or its view is withheld, so the app keeps this for it: the outcome of a
// check the person decided on is never lost with the card. It is cleared
// when the card starts a new review.
// target names what the decision was for, in the card's own words, since a
// card put back no longer shows the review it was made on.
export type CheckOutcome<R> = { id: string; target: string } & (
  { kind: "running"; approve: boolean } | { kind: "unknown" } | { kind: "result"; result: R } | { kind: "unavailable"; reason: CheckUnavailable });
export type KeepCheckOutcome<R> = (next: CheckOutcome<R> | null) => void;

let nextOutcome = 0;
// A notice for an outcome is marked data-network-event with this id, so the
// Network page knows it as the same notice when its card is put back.
export function outcomeID(): string { return `outcome-${++nextOutcome}`; }

// The outcome the app keeps when it passes one in, or the card's own.
export function useCheckOutcome<R>(kept: CheckOutcome<R> | null | undefined, keep: KeepCheckOutcome<R> | undefined): [CheckOutcome<R> | null, KeepCheckOutcome<R>] {
  const [local, setLocal] = useState<CheckOutcome<R> | null>(null);
  return keep !== undefined ? [kept ?? null, keep] : [local, setLocal];
}

// Outcomes already read out to the person, and where: by the card the
// outcome arrived in, or by the Network page's own status region. Each is
// read out once, however often its card or page is put back.
const announcedBy = new Map<string, { by: "card" | "region"; at: number }>();
const listeners = new Set<() => void>();
let announcements = 0;
export function wasAnnounced(id: string): boolean { return announcedBy.has(id); }
// How long an announcement, by a card or by the region, is given to be read
// out before it counts: until then, the notice may not leave the region, and
// the announcement is taken back if what made it is taken down or can no
// longer be heard.
export const regionReadMS = 2000;
// Whether an outcome has been read out, giving the region's polite
// announcement its time first.
export function wasReadOut(id: string, now = Date.now()): boolean { return readOutIn(id, now) === 0; }
// How long until an outcome counts as read out: 0 once it does, Infinity
// while it has not been announced at all.
export function readOutIn(id: string, now = Date.now()): number {
  const record = announcedBy.get(id);
  if (record === undefined) return Infinity;
  return Math.max(0, record.at + regionReadMS - now);
}
export function noteAnnounced(id: string, by: "card" | "region"): void {
  if (announcedBy.has(id)) return;
  announcedBy.set(id, { by, at: Date.now() });
  announcements += 1;
  for (const listener of listeners) listener();
}
// A region's announcement is taken back if the region is taken down or can
// no longer be read out before it has had its time, so it is made again.
export function revokeUnheard(id: string, by: "card" | "region", now = Date.now()): boolean {
  const record = announcedBy.get(id);
  if (record === undefined || record.by !== by || now - record.at >= regionReadMS) return false;
  announcedBy.delete(id);
  announcements += 1;
  for (const listener of listeners) listener();
  return true;
}
// Hiding the browser tab cuts off whatever was still being read out, at
// that moment, however late the page's own work for it runs.
if (typeof document !== "undefined") document.addEventListener("visibilitychange", () => {
  if (document.visibilityState !== "hidden") return;
  const now = Date.now();
  let changed = false;
  for (const [id, record] of announcedBy) if (now - record.at < regionReadMS) { announcedBy.delete(id); changed = true; }
  if (!changed) return;
  announcements += 1;
  for (const listener of listeners) listener();
});
function subscribe(listener: () => void): () => void { listeners.add(listener); return () => { listeners.delete(listener); }; }
// Something inside a hidden view, an inert page, or a hidden browser tab
// cannot be read out or seen.
export function canBeHeard(el: Element | null): boolean {
  return el !== null && document.visibilityState === "visible" && el.closest("[hidden], [inert]") === null;
}

// Whether a card shows its outcome as a live notice. Only an outcome that
// arrives while the card is up is: one the card is put back with is read
// out by the Network page instead, if it has not been already. Once the page
// has read it out, the card shows it without a live role, so it is not read
// out again when its view is opened.
export function useOutcomeAnnouncement<R>(kept: CheckOutcome<R> | null, card: RefObject<HTMLElement | null>): boolean {
  useSyncExternalStore(subscribe, () => announcements);
  const [atMount] = useState(() => kept?.id);
  // With no outcome kept, the card's own notices are live as always.
  const live = kept === null || (kept.id !== atMount && announcedBy.get(kept.id)?.by !== "region");
  // Noted only in the commit that puts it in the card's live regions, and
  // only if it could be heard then: a region shown later with it already in
  // it reads nothing out, so the page reads it out instead.
  const placed = useRef(atMount);
  useLayoutEffect(() => {
    if (kept === null || kept.kind === "running" || !live || placed.current === kept.id) return;
    placed.current = kept.id;
    if (canBeHeard(card.current)) noteAnnounced(kept.id, "card");
  });
  // Taken down before it could be heard, the card takes it back.
  useLayoutEffect(() => () => { if (placed.current !== undefined) revokeUnheard(placed.current, "card"); }, []);
  return live;
}
