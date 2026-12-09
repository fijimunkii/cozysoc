import { useCallback, useEffect, useRef, useState } from "react";
import { useAutoRead } from "../auto-read";
import { loadLocalQualityFromWeb, type LocalQualityLoader, type QualityGap } from "./local-quality";
import { qualityExpired, sampleClock, stampQuality, type QualityReceipt } from "./freshness";
import "./local-quality.css";

// A sample and whether the page lost or regained focus while it was being
// read. Such a sample may straddle a sleep, so it is never shown as recent.
interface Sample { receipt: QualityReceipt; interrupted: boolean }
const gapCopy: Record<QualityGap, string> = {
  "network-changed": "The interface binding no longer matches enrollment. Review network setup.",
  "permission-required": "Local interface metadata could not be read with the available permissions. Review the controller's permissions.",
  unsupported: "This interface is not supported for this local read. Review the enrolled interface in network setup.",
  "source-unavailable": "Local interface metadata or sufficient binding evidence is unavailable. Check this device's connection.",
};

export function LocalConnectionPanel({ mode, load = loadLocalQualityFromWeb }: { mode: "live" | "demo"; load?: LocalQualityLoader }) {
  if (mode === "demo") return (
    <section className="product-card local-quality" aria-labelledby="local-connection-title">
      <p className="eyebrow">Network checks · this Mac</p><h2 id="local-connection-title">Local connection</h2>
      <p>Synthetic demo: no local interface sample is collected or substituted here. Return to live data to read your enrolled interface.</p>
      <QualityLimits />
    </section>
  );
  return <LiveConnectionPanel load={load} />;
}

function LiveConnectionPanel({ load }: { load: LocalQualityLoader }) {
  // Raised whenever the page loses or regains focus or visibility.
  const interruptions = useRef(0);
  const read = useCallback(async (signal: AbortSignal): Promise<Sample> => {
    const start = sampleClock(), before = interruptions.current;
    const data = await load(signal);
    return { receipt: stampQuality(data, start, sampleClock()), interrupted: interruptions.current !== before };
  }, [load]);
  const { state, reading, reload } = useAutoRead(read);
  const sample = state.kind === "ready" ? state.data : null;
  // The sample that has aged out or was on screen when the page lost focus.
  const [aged, setAged] = useState<Sample | null>(null);
  const shown = useRef<Sample | null>(null);
  shown.current = sample;

  useEffect(() => {
    // Losing or regaining focus never starts a read, and a hidden page is
    // never taken as a sleep or a connectivity failure. It only stops the
    // sample on screen from being called recent.
    const invalidate = () => { interruptions.current += 1; setAged(shown.current); };
    window.addEventListener("blur", invalidate);
    window.addEventListener("focus", invalidate);
    window.addEventListener("pagehide", invalidate);
    window.addEventListener("pageshow", invalidate);
    document.addEventListener("visibilitychange", invalidate);
    return () => {
      window.removeEventListener("blur", invalidate);
      window.removeEventListener("focus", invalidate);
      window.removeEventListener("pagehide", invalidate);
      window.removeEventListener("pageshow", invalidate);
      document.removeEventListener("visibilitychange", invalidate);
    };
  }, []);

  useEffect(() => {
    if (sample === null || !sample.receipt.data.enrolled) return;
    const now = sampleClock(), receipt = sample.receipt;
    const delay = qualityExpired(receipt, now) ? 0 : Math.max(0, Math.min(receipt.expiresWall - now.wall, receipt.expiresMonotonic - now.monotonic));
    const timer = setTimeout(() => setAged(sample), delay);
    return () => clearTimeout(timer);
  }, [sample]);

  return (
    <section className="product-card local-quality" aria-labelledby="local-connection-title">
      <p className="eyebrow">Network checks · this Mac</p><h2 id="local-connection-title">Local connection</h2>
      <p>What the operating system reports about the enrolled interface on this controller.</p>
      <div aria-busy={reading}>
        {state.kind === "loading" ? <p role="status" aria-label="Local connection sample">Reading local interface metadata…</p> : null}
        {state.kind === "error" ? <>
          <p role="alert">The local interface could not be read. If the browser session expired, reopen Cozy SOC from the menu bar.</p>
          <button type="button" className="primary-action" onClick={reload}>Try again</button>
        </> : null}
        {sample ? <SampleDetails receipt={sample.receipt} expired={sample.interrupted || aged === sample || qualityExpired(sample.receipt, sampleClock())} /> : null}
      </div>
      <QualityLimits />
    </section>
  );
}

function SampleDetails({ receipt, expired }: { receipt: QualityReceipt; expired: boolean }) {
  const data = receipt.data;
  if (!data.enrolled) return <p>No network is enrolled, so no interface was inspected. Authorize a network in Device Watch setup first; enabling monitoring remains a separate choice.</p>;
  const check = data.check;
  return (
    <>
      <p role="status" aria-label="Local connection sample">{expired ? "Older sample — the current interface state is unknown until the page refreshes." : "Recent sample — not continuous monitoring."}</p>
      <dl className="local-quality-facts">
        <div><dt>{expired ? "Last sampled administrative state" : "Administrative state at sample time"}</dt><dd>{check.administrative_up === undefined ? "Not measured" : check.administrative_up ? "Up" : "Down"}</dd></div>
        <div><dt>Observed on</dt><dd>This controller · {data.observer.interface_name} (index {data.observer.interface_index})</dd></div>
        <div><dt>Sample completed</dt><dd><time dateTime={check.completed_at}>{formatTime(check.completed_at)}</time></dd></div>
        <div><dt>Assessment confidence</dt><dd>{check.confidence === "limited" ? "Limited to this interface sample" : "Unknown — no interface-state conclusion"}</dd></div>
      </dl>
      {check.gap ? <p>{expired ? "At the last read: " : ""}{gapCopy[check.gap]}</p> : null}
    </>
  );
}
function QualityLimits() {
  return <details className="card-limits">
    <summary>What this shows and what it does not</summary>
    <p>Administrative Up means the interface is enabled in the operating system, not that its physical link or internet connection works. Gateway, DNS, internet reachability, signal strength, latency, and packet loss have not been measured here.</p>
    <p>Interface/prefix matching cannot distinguish networks that reuse the same binding. This read sends no network probe, does not enable Device Watch, is not saved to history, and is separate from security findings and monitoring coverage.</p>
    <p>A sample stops being called recent within 30 seconds, or as soon as the page loses focus or is hidden. It is read again when the page refreshes.</p>
  </details>;
}
function formatTime(value: string): string {
  return new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "medium" }).format(new Date(value));
}
