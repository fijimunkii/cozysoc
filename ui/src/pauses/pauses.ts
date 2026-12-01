import { readBoundedWebJSON } from "../web-json";

// The controller's latest pause: its most recent gap grouped with the gaps
// recorded shortly before it. A gap is a period in which the controller
// recorded none of its regular health checks; the record does not say why.
// started_at is the last check before the first of those gaps and ended_at the
// first check after the last. A check was recorded between each two grouped
// gaps. paused_ms is the time inside the gaps; two gaps can be back to back,
// with one check between them, so it is not necessarily shorter than the span
// from started_at to ended_at. truncated means the controller had dropped
// older gaps: the pause may have started earlier and included some of them.
export interface ControllerPause {
  started_at: string;
  ended_at: string;
  gap_count: number;
  paused_ms: number;
  truncated?: true;
}

// The controller's own pause record. It starts at recorded_since and starts
// again whenever the controller restarts or finds its clock reset or not advancing, so nothing from before that
// is in it. gap_count counts every gap since then. An empty record is not
// evidence of continuous observation.
export interface ControllerPauses {
  recorded_since: string;
  gap_count: number;
  last_pause?: ControllerPause;
}

const maxPauseRecordBytes = 4096;

// The caller may abort the read: the pause notice is secondary, and the caller
// bounds how long it may delay coverage or device evidence.
export async function loadControllerPausesFromWeb(signal?: AbortSignal): Promise<ControllerPauses> {
  const response = await fetch("/api/controller/pauses", { credentials: "same-origin", cache: "no-store", headers: { Accept: "application/json" }, ...(signal ? { signal } : {}) });
  if (!response.ok) {
    await response.body?.cancel().catch(() => undefined);
    throw new Error("Controller pause record is unavailable.");
  }
  return parseControllerPauses(await readBoundedWebJSON(response, maxPauseRecordBytes));
}

export function parseControllerPauses(raw: unknown): ControllerPauses {
  const value = object(raw, ["recorded_since", "gap_count"], ["last_pause"]);
  const out: ControllerPauses = { recorded_since: timestamp(value.recorded_since), gap_count: count(value.gap_count) };
  if (Object.hasOwn(value, "last_pause")) {
    const pause = object(value.last_pause, ["started_at", "ended_at", "gap_count", "paused_ms"], ["truncated"]);
    const last: ControllerPause = { started_at: timestamp(pause.started_at), ended_at: timestamp(pause.ended_at), gap_count: count(pause.gap_count), paused_ms: count(pause.paused_ms) };
    if (Object.hasOwn(pause, "truncated")) {
      if (typeof pause.truncated !== "boolean") return invalid();
      if (pause.truncated) last.truncated = true;
    }
    // The web process checks the answer against what the controller can
    // produce, at full precision. This parser checks only that the projection
    // is coherent enough to state. Times are compared in whole milliseconds
    // here. Flooring both ends never shortens a span below its own whole
    // milliseconds, and paused_ms is truncated, so paused_ms cannot exceed
    // this span. A single gap is not required to equal its span.
    const span = pauseTimeMilliseconds(last.ended_at) - pauseTimeMilliseconds(last.started_at);
    if (span <= 0 || pauseTimeMilliseconds(last.started_at) < pauseTimeMilliseconds(out.recorded_since)) return invalid();
    if (last.gap_count < 1 || last.gap_count > out.gap_count) return invalid();
    // Time inside the gaps cannot exceed the span that contains them.
    if (last.paused_ms < 1 || last.paused_ms > span) return invalid();
    // A truncated pause means older gaps were dropped, so more were recorded
    // than it groups.
    if (last.truncated && out.gap_count <= last.gap_count) return invalid();
    out.last_pause = last;
  }
  if ((out.gap_count === 0) !== (out.last_pause === undefined)) return invalid();
  return out;
}

function invalid(): never {
  throw new Error("Controller pause record is invalid.");
}

function object(value: unknown, required: string[], optional: string[] = []): Record<string, unknown> {
  if (value === null || typeof value !== "object" || Array.isArray(value)) return invalid();
  const record = value as Record<string, unknown>;
  if (required.some((key) => !Object.hasOwn(record, key)) || Object.keys(record).some((key) => !required.includes(key) && !optional.includes(key))) return invalid();
  return record;
}

function count(value: unknown): number {
  if (typeof value !== "number" || !Number.isSafeInteger(value) || value < 0) return invalid();
  return value;
}

const timestampPattern = /^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(?:\.(\d{1,9}))?Z$/;

function timestamp(value: unknown): string {
  if (typeof value !== "string" || !timestampPattern.test(value) || !Number.isFinite(pauseTimeMilliseconds(value))) return invalid();
  return value;
}

// The controller writes up to nine fractional digits. Date parsing is only
// specified for three, so the rest are dropped before parsing.
export function pauseTimeMilliseconds(value: string): number {
  const match = timestampPattern.exec(value);
  if (match === null) return Number.NaN;
  return Date.parse(`${match[1]}.${(match[2] ?? "").slice(0, 3).padEnd(3, "0")}Z`);
}
