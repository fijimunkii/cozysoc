import { useId } from "react";
import type { CoverageDimension, CoverageObservationPoint, CoverageReport, CoverageSourceState } from "./types";
import {
  coverageCadencePresentation,
  coverageCapabilityTitle,
  coverageDimensionPresentation,
  coverageEvidencePresentation,
  coveragePointTitle,
  coverageStatePresentation,
} from "./presentation";

export interface CoveragePanelProps {
  report: CoverageReport;
}

export function CoveragePanel({ report }: CoveragePanelProps) {
  const state = coverageStatePresentation(report.state);
  const domID = useId();

  return (
    <section className="coverage-panel" aria-labelledby={`${domID}-title`}>
      <header className="coverage-header">
        <div>
          <p className="eyebrow">Coverage</p>
          <h2 id={`${domID}-title`}>What Cozy SOC can see</h2>
          <p className="coverage-intro">
            {coverageCapabilityTitle(report.capability_id)} is reported from current evidence. Known observation gaps stay visible even when a source is working.
          </p>
          <p className="state-description">{state.description}</p>
        </div>
        <div className={`status-pill status-pill--${report.state}`} role="status" aria-label={`Coverage status: ${state.label}`}>
          {state.label}
        </div>
      </header>

      {!report.configured ? (
        <NextStep text={report.next_step} />
      ) : (
        <div className="observation-points">
          {report.observation_points.map((point) => (
            <ObservationPointCard key={point.id} point={point} repeatsReport={report.observation_points.length === 1 && point.state === report.state} />
          ))}
          {report.observation_points.length > 1 ? <NextStep text={report.next_step} label="Overall next step" ariaLabel="Overall next step" /> : null}
        </div>
      )}
    </section>
  );
}

// A single point in the report's own state would only repeat its description.
function ObservationPointCard({ point, repeatsReport = false }: { point: CoverageObservationPoint; repeatsReport?: boolean }) {
  const state = coverageStatePresentation(point.state);
  const domID = useId();

  return (
    <article className="observation-card" aria-labelledby={`${domID}-title`}>
      <header className="observation-card__header">
        <div>
          <p className="observation-label">Observation point</p>
          <h3 id={`${domID}-title`}>{coveragePointTitle(point)}</h3>
        </div>
        <span className={`status-pill status-pill--${point.state}`}>{state.label}</span>
      </header>

      {repeatsReport ? null : <p className="observation-summary">{state.description}</p>}
      <ScopeList point={point} />

      <p className="evidence-strip">
        <span>{coverageEvidencePresentation(point)}</span>
        <span>{coverageCadencePresentation(point.cadence)}.</span>
      </p>

      {point.directions.length > 0 && (
        <div className="direction-block">
          <h4>Observed directions</h4>
          <ul className="chip-list" aria-label="Observed directions">
            {point.directions.map((direction) => (
              <li key={direction} className="chip">
                {humanize(direction)}
              </li>
            ))}
          </ul>
        </div>
      )}

      <section className="gap-section" aria-labelledby={`${domID}-gaps`}>
        <div className="section-heading-row">
          <h4 id={`${domID}-gaps`}>Known limits</h4>
          <span>{point.gaps.length}</span>
        </div>
        {point.gaps.length === 0 ? (
          <p className="empty-copy">No explicit gaps were reported in this response.</p>
        ) : (
          <ul className="gap-list">
            {point.gaps.map((gap) => (
              <li key={gap.id} className="gap-card">
                <strong>{gap.summary}</strong>
                <p>{gap.detail}</p>
                {(gap.dimensions.length > 0 || gap.directions.length > 0) && (
                  <p className="gap-affects">
                    Affects: {[...gap.dimensions.map((dimension) => coverageDimensionPresentation(dimension).value), ...gap.directions.map(humanize)].join(", ")}
                  </p>
                )}
                <p className="gap-next-step"><span>Next step:</span> {gap.next_step}</p>
              </li>
            ))}
          </ul>
        )}
      </section>

      <details className="technical-details" open={point.sources.some((source) => source.state !== "current")}>
        <summary>Technical source status</summary>
        {point.sources.length === 0 ? (
          <p className="empty-copy">No source details were reported.</p>
        ) : (
          <ul className="source-list">
            {point.sources.map((source) => (
              <li key={source.id}>
                <div className="source-list__heading">
                  <div>
                    <strong>{humanize(source.kind)}</strong>
                    <span>{source.id}</span>
                  </div>
                  <span>{sourceStateLabel(source.state)}</span>
                </div>
                {source.next_step ? <p className="source-next-step">Next step: {source.next_step}</p> : null}
              </li>
            ))}
          </ul>
        )}
      </details>

      <NextStep text={point.next_step} />
    </article>
  );
}

// What the observation point covers, once each: every configured item with
// whether current evidence verifies it now. An item reported only as
// verified or only as expected is listed too.
function ScopeList({ point }: { point: CoverageObservationPoint }) {
  const key = (dimension: CoverageDimension) => `${dimension.kind}:${dimension.value}`;
  const configured = new Set(point.scope.configured.map(key));
  const verified = new Set(point.scope.verified.map(key));
  const unverified = new Set(point.scope.expected_unverified.map(key));
  const all = new Map<string, CoverageDimension>();
  for (const dimension of [...point.scope.configured, ...point.scope.verified, ...point.scope.expected_unverified]) all.set(key(dimension), dimension);
  if (all.size === 0) return <p className="empty-copy">No covered scope was reported.</p>;
  const soleNetwork = [...all.values()].filter((dimension) => dimension.kind === "network").length === 1;
  return (
    <div className="scope-group" role="group" aria-label="What it covers">
      <h4>What it covers</h4>
      <ul role="list" className="scope-chips">
        {[...all.values()].map((dimension) => {
          const item = coverageDimensionPresentation(dimension, soleNetwork);
          const id = key(dimension);
          const isVerified = verified.has(id) && !unverified.has(id);
          // Evidence can find items nobody configured; those say so.
          const found = configured.has(id) ? "" : ", found but not configured";
          const status = (isVerified ? "Verified now" : unverified.has(id) ? "Expected, not verified" : "Not verified now") + found;
          return (
            <li key={id} className={`scope-chip scope-chip--${isVerified ? "verified" : "unverified"}`}>
              <span className="scope-chip__label">{item.label}</span>
              <strong>{item.value}</strong>
              {/* A configured item verified now is the usual case: a check
                  mark, with the words for screen readers. Anything else is
                  spelled out on screen. */}
              {isVerified && found === ""
                ? <span className="scope-status scope-status--verified"><span aria-hidden="true">✓</span><span className="visually-hidden">{status}</span></span>
                : <span className={`scope-status scope-status--${isVerified ? "verified" : "unverified"}`}>{status}</span>}
            </li>
          );
        })}
      </ul>
    </div>
  );
}

function NextStep({ text, label = "Next step", ariaLabel = "Recommended next step" }: { text: string; label?: string; ariaLabel?: string }) {
  return (
    <aside className="next-step" aria-label={ariaLabel}>
      <span>{label}</span>
      <p>{text}</p>
    </aside>
  );
}

function sourceStateLabel(state: CoverageSourceState): string {
  switch (state) {
    case "expected-unverified":
      return "Expected, not verified";
    case "current":
      return "Current";
    case "permission-required":
      return "Permission needed";
    case "unavailable":
      return "Unavailable";
    case "degraded":
      return "Degraded";
    case "stale":
      return "Stale";
    case "disconnected":
      return "Disconnected";
    case "unknown":
      return "Unknown";
  }
}

function humanize(value: string): string {
  return value.replace(/[._-]+/g, " ");
}
