import { useContext, useEffect, useRef, useState } from "react";

import { TabReturns } from "../auto-read";

interface Props<T> {
  data: T;
  label: string;
  filename: string;
  privacy: string;
  serialize: (data: T) => string;
}

export function HistoryExport<T>({ data, label, filename, privacy, serialize }: Props<T>) {
  const [json, setJSON] = useState<string | null>(null);
  const [failed, setFailed] = useState(false);
  // The list this preview was made from. The list refreshes by itself, so a
  // preview can outlive it: the file saved is always the preview as reviewed.
  const reviewed = useRef<T | null>(null);
  // A preview reviewed before the tab was away is reviewed again after it.
  const returns = useContext(TabReturns);
  useEffect(() => { setJSON(null); setFailed(false); reviewed.current = null; }, [returns]);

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
    <button type="button" onClick={review}>Review {label} history JSON</button>
    {failed ? <p role="alert">This history snapshot cannot be exported. Try again after the list refreshes.</p> : null}
    {json !== null ? <>
      {reviewed.current !== data ? <p role="note">The list above has refreshed since this preview was made. Saving saves the preview exactly as shown here; review again to use the newer list.</p> : null}
      <pre tabIndex={0} aria-label={`${label} history JSON preview`}>{json}</pre>
      <button type="button" onClick={save}>Save {label} history JSON</button>
    </> : null}
  </details>;
}
