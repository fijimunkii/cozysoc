import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { createDoubt, type Doubt, useAutoRead, useDoubtPending } from "../auto-read";
import { SetupRequestError } from "../setup/setup";
import "./local-quality.css";

interface SavedTarget { selection_id: string }

interface Props<T extends SavedTarget> {
  // "DNS" or "HTTPS" with its article, and what a later check would send.
  noun: string;
  article: string;
  sends: string;
  title: string;
  lede: string;
  loadSelections: () => Promise<T[]>;
  describe: (item: T) => string;
  // A message when the form cannot be saved as it stands, otherwise null.
  validate: () => string | null;
  save: () => Promise<T>;
  // Empties the form after a save.
  clear: () => void;
  retire: (selectionID: string) => Promise<void>;
  fields: ReactNode;
  hint: string;
  limits: ReactNode;
  onChanged?: (() => void) | undefined;
  // Called when a save or retirement ends with an unknown outcome, for state
  // elsewhere that the change may have touched.
  onUnknown?: (() => void) | undefined;
  // Shared with the check card that reads the same saved list.
  doubt?: Doubt | undefined;
}

// SavedTargetsCard lists the check targets saved for the enrolled network and
// keeps the form for another one folded away once there is one. The list is a
// local read that sends nothing, so it is read without a click and again with
// every refresh of the page.
export function SavedTargetsCard<T extends SavedTarget>({ noun, article, sends, title, lede, loadSelections, describe, validate, save, clear, retire, fields, hint, limits, onChanged, onUnknown, doubt }: Props<T>) {
  const titleID = useId();
  // A card rendered without a shared doubt keeps one of its own.
  const own = useRef<Doubt | null>(null);
  if (own.current === null) own.current = createDoubt();
  const targetsDoubt = doubt ?? own.current;
  const { state, reading, doubted, reload, show, answeredRaise } = useAutoRead(loadSelections, { doubt: targetsDoubt });
  // A save or retirement whose outcome is unknown blocks another until a read
  // that began after it has succeeded. It is kept by the doubt, not by this
  // card, so leaving the page and coming back does not lift it.
  const unconfirmed = useDoubtPending(targetsDoubt);
  const [notice, setNotice] = useState<{ text: string; alert: boolean } | null>(null);
  const [working, setWorking] = useState(false);
  const [retireID, setRetireID] = useState<string | null>(null);
  // The user's own choice to open or close the form; null leaves it to the
  // default, which is open only while no target is saved.
  const [formOpen, setFormOpen] = useState<boolean | null>(null);
  const busy = useRef(false);
  const latest = useRef(state);
  latest.current = state;

  // While in doubt the list on screen may be wrong, so it is not shown.
  const items = state.kind === "ready" && !doubted ? state.data : null;
  const uncertain = unconfirmed || doubted;
  const candidate = retireID === null ? null : items?.find((item) => item.selection_id === retireID) ?? null;
  // Adding a target is rare: the form stays folded until asked for.
  const open = formOpen ?? false;

  useEffect(() => {
    if (!unconfirmed || doubted || state.kind !== "ready") return;
    targetsDoubt.settle(answeredRaise);
    if (targetsDoubt.pending()) return;
    setNotice({ text: `The outcome of the last change could not be confirmed, so saved ${noun} targets were read again. Check the list above before deciding whether to try again.`, alert: true });
  }, [state, unconfirmed, doubted, noun, targetsDoubt, answeredRaise]);

  async function run(action: () => Promise<void>) {
    if (busy.current) return;
    busy.current = true; setWorking(true);
    try { await action(); } finally { busy.current = false; setWorking(false); }
  }
  // The read that follows is of the list only. This card never sends the
  // change itself a second time.
  function outcomeUnknown(what: string) {
    setRetireID(null);
    setNotice({ text: `The ${what} outcome could not be confirmed. Saved ${noun} targets are being read again; check the list before deciding whether to try again. Cozy SOC does not retry it.`, alert: true });
    // The check card holds its own copy of this list. The shared doubt makes
    // it distrust that copy at once, so a target that may be gone is not left
    // there to review, and an open review of one cannot be approved.
    targetsDoubt.raise();
    onUnknown?.();
    onChanged?.();
  }

  const submit = () => run(async () => {
    if (uncertain) return;
    const problem = validate();
    if (problem !== null) { setNotice({ text: problem, alert: false }); return; }
    setNotice({ text: `Saving this ${noun} target without sending a ${sends}…`, alert: false });
    try {
      const saved = await save();
      // Without a list that was read, the saved target alone would look like
      // the whole list, so the list is read instead.
      const current = latest.current.kind === "ready" ? latest.current.data : null;
      if (current === null) reload();
      else show([...current.filter((item) => item.selection_id !== saved.selection_id), saved]);
      clear();
      // The form folds away once its target is saved.
      setFormOpen(false);
      setNotice({ text: `${noun} target saved. Saving did not send a ${sends} or approve a check; the ${noun} check card can now review it.`, alert: false });
      onChanged?.();
    } catch (error) {
      if (error instanceof SetupRequestError && ["invalid_request", "invalid_settings"].includes(error.code)) {
        setNotice({ text: `These ${noun} settings are outside the supported profile. Correct them before saving.`, alert: false });
      } else outcomeUnknown("save");
    }
  });

  const confirmRetire = () => run(async () => {
    if (uncertain || candidate === null) return;
    setNotice({ text: `Retiring the selected ${noun} target…`, alert: false });
    try {
      await retire(candidate.selection_id);
      const current = latest.current.kind === "ready" ? latest.current.data : null;
      if (current === null) reload();
      else show(current.filter((item) => item.selection_id !== candidate.selection_id));
      setRetireID(null);
      setNotice({ text: `${noun} target retired. Existing audit references remain in local storage.`, alert: false });
      onChanged?.();
    } catch { outcomeUnknown("retirement"); }
  });

  return <section className="product-card local-quality gateway-check" aria-labelledby={titleID}>
    <p className="eyebrow">Network checks · saved targets</p><h2 id={titleID}>{title}</h2>
    <p>{lede}</p>
    <div aria-busy={reading}>
      {state.kind === "loading" || (state.kind === "ready" && doubted) ? <p role="status">Reading saved {noun} targets…</p> : null}
      {state.kind === "error" ? <>
        <p role="alert">Saved {noun} targets could not be read. The local web service gives one answer for every cause: no network may be enrolled, or the controller did not answer.</p>
        <button type="button" className="primary-action" onClick={reload}>Try again</button>
      </> : null}
      {items?.length === 0 ? <p>No {noun} target is saved for the enrolled network.</p> : null}
      {items && items.length > 0 ? <ul className="saved-target-list" aria-label={`Saved ${noun} targets`}>
        {items.map((item) => <li key={item.selection_id}>
          <span>{describe(item)}</span>
          <button type="button" disabled={working || uncertain} aria-label={`Review retirement of ${describe(item)}`} onClick={() => setRetireID(item.selection_id)}>Review retirement</button>
        </li>)}
      </ul> : null}
    </div>
    {candidate ? <div role="group" aria-label={`${noun} target retirement review`}>
      <p>Retire {describe(candidate)}? This saved target can no longer be selected for a new check. Existing local audits remain.</p>
      <button type="button" onClick={() => { void confirmRetire(); }} disabled={working || uncertain}>Retire this {noun} target</button>{" "}
      <button type="button" onClick={() => setRetireID(null)}>Cancel</button>
    </div> : null}
    <details className="saved-target-add" open={open}
      onToggle={(event) => { const now = event.currentTarget.open; if (now !== open) setFormOpen(now); }}>
      <summary>Add {article} {noun} check target</summary>
      <form onSubmit={(event) => { event.preventDefault(); void submit(); }}>
        <div className="check-settings-fields">{fields}</div>
        <p className="saved-target-hint">{hint}</p>
        <button type="submit" className="primary-action" disabled={working || uncertain}>Save {noun} target</button>
      </form>
    </details>
    {notice ? <p role={notice.alert ? "alert" : "status"} data-network-event>{notice.text}</p> : null}
    <details className="card-limits">
      <summary>What saving a target does and what it does not</summary>
      {limits}
    </details>
  </section>;
}
