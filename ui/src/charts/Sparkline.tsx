import { formatMs, linear } from "./scale";
import { describeSeries, type SeriesPoint } from "./TimeSeriesChart";
import { useWidth } from "./useWidth";
import "./charts.css";

// A small line of the newest runs for a summary card: no axes, the newest
// value at its end, and runs without a value marked under the line rather
// than drawn as zero. The card's text carries the numbers.
export function Sparkline({ points, label, valueLabel, missingLabel, attentionLabel = "Needs a look" }: { points: readonly SeriesPoint[]; label: string; valueLabel: string; missingLabel: string; attentionLabel?: string }) {
  const [wrap, width] = useWidth<HTMLDivElement>(220);
  const sorted = [...points].sort((a, b) => a.at - b.at);
  if (sorted.length < 2) return null;
  const height = 40, laneY = height - 4, top = 4;
  const values = sorted.flatMap((p) => p.value === undefined ? [] : [p.value]);
  const max = Math.max(1, ...values);
  const x = linear([sorted[0]!.at, sorted[sorted.length - 1]!.at], [4, Math.max(40, width - (sorted.some((p) => p.value !== undefined) ? 64 : 0)) - 6]);
  const y = linear([0, max], [laneY - 8, top]);
  let d = "", open = false;
  for (const p of sorted) {
    if (p.value === undefined) { open = false; continue; }
    d += `${open ? "L" : "M"}${x(p.at).toFixed(1)},${y(p.value).toFixed(1)}`;
    open = true;
  }
  const last = [...sorted].reverse().find((p) => p.value !== undefined);
  // A measured run with no measured neighbor has no line to sit on: it gets
  // its own dot.
  const alone = sorted.filter((p, i) => p.value !== undefined && p !== last && sorted[i - 1]?.value === undefined && sorted[i + 1]?.value === undefined);
  const summary = describeSeries(sorted, valueLabel, missingLabel, attentionLabel, label);
  return <div ref={wrap} className="sparkline" role="img" aria-label={summary}>
    <svg width={Math.max(40, width - (last ? 64 : 0))} height={height} aria-hidden="true">
      <path className="chart-line" d={d} />
      {alone.map((p, i) => <circle key={i} className="chart-dot" cx={x(p.at)} cy={y(p.value!)} r={3} />)}
      {last ? <circle className="chart-dot" cx={x(last.at)} cy={y(last.value!)} r={4} /> : null}
      {sorted.filter((p) => p.value === undefined).map((p, i) => <path key={i} className="chart-mark-missing" d={`M${x(p.at) - 3},${laneY - 3}L${x(p.at) + 3},${laneY + 3}M${x(p.at) + 3},${laneY - 3}L${x(p.at) - 3},${laneY + 3}`} />)}
    </svg>
    {last ? <span className="sparkline-label" aria-hidden="true">{formatMs(last.value!)}</span> : null}
  </div>;
}
