// Read-only status of automatic checks (ADR 0008). It carries no approval
// material; turning checks on or off happens with `cozysoc automatic-checks`.
export type AutomaticState = "off" | "on" | "paused" | "stopped";
export type AutomaticReason = "unavailable" | "not-attached" | "clock-unavailable" | "storage-unavailable" | "stop-incomplete";
export type AutomaticLayer = "ran" | "skipped" | "disabled" | "not-included";
// A cycle's router-names layer (ADR 0013): its result and, once it got as far
// as asking, how many questions it sent and what came back. Counts only.
export interface AutomaticNamesCycle {
  result: Exclude<AutomaticLayer, "not-included">; asked?: number; named?: number; no_name?: number; no_answer?: number;
}
export interface AutomaticStatus {
  state: AutomaticState; reason?: AutomaticReason; gateway?: string; resolver_included: boolean; names_included?: true;
  last_cycle_at?: string; last_cycle?: { gateway: Exclude<AutomaticLayer, "not-included">; resolver: AutomaticLayer; names?: AutomaticNamesCycle };
}
export type AutomaticStatusLoader = (signal: AbortSignal) => Promise<AutomaticStatus>;

function invalid(): never { throw new Error("Automatic-check status is invalid."); }
function object(value: unknown, required: string[], optional: string[] = []): Record<string, unknown> {
  if (value === null || typeof value !== "object" || Array.isArray(value)) return invalid();
  const v = value as Record<string, unknown>;
  if (required.some((key) => !Object.hasOwn(v, key)) || Object.keys(v).some((key) => !required.includes(key) && !optional.includes(key))) return invalid();
  return v;
}
function choice<T extends string>(value: unknown, choices: readonly T[]): T {
  return typeof value === "string" && choices.includes(value as T) ? value as T : invalid();
}
function timestamp(value: unknown): string {
  if (typeof value !== "string" || !/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?Z$/.test(value) ||
    !Number.isFinite(Date.parse(value)) || new Date(value).toISOString().slice(0, 19) !== value.slice(0, 19)) return invalid();
  return value;
}
function privateIPv4(value: unknown): string {
  if (typeof value !== "string" || !/^(?:0|[1-9]\d{0,2})(?:\.(?:0|[1-9]\d{0,2})){3}$/.test(value)) return invalid();
  const parts = value.split(".").map(Number);
  if (parts.some((v) => v > 255) || !(parts[0] === 10 || (parts[0] === 172 && parts[1]! >= 16 && parts[1]! <= 31) || (parts[0] === 192 && parts[1] === 168))) return invalid();
  return value;
}

export function parseAutomaticStatus(raw: unknown): AutomaticStatus {
  const v = object(raw, ["state", "resolver_included"], ["reason", "gateway", "last_cycle_at", "last_cycle", "names_included"]);
  const state = choice(v.state, ["off", "on", "paused", "stopped"] as const);
  if (typeof v.resolver_included !== "boolean") return invalid();
  // The web process sends names_included only when it is true.
  if (Object.hasOwn(v, "names_included") && v.names_included !== true) return invalid();
  const out: AutomaticStatus = { state, resolver_included: v.resolver_included };
  if (v.names_included === true) out.names_included = true;
  if (Object.hasOwn(v, "reason")) out.reason = choice(v.reason, ["unavailable", "not-attached", "clock-unavailable", "storage-unavailable", "stop-incomplete"] as const);
  const allowedReasons: Record<AutomaticState, (AutomaticReason | undefined)[]> = {
    off: [undefined, "unavailable"], on: [undefined], paused: ["not-attached", "clock-unavailable", "storage-unavailable"], stopped: ["stop-incomplete"],
  };
  if (!allowedReasons[state].includes(out.reason)) return invalid();
  if (Object.hasOwn(v, "gateway")) out.gateway = privateIPv4(v.gateway);
  // Off, and storage that cannot be read, report no approved checks.
  const detailless = state === "off" || (state === "paused" && out.reason === "storage-unavailable" && out.gateway === undefined);
  if (detailless) {
    if (out.gateway !== undefined || out.resolver_included || out.names_included || Object.hasOwn(v, "last_cycle_at") || Object.hasOwn(v, "last_cycle")) return invalid();
    return out;
  }
  if (out.gateway === undefined || Object.hasOwn(v, "last_cycle_at") !== Object.hasOwn(v, "last_cycle")) return invalid();
  if (Object.hasOwn(v, "last_cycle_at")) {
    out.last_cycle_at = timestamp(v.last_cycle_at);
    const c = object(v.last_cycle, ["gateway", "resolver"], ["names"]);
    const gateway = choice(c.gateway, ["ran", "skipped", "disabled"] as const);
    const resolver = choice(c.resolver, ["ran", "skipped", "disabled", "not-included"] as const);
    if ((resolver === "not-included") === out.resolver_included || Object.hasOwn(c, "names") !== (out.names_included === true)) return invalid();
    out.last_cycle = { gateway, resolver };
    if (Object.hasOwn(c, "names")) out.last_cycle.names = parseNamesCycle(c.names);
  }
  return out;
}

function parseNamesCycle(raw: unknown): AutomaticNamesCycle {
  const counts = ["asked", "named", "no_name", "no_answer"] as const;
  const n = object(raw, ["result"], [...counts]);
  const result = choice(n.result, ["ran", "skipped", "disabled"] as const);
  const present = counts.filter((key) => Object.hasOwn(n, key));
  if (present.length !== 0 && present.length !== counts.length) return invalid();
  const out: AutomaticNamesCycle = { result };
  if (present.length === 0) return result === "ran" ? invalid() : out;
  for (const key of counts) {
    const value = n[key];
    if (typeof value !== "number" || !Number.isInteger(value) || value < 0 || value > 8) return invalid();
    out[key] = value;
  }
  if (result === "disabled" || out.named! + out.no_name! + out.no_answer! > out.asked!) return invalid();
  return out;
}

export const loadAutomaticStatusFromWeb: AutomaticStatusLoader = async (signal) => {
  const response = await fetch("/api/network-quality/automatic", { method: "GET", credentials: "same-origin", cache: "no-store", redirect: "error", signal });
  if (!response.ok || response.headers.get("Content-Type")?.split(";")[0]?.trim().toLowerCase() !== "application/json" || !response.body) {
    await response.body?.cancel();
    throw new Error("Automatic-check status is unavailable.");
  }
  const reader = response.body.getReader(), decoder = new TextDecoder("utf-8", { fatal: true });
  let bytes = 0, text = "";
  try {
    for (;;) {
      const chunk = await reader.read();
      if (chunk.done) break;
      bytes += chunk.value.byteLength;
      if (bytes > 4096) invalid();
      text += decoder.decode(chunk.value, { stream: true });
    }
    text += decoder.decode();
    return parseAutomaticStatus(JSON.parse(text) as unknown);
  } finally {
    await reader.cancel().catch(() => undefined);
    reader.releaseLock();
  }
};

// Browser approval and turning off (ADR 0008 §2). The review carries no
// approval token: the web process keeps it, and one decision consumes the
// review ID.
export interface AutomaticReview {
  review_id: string; expires_at: string; gateway: string; interface_name: string; prefixes: string[]; interval_minutes: number;
  // Router names (ADR 0013); a replacing review keeps the DNS check that is on.
  router_names: boolean; replaces: boolean;
  resolver?: { endpoint: string; name: string; query_type: "A" | "AAAA"; outside_enrolled_prefixes: boolean; may_forward_upstream: boolean };
}
export interface AutomaticDecision { outcome: "declined" | "approved"; status?: AutomaticStatus }
export interface AutomaticControlClient {
  // routerNames undefined asks for a gateway-only review that cannot replace
  // checks that are on; true or false asks for a review that includes router
  // names or not, replacing the checks that are on.
  reviewAutomatic(routerNames?: boolean): Promise<AutomaticReview>;
  decideAutomatic(reviewID: string, approve: boolean): Promise<AutomaticDecision>;
  turnOffAutomatic(): Promise<AutomaticStatus>;
}
export const automaticReviewIDPattern = /^[A-Za-z0-9_-]{43}$/;

export function parseAutomaticReview(raw: unknown): AutomaticReview {
  const v = object(raw, ["review_id", "expires_at", "gateway", "interface_name", "prefixes", "interval_minutes", "router_names", "replaces"], ["resolver"]);
  if (typeof v.router_names !== "boolean" || typeof v.replaces !== "boolean") return invalid();
  let resolver: AutomaticReview["resolver"];
  if (Object.hasOwn(v, "resolver")) {
    const r = object(v.resolver, ["endpoint", "name", "query_type", "outside_enrolled_prefixes", "may_forward_upstream"]);
    if (!v.replaces || typeof r.endpoint !== "string" || !/^(?:\d{1,3}\.){3}\d{1,3}:53$/.test(r.endpoint) ||
      typeof r.name !== "string" || !/^(?:[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)+$/.test(r.name) || r.name.length > 254 ||
      typeof r.outside_enrolled_prefixes !== "boolean" || typeof r.may_forward_upstream !== "boolean") return invalid();
    resolver = { endpoint: r.endpoint, name: r.name, query_type: choice(r.query_type, ["A", "AAAA"] as const),
      outside_enrolled_prefixes: r.outside_enrolled_prefixes, may_forward_upstream: r.may_forward_upstream };
  }
  if (typeof v.review_id !== "string" || !automaticReviewIDPattern.test(v.review_id) ||
    typeof v.interface_name !== "string" || !/^[A-Za-z0-9][A-Za-z0-9_.:-]{0,63}$/.test(v.interface_name) ||
    v.interval_minutes !== 15 || !Array.isArray(v.prefixes) || v.prefixes.length === 0 || v.prefixes.length > 32 ||
    v.prefixes.some((p) => typeof p !== "string" || !/^[0-9a-f.:]{2,39}\/\d{1,3}$/.test(p))) return invalid();
  const review: AutomaticReview = { review_id: v.review_id, expires_at: timestamp(v.expires_at), gateway: privateIPv4(v.gateway), interface_name: v.interface_name,
    prefixes: [...(v.prefixes as string[])], interval_minutes: 15, router_names: v.router_names, replaces: v.replaces };
  if (resolver) review.resolver = resolver;
  return review;
}

export function parseAutomaticDecision(raw: unknown): AutomaticDecision {
  const v = object(raw, ["outcome"], ["status"]);
  if (v.outcome === "declined" && !Object.hasOwn(v, "status")) return { outcome: "declined" };
  if (v.outcome === "approved" && Object.hasOwn(v, "status")) return { outcome: "approved", status: parseAutomaticStatus(v.status) };
  return invalid();
}
