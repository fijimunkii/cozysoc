import { useContext, useRef, useState } from "react";

import { TabReturns } from "../auto-read";

interface Props<T> {
  data: T;
  // The list is being read again: what is on screen may be about to change.
  busy?: boolean;
  label: string;
  filename: string;
  privacy: string;
  serialize: (data: T) => string;
}

export function HistoryExport<T>({ data, busy = false, label, filename, privacy, serialize }: Props<T>) {
  // A preview belongs to the return to the tab it was reviewed in: one
  // reviewed before the tab was away is not offered after it.
  const returns = useContext(TabReturns);
  const [preview, setPreview] = useState<{ json: string; returns: number } | null>(null);
  const json = preview !== null && preview.returns === returns ? preview.json : null;
  const setJSON = (next: string | null) => setPreview(next === null ? null : { json: next, returns });
  const [failed, setFailed] = useState(false);
  // The list this preview was made from. The list refreshes by itself, so a
  // preview can outlive it: the file saved is always the preview as reviewed.
  const reviewed = useRef<T | null>(null);

  function review() {
    try {
      setJSON(serialize(data));
      reviewed.current = data;
      setFailed(false);
    } catch {
      setJSON(null);
      setFailed(true);
    }
  }

  function save() {
    if (json === null) return;
    const url = URL.createObjectURL(new Blob([json], { type: "application/json" }));
    const anchor = document.createElement("a");
    anchor.href = url;
    anchor.download = filename;
    anchor.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 0);
  }

  return <details className="quality-history-export">
    <summary>Save this {label} history as a file</summary>
    <p>{privacy} This file contains only the records in this bounded read, with its original window and truncation flags. It is not a complete history or backup. Review the exact JSON before saving it locally; Cozy SOC neither rereads the controller nor uploads it.</p>
    <button type="button" disabled={busy} onClick={review}>Review {label} history JSON</button>
    {failed ? <p role="alert" data-network-event>This history snapshot cannot be exported. Try again after the list refreshes.</p> : null}
    {json !== null ? <>
      {reviewed.current !== data ? <p role="note">The list above has refreshed since this preview was made. Saving saves the preview exactly as shown here; review again to use the newer list.</p> : null}
      <pre tabIndex={0} aria-label={`${label} history JSON preview`}>{json}</pre>
      <button type="button" onClick={save}>Save {label} history JSON</button>
    </> : null}
  </details>;
}
