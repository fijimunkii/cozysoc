import { SetupRequestError } from "../setup/setup";

// Why a review, or the run of an approved review, did not happen. Every one of
// these is an answer given before an approval reached the controller, so every
// one means no check was approved and nothing was sent.
export type CheckUnavailable =
  | "not-enrolled" | "route" | "review-pending" | "invalid-target" | "selection-gone"
  | "review-ended" | "cooling-down" | "changed" | "not-run" | "session" | "unreachable" | "unknown";

export type CheckKind = "gateway" | "resolver" | "https";

// The codes are the local web service's own. It answers check_unavailable for
// several causes it does not tell apart: at the run step that includes checks
// being turned off for the controller, so that step names the possibility
// without claiming it.
export function checkUnavailable(error: unknown, step: "review" | "run"): CheckUnavailable {
  if (!(error instanceof SetupRequestError)) return "unknown";
  if (error.code === "web_session_required" || error.status === 401) return "session";
  switch (error.code) {
    case "not_enrolled": return "not-enrolled";
    case "route_unavailable": case "review_unavailable": return "route";
    case "review_pending": return "review-pending";
    case "invalid_target": return "invalid-target";
    case "invalid_selection": return "selection-gone";
    case "review_expired": case "review_changed": return "review-ended";
    case "cooldown": case "busy": return "cooling-down";
    case "precondition_failed": return "changed";
    case "controller_unavailable": return "unreachable";
    case "check_unavailable": return step === "run" ? "not-run" : "unknown";
    default: return "unknown";
  }
}

const names: Record<CheckKind, string> = { gateway: "Gateway", resolver: "DNS", https: "HTTPS" };

// event names a kept decision outcome; see CheckOutcome.
// live is false for one already read out where it first appeared.
export function CheckUnavailableNotice({ reason, check, event, live = true }: { reason: CheckUnavailable; check: CheckKind; event?: string | undefined; live?: boolean }) {
  return <p role={live ? "alert" : undefined} data-network-event={event ?? true}>{explain(reason, check)} No check was approved.</p>;
}

function explain(reason: CheckUnavailable, check: CheckKind) {
  switch (reason) {
    case "not-enrolled": return "No home network is enrolled, so there is nothing to check against. Enroll a network in setup first.";
    case "route": return "The current route and source could not be verified for this check. Confirm this Mac is on the enrolled network, then review again.";
    case "review-pending": return "An earlier review is still pending. It expires within 30 seconds; review again after that.";
    case "invalid-target": return "That address cannot be checked. Enter one numeric private IPv4 address inside the enrolled network.";
    case "selection-gone": return "That saved target is no longer available. The saved targets are being read again; choose from the current list.";
    case "review-ended": return "The review expired or changed before the decision reached the controller. Start a fresh review.";
    case "cooling-down": return "Another check is running, or the last one finished less than a minute ago. Review again in a minute.";
    case "changed": return "The reviewed check is no longer valid: its route, source or target changed. Start a fresh review.";
    case "not-run": return <>The controller did not run this check. {names[check]} checks may be turned off for this controller, which is how they start: <code>cozysoc controller checks set {check} on</code> in Terminal turns them on, and <code>cozysoc controller restart</code> applies it. The local web service cannot tell that apart from the controller not answering.</>;
    case "session": return "The browser session expired. Reopen Cozy SOC from the menu bar, then review again.";
    case "unreachable": return "The local Cozy SOC web service could not be reached.";
    default: return "A review is unavailable right now. Check that the controller is running and a network is enrolled; a pending review can take up to 30 seconds to expire.";
  }
}
