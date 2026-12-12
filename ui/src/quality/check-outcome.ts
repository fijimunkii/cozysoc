import { useState } from "react";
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
