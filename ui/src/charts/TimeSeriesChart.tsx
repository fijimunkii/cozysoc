import { useId, useMemo, useState, type KeyboardEvent, type PointerEvent } from "react";

import { fittingTicks, formatMs, linear, niceTicks, tickLabel, timeLabel, timeTicks, zonedTime } from "./scale";
import { useWidth } from "./useWidth";
import "./charts.css";

// One run on a time-series chart. A run with a value is a point on the line;
// a run without one is never drawn as zero: it is a mark in the lane under
// the plot, and the line breaks there.
export interface SeriesPoint {
  at: number;
  value?: number | undefined;
  // "attention" marks a measured run whose result needs a look (as a DNS
  // reply that was not the expected one); "missing" is a run with no value.
  mark?: "attention" | undefined;
  // What the run's tooltip and table row say about it, after the value.
  detail: string;
}

export interface TimeSeriesChartProps {
  title: string;
  // Words for the plotted value, as "Round-trip time"; the unit is ms.
  valueLabel: string;
  // Words for a run without a value, as "No reply".
  missingLabel: string;
  attentionLabel?: string;
  points: readonly SeriesPoint[];
  from: number;
  to: number;
  // What the plotted window is, as "Last 24 hours" or "The 20 newest checks".
  windowLabel: string;
  height?: number;
}

const margin = { left: 56, right: 14, top: 12, bottom: 24 };
const lane = 18;

// A line of measured milliseconds over local time, with runs that measured
// nothing marked below it. Hover or focus, then arrow keys, read one run.
export function TimeSeriesChart({ title, valueLabel, missingLabel, attentionLabel = "Needs a look", points, from, to, windowLabel, height = 190 }: TimeSeriesChartProps) {
  const [wrap, width] = useWidth<HTMLDivElement>(640);
  // A selection belongs to the runs it was made on: a new read drops it in
  // the same render, so another run is never shown in its place.
  const [selection, setSelection] = useState<{ of: readonly SeriesPoint[]; index: number } | null>(null);
  const active = selection !== null && selection.of === points ? selection.index : null;
  const setActive = (index: number | null) => setSelection(index === null ? null : { of: points, index });
  const titleID = useId();
  const sorted = useMemo(() => [...points].sort((a, b) => a.at - b.at), [points]);
  const measured = sorted.filter((p) => p.value !== undefined);
  const missing = sorted.filter((p) => p.value === undefined);
  const hasLane = missing.length > 0;
  const plotBottom = height - margin.bottom - (hasLane ? lane : 0);
  const { max, ticks } = niceTicks(Math.max(0, ...measured.map((p) => p.value!)));
  const x = linear([from, to], [margin.left, Math.max(margin.left + 1, width - margin.right)]);
  const y = linear([0, max], [plotBottom, margin.top]);
  const xTicks = fittingTicks(timeTicks(from, to, Math.max(2, Math.floor((width - margin.left) / 110))), x, margin.left, width - margin.right, 18);

  // Consecutive measured runs join; a run without a value breaks the line.
  const segments: SeriesPoint[][] = [];
  let run: SeriesPoint[] = [];
  for (const p of sorted) {
    if (p.value === undefined) { if (run.length) segments.push(run); run = []; } else run.push(p);
  }
  if (run.length) segments.push(run);
  const line = (seg: SeriesPoint[]) => seg.map((p, i) => `${i === 0 ? "M" : "L"}${x(p.at).toFixed(1)},${y(p.value!).toFixed(1)}`).join("");
  const area = (seg: SeriesPoint[]) => `${line(seg)}L${x(seg[seg.length - 1]!.at).toFixed(1)},${plotBottom}L${x(seg[0]!.at).toFixed(1)},${plotBottom}Z`;

  const summary = describeSeries(sorted, valueLabel, missingLabel, attentionLabel, windowLabel);
  // The run nearest the pointer across; among runs at the same place, the
  // one whose mark is nearest up or down (a lane mark or a point).
  const markY = (p: SeriesPoint) => p.value === undefined ? plotBottom + lane / 2 : y(p.value);
  const nearest = (px: number, py: number) => {
    const closest = Math.min(...sorted.map((p) => Math.abs(x(p.at) - px)));
    let best = -1;
    sorted.forEach((p, i) => {
      if (Math.abs(x(p.at) - px) > closest + 0.5) return;
      if (best < 0 || Math.abs(markY(p) - py) < Math.abs(markY(sorted[best]!) - py)) best = i;
    });
    return Math.max(0, best);
  };
  const onPointer = (event: PointerEvent<SVGRectElement>) => {
    const box = event.currentTarget.ownerSVGElement?.getBoundingClientRect();
    if (box && sorted.length) setActive(nearest(event.clientX - box.left, event.clientY - box.top));
  };
  const onKey = (event: KeyboardEvent<HTMLDivElement>) => {
    if (!sorted.length) return;
    const last = sorted.length - 1;
    const next = event.key === "ArrowRight" ? Math.min(last, (active ?? -1) + 1) : event.key === "ArrowLeft" ? Math.max(0, (active ?? last + 1) - 1)
      : event.key === "Home" ? 0 : event.key === "End" ? last : event.key === "Escape" ? null : undefined;
    if (next === undefined) return;
    event.preventDefault();
    setActive(next);
  };
  const focus = active === null ? undefined : sorted[active];
  const tooltipLeft = focus ? Math.min(Math.max(x(focus.at), 90), width - 90) : 0;

  return <figure className="chart" aria-labelledby={titleID}>
    <figcaption id={titleID} className="chart-title">{title} <span className="chart-window">· {windowLabel}</span></figcaption>
    {sorted.length === 0 ? <p className="chart-empty">Nothing to chart in this window.</p> : <>
      <div ref={wrap} className="chart-frame" tabIndex={0} role="group" aria-label={`${title}. ${summary} Use the arrow keys to read each run.`}
        onKeyDown={onKey} onBlur={() => setActive(null)}>
        <svg width={width} height={height} aria-hidden="true" className="chart-svg">
          {ticks.map((t) => <g key={t}>
            <line className="chart-grid" x1={margin.left} x2={width - margin.right} y1={y(t)} y2={y(t)} />
            <text className="chart-tick" x={margin.left - 6} y={y(t)} textAnchor="end" dominantBaseline="middle">{tickLabel(t, ticks[1] ?? 1)}</text>
          </g>)}
          <text className="chart-tick" x={4} y={margin.top - 2} dominantBaseline="hanging">ms</text>
          <line className="chart-axis" x1={margin.left} x2={width - margin.right} y1={plotBottom} y2={plotBottom} />
          {xTicks.map((t) => <text key={t} className="chart-tick" x={x(t)} y={height - 6} textAnchor="middle">{timeLabel(t, from, to)}</text>)}
          {hasLane ? <text className="chart-tick" x={margin.left - 6} y={plotBottom + lane / 2 + 1} textAnchor="end" dominantBaseline="middle">{missingLabel}</text> : null}
          {segments.map((seg, i) => <path key={`a${i}`} className="chart-area" d={area(seg)} />)}
          {segments.map((seg, i) => <path key={`l${i}`} className="chart-line" d={line(seg)} />)}
          {measured.map((p, i) => p.mark === "attention"
            ? <path key={`m${i}`} className="chart-mark-attention" d={triangle(x(p.at), y(p.value!))} />
            : <circle key={`m${i}`} className="chart-dot" cx={x(p.at)} cy={y(p.value!)} r={segments.some((s) => s.length === 1 && s[0] === p) ? 4 : 3} />)}
          {missing.map((p, i) => <path key={`x${i}`} className="chart-mark-missing" d={cross(x(p.at), plotBottom + lane / 2 + 1)} />)}
          {focus ? <line className="chart-crosshair" x1={x(focus.at)} x2={x(focus.at)} y1={margin.top} y2={plotBottom + (hasLane ? lane : 0)} /> : null}
          {focus?.value !== undefined ? <circle className="chart-dot chart-dot--active" cx={x(focus.at)} cy={y(focus.value)} r={5} /> : null}
          <rect className="chart-hit" x={margin.left} y={0} width={Math.max(0, width - margin.left - margin.right)} height={height}
            onPointerMove={onPointer} onPointerLeave={() => setActive(null)} />
        </svg>
        {focus ? <div className="chart-tooltip" style={{ left: tooltipLeft }} aria-hidden="true">
          <strong>{focus.value === undefined ? missingLabel : formatMs(focus.value)}</strong>
          <span>{zonedTime(focus.at)}</span>
          <span>{focus.detail}</span>
        </div> : null}
        <p className="visually-hidden" aria-live="polite">{focus ? `Run ${active! + 1} of ${sorted.length}, ${zonedTime(focus.at)}: ${focus.value === undefined ? missingLabel : formatMs(focus.value)}. ${focus.detail}` : ""}</p>
      </div>
      <ul className="chart-legend" aria-label="Legend">
        <li><svg width="18" height="10" aria-hidden="true"><line className="chart-line" x1="1" x2="17" y1="5" y2="5" /></svg>{valueLabel} (ms)</li>
        {sorted.some((p) => p.mark === "attention") ? <li><svg width="12" height="12" aria-hidden="true"><path className="chart-mark-attention" d={triangle(6, 6)} /></svg>{attentionLabel}</li> : null}
        {hasLane ? <li><svg width="12" height="12" aria-hidden="true"><path className="chart-mark-missing" d={cross(6, 6)} /></svg>{missingLabel}, not drawn as zero</li> : null}
      </ul>
      <div className="visually-hidden"><table>
        <caption>{title}</caption>
        <thead><tr><th>Time</th><th>{valueLabel}</th><th>Result</th></tr></thead>
        <tbody>{sorted.map((p, i) => <tr key={i}><td>{zonedTime(p.at)}</td><td>{p.value === undefined ? missingLabel : formatMs(p.value)}</td><td>{p.detail}</td></tr>)}</tbody>
      </table></div>
    </>}
  </figure>;
}

// One sentence a screen reader hears for the whole chart.
export function describeSeries(points: readonly SeriesPoint[], valueLabel: string, missingLabel: string, attentionLabel: string, windowLabel: string): string {
  const values = points.flatMap((p) => p.value === undefined ? [] : [p.value]);
  const missing = points.length - values.length;
  const attention = points.filter((p) => p.mark === "attention").length;
  const parts = [`${windowLabel}: ${points.length} ${points.length === 1 ? "run" : "runs"}.`];
  if (values.length) {
    const sorted = [...values].sort((a, b) => a - b);
    const mid = sorted.length % 2 ? sorted[(sorted.length - 1) / 2]! : (sorted[sorted.length / 2 - 1]! + sorted[sorted.length / 2]!) / 2;
    parts.push(`${valueLabel} from ${formatMs(sorted[0]!)} to ${formatMs(sorted[sorted.length - 1]!)}, median ${formatMs(mid)}.`);
  }
  if (missing) parts.push(`${missing} ${missingLabel.toLowerCase()}.`);
  if (attention) parts.push(`${attention} ${attentionLabel.toLowerCase()}.`);
  return parts.join(" ");
}

function triangle(cx: number, cy: number): string {
  return `M${cx},${cy - 5.5}L${cx + 5.5},${cy + 4.5}L${cx - 5.5},${cy + 4.5}Z`;
}
function cross(cx: number, cy: number): string {
  const r = 4;
  return `M${cx - r},${cy - r}L${cx + r},${cy + r}M${cx + r},${cy - r}L${cx - r},${cy + r}`;
}
