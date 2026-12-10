import { useId, useState, type KeyboardEvent } from "react";

import { fittingTicks, fullTime, linear, niceTicks, timeLabel, timeTicks } from "./scale";
import { useWidth } from "./useWidth";
import "./charts.css";

export interface BarSeries {
  key: string;
  label: string;
  // The series' categorical slot, in fixed order: 1 or 2.
  slot: 1 | 2;
}

export interface TimeBucket {
  from: number;
  to: number;
  counts: Record<string, number>;
}

// Bucket events into `count` equal spans of [from, to), by series key.
// Events outside the window are left out.
export function bucketEvents(events: readonly { at: number; series: string }[], from: number, to: number, count: number): TimeBucket[] {
  const span = (to - from) / count;
  const buckets: TimeBucket[] = Array.from({ length: count }, (_, i) => ({ from: from + i * span, to: from + (i + 1) * span, counts: {} }));
  for (const e of events) {
    if (!(e.at >= from && e.at <= to)) continue;
    const bucket = buckets[Math.min(count - 1, Math.floor((e.at - from) / span))]!;
    bucket.counts[e.series] = (bucket.counts[e.series] ?? 0) + 1;
  }
  return buckets;
}

const margin = { left: 34, right: 12, top: 10, bottom: 24 };

// Columns of counts over local time, stacked by series in fixed order. A
// span the data does not cover (as before the oldest item of a bounded
// list) is shaded and labeled, not drawn as zero.
export function StackedTimeBars({ title, windowLabel, series, buckets, unknownBefore, unknownLabel = "Not in the list", height = 150 }: {
  title: string; windowLabel: string; series: readonly BarSeries[]; buckets: readonly TimeBucket[];
  unknownBefore?: number | undefined; unknownLabel?: string; height?: number;
}) {
  const [wrap, width] = useWidth<HTMLDivElement>(640);
  const [active, setActive] = useState<number | null>(null);
  const titleID = useId();
  if (buckets.length === 0) return null;
  const from = buckets[0]!.from, to = buckets[buckets.length - 1]!.to;
  const total = (b: TimeBucket) => series.reduce((n, s) => n + (b.counts[s.key] ?? 0), 0);
  const { max, ticks } = niceTicks(Math.max(1, ...buckets.map(total)), 3);
  const plotBottom = height - margin.bottom;
  const x = linear([from, to], [margin.left, width - margin.right]);
  const y = linear([0, max], [plotBottom, margin.top]);
  const slot = (x(buckets[0]!.to) - x(buckets[0]!.from));
  const barWidth = Math.max(2, Math.min(24, slot - 2));
  const integerTicks = ticks.filter((t) => Number.isInteger(t));
  const sums = series.map((s) => buckets.reduce((n, b) => n + (b.counts[s.key] ?? 0), 0));
  const summary = `${windowLabel}: ${series.map((s, i) => `${sums[i]} ${s.label.toLowerCase()}`).join(", ")}.${unknownBefore !== undefined && unknownBefore > from ? ` Before ${fullTime(unknownBefore)} the list may be incomplete.` : ""}`;
  const onKey = (event: KeyboardEvent<HTMLDivElement>) => {
    const last = buckets.length - 1;
    const next = event.key === "ArrowRight" ? Math.min(last, (active ?? -1) + 1) : event.key === "ArrowLeft" ? Math.max(0, (active ?? last + 1) - 1)
      : event.key === "Home" ? 0 : event.key === "End" ? last : event.key === "Escape" ? null : undefined;
    if (next === undefined) return;
    event.preventDefault();
    setActive(next);
  };
  const focus = active === null ? undefined : buckets[active];
  const describe = (b: TimeBucket) => `${fullTime(b.from)} to ${new Intl.DateTimeFormat(undefined, { timeStyle: "short" }).format(new Date(b.to))}: ${series.map((s) => `${b.counts[s.key] ?? 0} ${s.label.toLowerCase()}`).join(", ")}`;

  return <figure className="chart" aria-labelledby={titleID}>
    <figcaption id={titleID} className="chart-title">{title} <span className="chart-window">· {windowLabel}</span></figcaption>
    <div ref={wrap} className="chart-frame" tabIndex={0} role="group" aria-label={`${title}. ${summary} Use the arrow keys to read each hour.`} onKeyDown={onKey} onBlur={() => setActive(null)}>
      <svg width={width} height={height} aria-hidden="true" className="chart-svg">
        {unknownBefore !== undefined && unknownBefore > from ? <g>
          <rect className="chart-unknown" x={margin.left} y={margin.top} width={Math.max(0, x(Math.min(unknownBefore, to)) - margin.left)} height={plotBottom - margin.top} />
          {x(unknownBefore) - margin.left > 90 ? <text className="chart-tick" x={margin.left + 6} y={margin.top + 12}>{unknownLabel}</text> : null}
        </g> : null}
        {integerTicks.map((t) => <g key={t}>
          <line className="chart-grid" x1={margin.left} x2={width - margin.right} y1={y(t)} y2={y(t)} />
          <text className="chart-tick" x={margin.left - 6} y={y(t)} textAnchor="end" dominantBaseline="middle">{t}</text>
        </g>)}
        <line className="chart-axis" x1={margin.left} x2={width - margin.right} y1={plotBottom} y2={plotBottom} />
        {fittingTicks(timeTicks(from, to, Math.max(2, Math.floor((width - margin.left) / 90))), x, margin.left, width - margin.right).map((t) => <text key={t} className="chart-tick" x={x(t)} y={height - 6} textAnchor="middle">{timeLabel(t, from, to)}</text>)}
        {buckets.map((b, i) => {
          const cx = (x(b.from) + x(b.to)) / 2;
          // Each segment sits on the one below with a 2px surface gap.
          let below = 0;
          const stack = series.flatMap((s) => {
            const n = b.counts[s.key] ?? 0;
            if (n === 0) return [];
            const top = y(below + n), bottom = y(below) - (below > 0 ? 2 : 0);
            below += n;
            return [{ s, y: top, h: Math.max(0, bottom - top) }];
          });
          return <g key={i} className={active === i ? "chart-bar chart-bar--active" : "chart-bar"}>
            {stack.map((seg, j) => <path key={seg.s.key} className={`chart-fill-${seg.s.slot}`}
              d={column(cx - barWidth / 2, seg.y, barWidth, seg.h, j === stack.length - 1)} />)}
            <rect className="chart-hit" x={x(b.from)} y={margin.top} width={Math.max(1, x(b.to) - x(b.from))} height={plotBottom - margin.top}
              onPointerEnter={() => setActive(i)} onPointerLeave={() => setActive(null)} />
          </g>;
        })}
      </svg>
      {focus ? <div className="chart-tooltip" style={{ left: Math.min(Math.max((x(focus.from) + x(focus.to)) / 2, 100), width - 100) }} aria-hidden="true">
        {series.map((s) => <span key={s.key} className="chart-tooltip-row"><svg width="12" height="10"><rect className={`chart-fill-${s.slot}`} x="0" y="1" width="12" height="8" rx="2" /></svg><strong>{focus.counts[s.key] ?? 0}</strong> {s.label.toLowerCase()}</span>)}
        <span>{fullTime(focus.from)}</span>
      </div> : null}
      <p className="visually-hidden" aria-live="polite">{focus ? describe(focus) : ""}</p>
    </div>
    <ul className="chart-legend" aria-label="Legend">
      {series.map((s) => <li key={s.key}><svg width="12" height="10" aria-hidden="true"><rect className={`chart-fill-${s.slot}`} x="0" y="1" width="12" height="8" rx="2" /></svg>{s.label}</li>)}
      {unknownBefore !== undefined && unknownBefore > from ? <li><svg width="12" height="10" aria-hidden="true"><rect className="chart-unknown" x="0" y="1" width="12" height="8" /></svg>{unknownLabel}</li> : null}
    </ul>
    <div className="visually-hidden"><table>
      <caption>{title}</caption>
      <thead><tr><th>Hour</th>{series.map((s) => <th key={s.key}>{s.label}</th>)}</tr></thead>
      <tbody>{buckets.map((b, i) => <tr key={i}><td>{fullTime(b.from)}</td>{series.map((s) => <td key={s.key}>{b.counts[s.key] ?? 0}</td>)}</tr>)}</tbody>
    </table></div>
  </figure>;
}

// A column segment: square at the bottom, with 4px rounded corners on top
// when it is the top of its stack.
function column(left: number, top: number, w: number, h: number, rounded: boolean): string {
  if (h <= 0) return "";
  const r = rounded ? Math.min(4, w / 2, h) : 0;
  return `M${left},${top + h}V${top + r}${r ? `Q${left},${top} ${left + r},${top}` : ""}H${left + w - r}${r ? `Q${left + w},${top} ${left + w},${top + r}` : ""}V${top + h}Z`;
}
