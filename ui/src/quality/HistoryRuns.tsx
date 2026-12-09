import type { ReactNode } from "react";

// A saved-check history leads with one line about the runs it read: how many
// gave the usual result, the median time of those that measured one, and
// when the newest ran. A run with any other result is listed in view; the
// usual ones are folded below it. Each run appears once, newest first.
export function HistoryRuns<T extends { run_id: string }>({ runs, usual, millis, startedAt, usualLabel, render, kind }: {
  runs: readonly T[];
  usual: (run: T) => boolean;
  millis: (run: T) => number | undefined;
  startedAt: (run: T) => string;
  usualLabel: string;
  render: (run: T) => ReactNode;
  kind: string;
}) {
  if (runs.length === 0) return null;
  const usualCount = runs.filter(usual).length;
  const times = runs.map(millis).filter((ms): ms is number => ms !== undefined).sort((a, b) => a - b);
  const median = times.length === 0 ? undefined : times.length % 2 === 1 ? times[(times.length - 1) / 2]! : (times[times.length / 2 - 1]! + times[times.length / 2]!) / 2;
  const unusual = runs.filter((run) => !usual(run));
  const newest = runs[0]!;
  return <>
    <p className="history-summary">
      <strong>{usualCount === runs.length ? `All ${runs.length} ${usualLabel}` : `${usualCount} of ${runs.length} ${usualLabel}`}</strong>
      {median === undefined ? null : <> · median {median.toFixed(1)} ms</>}
      {" · newest "}<time dateTime={startedAt(newest)}>{new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" }).format(new Date(startedAt(newest)))}</time>
    </p>
    {unusual.length > 0 ? <>
      <h3 className="history-attention-title">{unusual.length === 1 ? `1 ${kind} needs a look` : `${unusual.length} ${kind}s need a look`}</h3>
      <ul className="gateway-history-list">{unusual.map((run) => <li key={run.run_id}>{render(run)}</li>)}</ul>
    </> : null}
    {usualCount > 0 ? <details className="history-fold">
      <summary>{usualCount === 1 ? `1 ${kind} that ${usualLabel}` : `${usualCount} ${kind}s that ${usualLabel}`}</summary>
      <ul className="gateway-history-list">{runs.filter(usual).map((run) => <li key={run.run_id}>{render(run)}</li>)}</ul>
    </details> : null}
  </>;
}
