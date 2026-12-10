// Small, dependency-free scales for the hand-drawn SVG charts.

// A linear map from a domain onto a range. A zero-width domain maps every
// value to the range's middle rather than dividing by zero.
export function linear(domain: readonly [number, number], range: readonly [number, number]): (value: number) => number {
  const [d0, d1] = domain, [r0, r1] = range;
  if (d1 === d0) return () => (r0 + r1) / 2;
  return (value) => r0 + ((value - d0) / (d1 - d0)) * (r1 - r0);
}

// A round upper bound for a value axis that starts at zero, with its ticks:
// steps of 1, 2, 2.5 or 5 times a power of ten, at most about `count` steps.
export function niceTicks(max: number, count = 4): { max: number; ticks: number[] } {
  if (!Number.isFinite(max) || max <= 0) return { max: 1, ticks: [0, 0.5, 1] };
  const rough = max / count;
  const power = 10 ** Math.floor(Math.log10(rough));
  const step = [1, 2, 2.5, 5, 10].map((m) => m * power).find((s) => s >= rough) ?? 10 * power;
  const top = Math.ceil(max / step - 1e-9) * step;
  const ticks: number[] = [];
  for (let v = 0; v <= top + step / 2; v += step) ticks.push(Number(v.toPrecision(12)));
  return { max: Number(top.toPrecision(12)), ticks };
}

const minute = 60_000;
const hour = 60 * minute;
const steps = [5 * minute, 10 * minute, 15 * minute, 30 * minute, hour, 2 * hour, 3 * hour, 6 * hour, 12 * hour, 24 * hour];

// Round local-time ticks inside [from, to] (ms since the epoch), at most
// `count` of them.
export function timeTicks(from: number, to: number, count = 5): number[] {
  if (!(to > from)) return [from];
  const step = steps.find((s) => (to - from) / s <= count) ?? 24 * hour;
  // Align to the step in local time, using the zone offset at `from`.
  const offset = new Date(from).getTimezoneOffset() * minute;
  const first = Math.ceil((from - offset) / step) * step + offset;
  const out: number[] = [];
  for (let t = first; t <= to; t += step) out.push(t);
  return out;
}

// A tick label in local time: the time of day, or the date for a tick at
// local midnight when the window spans more than one day.
export function timeLabel(at: number, from: number, to: number): string {
  const d = new Date(at);
  const sameDay = new Date(from).toDateString() === new Date(to).toDateString();
  if (!sameDay && d.getHours() === 0 && d.getMinutes() === 0) return new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric" }).format(d);
  return new Intl.DateTimeFormat(undefined, d.getMinutes() === 0 && !sameDay ? { hour: "numeric" } : { hour: "numeric", minute: "2-digit" }).format(d);
}

// Ticks whose labels fit inside the plot: none within `edge` px of either end.
export function fittingTicks(ticks: readonly number[], x: (t: number) => number, left: number, right: number, edge = 26): number[] {
  return ticks.filter((t) => x(t) >= left + edge && x(t) <= right - edge);
}

export function fullTime(at: number): string {
  return new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" }).format(new Date(at));
}

// Milliseconds with a precision that suits their size: two significant
// digits below 10 ms, so a sub-millisecond time never reads as zero.
export function formatMs(ms: number): string {
  if (ms === 0) return "0 ms";
  if (ms < 10) return `${Number(ms.toPrecision(2))} ms`;
  return `${Math.round(ms).toLocaleString()} ms`;
}

// An axis tick at the precision of the axis' step, so distinct ticks never
// print alike.
export function tickLabel(value: number, step: number): string {
  if (value === 0) return "0";
  const mantissa = step / 10 ** Math.floor(Math.log10(step) + 1e-9);
  const decimals = Math.max(0, Math.ceil(-Math.log10(step) - 1e-9) + (Math.abs(mantissa - 2.5) < 1e-6 ? 1 : 0));
  return value.toFixed(Math.min(decimals, 20));
}

// A time with its zone's short name, for text that must not be ambiguous
// across a daylight-saving change.
export function zonedTime(at: number): string {
  return new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" }).format(new Date(at)) + " " +
    (new Intl.DateTimeFormat(undefined, { timeZoneName: "short" }).formatToParts(new Date(at)).find((p) => p.type === "timeZoneName")?.value ?? "");
}
