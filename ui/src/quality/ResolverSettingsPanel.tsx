import { useState } from "react";
import { loadResolverSelectionsFromWeb, type ResolverSettingsClient } from "../setup/setup";
import type { ResolverSelection, ResolverSettings } from "./resolver-check";
import { SavedTargetsCard } from "./SavedTargetsCard";
import { resolverTargetsDoubt } from "./target-doubts";
// Retiring the DNS target of the automatic schedule revokes that schedule, so
// an unconfirmed change here puts the schedule in doubt too.
import { automaticDoubt } from "./AutomaticChecksPanel";

type Draft = { [K in keyof ResolverSettings]: string };
const empty: Draft = { endpoint: "", name: "", family: "", transport: "", query_type: "", expect: "", destination_scope: "" };
const describe = (item: ResolverSelection) => `${item.settings.endpoint} · ${item.settings.query_type} ${item.settings.name}`;

// onChanged is called after a target was saved or retired, so the page can
// refresh the cards that list the same targets.
export function ResolverSettingsPanel({ client, loadSelections = loadResolverSelectionsFromWeb, onChanged }: {
  client: ResolverSettingsClient; loadSelections?: () => Promise<ResolverSelection[]>; onChanged?: () => void;
}) {
  const [settings, setSettings] = useState<Draft>(empty);
  const set = (key: keyof Draft) => (event: { target: { value: string } }) => setSettings({ ...settings, [key]: event.target.value });

  return <SavedTargetsCard
    noun="DNS" article="a" sends="query" title="DNS check targets"
    lede="The exact resolver and question a DNS check may use. Saving one sends nothing."
    loadSelections={loadSelections} describe={describe} onChanged={onChanged} doubt={resolverTargetsDoubt} onUnknown={automaticDoubt.raise}
    validate={() => Object.values(settings).some((value) => !value.trim()) ? "Complete every DNS setting before saving." : null}
    save={() => client.saveResolverSettings(settings as unknown as ResolverSettings)}
    clear={() => setSettings(empty)}
    retire={(id) => client.retireResolverSettings(id)}
    hint="Use a name you are comfortable disclosing: a resolver may forward this question upstream."
    fields={<>
      <label>Numeric resolver IP and port 53<input required maxLength={64} placeholder="192.168.1.1:53" value={settings.endpoint} onChange={set("endpoint")} /></label>
      <label>Fully qualified query name<input required maxLength={254} placeholder="example.org." value={settings.name} onChange={set("name")} /></label>
      <label>Address family<select required value={settings.family} onChange={set("family")}><option value="">Choose a family</option><option value="ipv4">IPv4</option><option value="ipv6">IPv6</option></select></label>
      <label>Transport<select required value={settings.transport} onChange={set("transport")}><option value="">Choose a transport</option><option value="udp">UDP</option></select></label>
      <label>Query type<select required value={settings.query_type} onChange={set("query_type")}><option value="">Choose a query type</option><option value="A">A</option><option value="AAAA">AAAA</option></select></label>
      <label>Expected answer<select required value={settings.expect} onChange={set("expect")}><option value="">Choose an expectation</option><option value="answer">Answer</option><option value="nxdomain">NXDOMAIN</option><option value="no-data">No data</option></select></label>
      <label>Destination policy<select required value={settings.destination_scope} onChange={set("destination_scope")}><option value="">Choose a policy</option><option value="exact-endpoint">Exact endpoint</option><option value="enrolled-prefix">Enrolled prefix</option></select></label>
    </>}
    limits={<>
      <p>Saving only stores local settings for the enrolled network. It sends no DNS traffic and grants no check approval: a later one-shot check needs its own review and consent.</p>
      <p>The endpoint and name are stored in private local controller state. Reading this list reads those settings on this device and sends nothing.</p>
      <p>A retired target can no longer be selected for a new check. Existing local audits of earlier checks remain.</p>
    </>}
  />;
}
