import { pauseTimeMilliseconds, type ControllerPauses } from "./pauses";
import "./pauses.css";

// The status region is rendered for every value of pauses, empty unless the
// live read failed. A live region is only announced when its contents change
// after it is already on the page, so the caller keeps this component mounted
// wherever the notice could appear, including before the first read answers.
//
// undefined: no live pause read applies (loading, stale, demo, or a caller
// without one), so nothing is said. null: the live read failed, which is stated
// because a missing notice must not read as continuous observation. A record
// with no gap shows nothing: the record does not reach back before the
// controller started, so its emptiness is not turned into a continuity claim.
//
// What the record establishes is only that the controller recorded none of its
// regular health checks for a period. It does not establish why: the computer
// may have slept, the controller may not have been scheduled, or it may have
// been unable to read its clock while it ran. The copy states the first and
// leaves the cause open, naming sleep as one cause among those. Grouped gaps
// can be back to back, with a single check between them, so the copy says that
// checks were recorded between the gaps and nothing about how much of the
// period the gaps cover.
//
// timeZone and locale are the viewer's unless a caller fixes them.
export function ObservationPauseNotice({ pauses, timeZone, locale }: { pauses: ControllerPauses | null | undefined; timeZone?: string; locale?: string }) {
  const pause = pauses?.last_pause;
  const time = (value: string) => <PauseTime value={value} timeZone={timeZone} locale={locale} />;
  return (
    <>
      <div className="observation-pause-status" role="status">
        {pauses === null ? <p className="observation-pause-unavailable">Cozy SOC could not read its controller&apos;s record of gaps in its health checks. Do not take that as continuous observation; refresh evidence to try again.</p> : null}
      </div>
      {pauses && pause ? (
        <section className="product-card observation-pause" aria-labelledby="observation-pause-title">
          <p className="eyebrow">Gap in health checks</p>
          {pause.gap_count === 1 ? (
            <>
              <h2 id="observation-pause-title">Cozy SOC recorded none of its regular health checks for {formatPauseDuration(pause.paused_ms)}</h2>
              <p>Cozy SOC&apos;s controller records a health check every few seconds. It recorded none between {time(pause.started_at)} and {time(pause.ended_at)}, {formatPauseDuration(pause.paused_ms)}.</p>
            </>
          ) : (
            <>
              <h2 id="observation-pause-title">Cozy SOC recorded {pause.gap_count} gaps in its regular health checks, {formatPauseDuration(pause.paused_ms)} in all</h2>
              <p>Cozy SOC&apos;s controller records a health check every few seconds. Between {time(pause.started_at)} and {time(pause.ended_at)} it recorded {pause.gap_count} gaps in those checks, {formatPauseDuration(pause.paused_ms)} in all. Health checks were recorded between the gaps.</p>
            </>
          )}
          <p>The record does not say why. A sleeping computer is one cause; others are the controller being held up, or being unable to read its clock. Cozy SOC may have missed activity in this period, so a device or change that came and went then may be absent from what it shows. This is a record about Cozy SOC&apos;s own controller, not a measurement of your network, and some evidence may still have been recorded during it.</p>
          <p>Refresh evidence to see what is visible now.</p>
          <p className="observation-pause-record">
            Recorded by the running controller since {time(pauses.recorded_since)}. The record starts again whenever the controller restarts or finds its clock reset or not advancing, so gaps from before that are not in it.
            {recordedInAll(pauses.gap_count, pause.gap_count, pause.truncated === true)}
            {" "}Times are shown on this computer&apos;s current clock and move if that clock is changed.
          </p>
        </section>
      ) : null}
    </>
  );
}

// The total is given when it exceeds the gaps shown. Once the controller has
// dropped older gaps, the ones it dropped may belong to this period, so the
// rest of the total is not said to have come before it.
function recordedInAll(total: number, shown: number, truncated: boolean): string | null {
  if (truncated) return ` Since then it has recorded ${total} gaps in all. The controller keeps only its most recent gaps and had dropped older ones, so this period may have started earlier and some of the other gaps may belong to it.`;
  if (total <= shown) return null;
  return ` Since then it has recorded ${total} gaps in all; ${total - shown} of them came before ${shown === 1 ? "this one" : "these"}.`;
}

// Stated as approximate: the bounds are the controller checks either side of a
// gap, a couple of seconds apart from whatever caused it. Each scale rounds the original value
// once; rounding to seconds and then again to minutes would turn 89.6 seconds
// into two minutes.
export function formatPauseDuration(milliseconds: number): string {
  const unit = (value: number, name: string) => `${value} ${name}${value === 1 ? "" : "s"}`;
  if (milliseconds < 59_500) return `about ${unit(Math.max(1, Math.round(milliseconds / 1000)), "second")}`;
  const minutes = Math.round(milliseconds / 60_000);
  if (minutes < 60) return `about ${unit(minutes, "minute")}`;
  if (minutes < 48 * 60) {
    const hours = Math.floor(minutes / 60), rest = minutes % 60;
    return `about ${unit(hours, "hour")}${rest === 0 ? "" : ` ${unit(rest, "minute")}`}`;
  }
  const hours = Math.round(milliseconds / 3_600_000), days = Math.floor(hours / 24), rest = hours % 24;
  return `about ${unit(days, "day")}${rest === 0 ? "" : ` ${unit(rest, "hour")}`}`;
}

// The zone abbreviation is part of every time. Across a daylight-saving change
// the two ends of a pause can share the same wall-clock reading, and only the
// zone tells them apart.
function PauseTime({ value, timeZone, locale }: { value: string; timeZone: string | undefined; locale: string | undefined }) {
  return <time dateTime={value}>{new Intl.DateTimeFormat(locale, { dateStyle: "medium", timeStyle: "long", ...(timeZone ? { timeZone } : {}) }).format(new Date(pauseTimeMilliseconds(value)))}</time>;
}
