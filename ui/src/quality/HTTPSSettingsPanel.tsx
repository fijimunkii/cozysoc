import { useState } from "react";
import { loadHTTPSSelectionsFromWeb, type HTTPSSettingsClient } from "../setup/setup";
import type { HTTPSSelection, HTTPSSettings } from "./https-check";
import { SavedTargetsCard } from "./SavedTargetsCard";
import { httpsTargetsDoubt } from "./target-doubts";

type Draft = { endpoint: string; server_name: string; request_target: string; family: string; method: string; expected_status: string; destination_policy: string };
const empty: Draft = { endpoint: "", server_name: "", request_target: "", family: "", method: "", expected_status: "", destination_policy: "" };
const describe = (item: HTTPSSelection) => `${item.settings.method} ${item.settings.server_name}${item.settings.request_target} via ${item.settings.endpoint}`;

// onChanged is called after a target was saved or retired, so the page can
// refresh the cards that list the same targets.
export function HTTPSSettingsPanel({ client, loadSelections = loadHTTPSSelectionsFromWeb, onChanged }: {
  client: HTTPSSettingsClient; loadSelections?: () => Promise<HTTPSSelection[]>; onChanged?: () => void;
}) {
  const [draft, setDraft] = useState<Draft>(empty);
  const set = (key: keyof Draft) => (event: { target: { value: string } }) => setDraft({ ...draft, [key]: event.target.value });

  function validate(): string | null {
    if (Object.values(draft).some((value) => !value.trim())) return "Complete every HTTPS setting before saving.";
    const status = Number(draft.expected_status);
    return !Number.isInteger(status) || status < 100 || status > 599 ? "Choose an HTTP status from 100 to 599." : null;
  }
  const save = () => client.saveHTTPSSettings({
    endpoint: draft.endpoint, server_name: draft.server_name, request_target: draft.request_target,
    family: draft.family as HTTPSSettings["family"], method: draft.method as HTTPSSettings["method"], expected_status: Number(draft.expected_status),
    destination_policy: draft.destination_policy as HTTPSSettings["destination_policy"],
  });

  return <SavedTargetsCard
    noun="HTTPS" article="an" sends="request" title="HTTPS check targets"
    lede="The exact endpoint, TLS identity and request an HTTPS check may use. Saving one sends nothing."
    loadSelections={loadSelections} describe={describe} onChanged={onChanged} doubt={httpsTargetsDoubt}
    validate={validate} save={save} clear={() => setDraft(empty)}
    retire={(id) => client.retireHTTPSSettings(id)}
    hint="Use a path without credentials or household secrets: the destination can observe a later check."
    fields={<>
      <label>Numeric server IP and port 443<input required maxLength={64} placeholder="192.168.1.10:443" value={draft.endpoint} onChange={set("endpoint")} /></label>
      <label>TLS server name and HTTP Host<input required maxLength={253} placeholder="private.example" value={draft.server_name} onChange={set("server_name")} /></label>
      <label>Exact path and optional query<input required maxLength={1024} placeholder="/health" value={draft.request_target} onChange={set("request_target")} /></label>
      <label>Address family<select required value={draft.family} onChange={set("family")}><option value="">Choose a family</option><option value="ipv4">IPv4</option><option value="ipv6">IPv6</option></select></label>
      <label>HTTP method<select required value={draft.method} onChange={set("method")}><option value="">Choose a method</option><option value="HEAD">HEAD</option><option value="GET">GET</option></select></label>
      <label>Expected final HTTP status<input required type="number" min="100" max="599" step="1" value={draft.expected_status} onChange={set("expected_status")} /></label>
      <label>Destination policy<select required value={draft.destination_policy} onChange={set("destination_policy")}><option value="">Choose a policy</option><option value="exact-endpoint">Exact endpoint</option></select></label>
    </>}
    limits={<>
      <p>Saving only stores local settings for the enrolled network. It sends no HTTPS traffic and grants no check approval: a later one-shot check needs its own review and consent.</p>
      <p>The server name, path and query are stored in private local controller state. Reading this list reads those settings on this device and sends nothing.</p>
      <p>A retired target can no longer be selected for a new check. Existing local audits of earlier checks remain.</p>
    </>}
  />;
}
