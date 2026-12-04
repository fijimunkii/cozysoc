import { httpsDiagnosisFixture } from "./diagnosis-fixtures.test-helper";
import { afterEach, describe, expect, it, vi } from "vitest";
import { loadQualityDiagnosisFromWeb, parseQualityDiagnosis, type DiagnosisConclusion, type QualityDiagnosis } from "./quality-diagnosis";
import { diagnosisFixture } from "./diagnosis-fixtures.test-helper";
afterEach(() => vi.restoreAllMocks());
describe("historical diagnosis boundary", () => {
  it("preserves every supported interpretation and owns selected references", () => {
    for (const conclusion of ["not-enrolled", "history-incomplete", "insufficient-evidence", "latest-run-unmeasured", "observation-context-mismatch", "observations-too-far-apart", "dns-query-issue-with-responses", "icmp-misses-with-responses", "problems-across-selected-layers", "selected-checks-matched", "mixed-or-limited-evidence"] satisfies DiagnosisConclusion[]) {
      const raw = diagnosisFixture(conclusion), out = parseQualityDiagnosis(raw); expect(out).toEqual(raw);
      if (out.selected[1]?.selection) expect(out.selected[1].selection).not.toBe(raw.selected[1]?.selection);
    }
    const v = diagnosisFixture(); v.selected[1]!.execution_outcome = "failed"; expect(parseQualityDiagnosis(v)).toEqual(v);
  });
  const edits: Record<string, (v: QualityDiagnosis) => void> = {
    window: v => { v.since = v.read_at; }, enrollment: v => { v.enrolled = false; }, "missing anchor": v => { delete v.assessment_at; },
    "read-time anchor": v => { v.assessment_at = v.read_at; }, duplicate: v => { v.selected[1] = v.selected[0]!; },
    "hostile interface": v => { v.selected[0]!.interface_name = "<img>"; }, index: v => { v.selected[0]!.interface_index = 0; },
    "different family": v => { v.selected[1]!.selection!.family = "ipv6"; }, "different interface": v => { v.selected[1]!.interface_index++; },
    "missing sample": v => { delete v.selected[0]!.completed_at; }, "failed complete ICMP": v => { v.selected[0]!.execution_outcome = "failed"; },
    "no terminal": v => { v.selected[1]!.sample_status = "missing-terminal"; }, "missing selection": v => { delete v.selected[1]!.selection; },
    "short ICMP": v => { v.selected[0]!.started_at = v.selected[0]!.completed_at!; },
    "future audit": v => { v.selected[1]!.last_audit_at = "2026-09-12T12:00:00.000000001Z"; },
    "missing evidence bounds": v => { delete v.evidence_start; }, "rewritten evidence time": v => { v.evidence_end = v.read_at; },
    "unsupported references": v => { v.compared[0]!.run_id = "c".repeat(32); }, "duplicate references": v => { v.compared[1] = v.compared[0]!; },
    "truncated confidence": v => { v.truncated = true; }, confidence: v => { v.confidence = "unknown"; },
  };
  for (const [name, edit] of Object.entries(edits)) it(`rejects ${name}`, () => { const v = diagnosisFixture(); edit(v); expect(() => parseQualityDiagnosis(v)).toThrow(); });
  it("rejects null, unrecognized fields, private prose and inflated claims", () => {
    const v = diagnosisFixture();
    for (const raw of [null, { ...v, summary: "private" }, { ...v, assessment_at: null }, { ...v, selected: null }, { ...v, conclusion: "internet-up" }, { ...v, confidence: "high" }, { ...v, selected: [{ ...v.selected[0], selection: null }] }]) expect(() => parseQualityDiagnosis(raw)).toThrow();
  });
  it("refuses a projection from a web process that does not check controller continuity", () => {
    for (const version of [undefined, 3, 5, "4"]) {
      const v = diagnosisFixture() as unknown as Record<string, unknown>;
      if (version === undefined) delete v.schema_version; else v.schema_version = version;
      expect(() => parseQualityDiagnosis(v)).toThrow();
    }
  });
  it("accepts the automatic-cycle basis and rejects contradictions", () => {
    const cycle = (): QualityDiagnosis => ({ ...diagnosisFixture(), basis: "automatic-cycle", cycle: { started_at: "2026-09-12T11:59:00Z", finished: true, gateway: "ran", resolver: "ran" } });
    const ok = cycle();
    expect(ok.selected.map((r) => r.kind)).toEqual(["gateway", "resolver"]);
    expect(parseQualityDiagnosis(structuredClone(ok))).toEqual(ok);
    const unfinished = cycle(); unfinished.cycle = { started_at: "2026-09-12T11:59:00Z", finished: false, gateway: "unknown", resolver: "unknown" };
    expect(parseQualityDiagnosis(structuredClone(unfinished))).toEqual(unfinished);
    const edits: ((v: Record<string, unknown>) => void)[] = [
      (v) => { delete v.basis; }, (v) => { v.basis = "latest"; }, (v) => { delete v.cycle; },
      (v) => { v.basis = "one-shot"; },
      (v) => { (v.cycle as Record<string, unknown>).finished = false; },
      (v) => { (v.cycle as Record<string, unknown>).gateway = "unknown"; },
      (v) => { (v.cycle as Record<string, unknown>).resolver = "healthy"; },
      (v) => { (v.cycle as Record<string, unknown>).id = "cycle.1"; },
      (v) => { (v.cycle as Record<string, unknown>).started_at = "2026-09-12T12:00:01Z"; },
      // A compared run cannot predate its cycle.
      (v) => { (v.cycle as Record<string, unknown>).started_at = "2026-09-12T11:59:59Z"; },
    ];
    for (const edit of edits) {
      const v = structuredClone(cycle()) as unknown as Record<string, unknown>; edit(v);
      expect(() => parseQualityDiagnosis(v)).toThrow();
    }
    // HTTPS is not part of automatic cycles: a consistent three-layer
    // comparison is accepted as one-shot and refused as a cycle.
    const https = httpsDiagnosisFixture();
    expect(() => parseQualityDiagnosis(structuredClone(https))).not.toThrow();
    const earliest = https.selected.map((r) => r.last_audit_at).sort()[0]!;
    const inCycle = { ...structuredClone(https), basis: "automatic-cycle", cycle: { started_at: earliest, finished: true, gateway: "ran", resolver: "ran" } };
    expect(() => parseQualityDiagnosis(inCycle)).toThrow();
  });
  it("accepts each controller continuity conclusion and owns the controller gap", () => {
    for (const conclusion of ["controller-continuity-unknown", "controller-observation-gap", "controller-clock-changed"] satisfies DiagnosisConclusion[]) {
      const raw = diagnosisFixture(conclusion), out = parseQualityDiagnosis(raw);
      expect(out).toEqual(raw);
      expect(out.controller_gap !== undefined).toBe(conclusion === "controller-observation-gap");
      if (out.controller_gap) expect(out.controller_gap).not.toBe(raw.controller_gap);
    }
    const restarted = diagnosisFixture("controller-observation-gap"); restarted.controller_gap = { kind: "restarted" };
    expect(parseQualityDiagnosis(restarted)).toEqual(restarted);
    const largest = diagnosisFixture("controller-observation-gap"); largest.controller_gap = { kind: "paused", gap_count: Number.MAX_SAFE_INTEGER, paused_ms: 9223372036855 };
    expect(parseQualityDiagnosis(largest)).toEqual(largest);
  });
  const gapEdits: Record<string, (v: Record<string, unknown>) => void> = {
    "missing gap": v => { delete v.controller_gap; },
    "null gap": v => { v.controller_gap = null; },
    "unknown kind": v => { v.controller_gap = { kind: "slept", gap_count: 1, paused_ms: 1 }; },
    "paused without count": v => { v.controller_gap = { kind: "paused", paused_ms: 1 }; },
    "paused without time": v => { v.controller_gap = { kind: "paused", gap_count: 1 }; },
    "zero gaps": v => { v.controller_gap = { kind: "paused", gap_count: 0, paused_ms: 1 }; },
    "zero time": v => { v.controller_gap = { kind: "paused", gap_count: 1, paused_ms: 0 }; },
    "fractional time": v => { v.controller_gap = { kind: "paused", gap_count: 1, paused_ms: 1.5 }; },
    "unsafe count": v => { v.controller_gap = { kind: "paused", gap_count: Number.MAX_SAFE_INTEGER + 1, paused_ms: 1 }; },
    "too much time": v => { v.controller_gap = { kind: "paused", gap_count: 1, paused_ms: 9223372036856 }; },
    "restart with count": v => { v.controller_gap = { kind: "restarted", gap_count: 1 }; },
    "restart with explicit zero count": v => { v.controller_gap = { kind: "restarted", gap_count: 0 }; },
    "restart with explicit zero time": v => { v.controller_gap = { kind: "restarted", paused_ms: 0 }; },
    "restart with null count": v => { v.controller_gap = { kind: "restarted", gap_count: null }; },
    "extra field": v => { v.controller_gap = { kind: "paused", gap_count: 1, paused_ms: 1, started_at: "2026-09-12T11:59:56Z" }; },
    "gap on clock change": v => { v.conclusion = "controller-clock-changed"; },
    "gap on unknown continuity": v => { v.conclusion = "controller-continuity-unknown"; },
    "limited confidence": v => { v.confidence = "limited"; },
    "compared runs": v => { v.compared = [{ kind: "gateway", run_id: "a".repeat(32) }]; },
    "evidence window": v => { v.evidence_start = "2026-09-12T11:59:55Z"; v.evidence_end = "2026-09-12T11:59:59Z"; },
    "history incomplete": v => { v.truncated = true; },
    "precondition failed": v => { (v.selected as unknown[]).pop(); },
  };
  for (const [name, edit] of Object.entries(gapEdits)) it(`rejects controller gap ${name}`, () => {
    const v = diagnosisFixture("controller-observation-gap") as unknown as Record<string, unknown>; edit(v); expect(() => parseQualityDiagnosis(v)).toThrow();
  });
  it("reads a repeated controller gap field by its last value, as the controller does", () => {
    const raw = JSON.stringify(diagnosisFixture("controller-observation-gap")).replace('"gap_count":3', '"gap_count":0,"gap_count":3');
    expect(raw).toContain('"gap_count":0,"gap_count":3');
    expect(parseQualityDiagnosis(JSON.parse(raw) as unknown)).toEqual(diagnosisFixture("controller-observation-gap"));
    const invalid = JSON.stringify(diagnosisFixture("controller-observation-gap")).replace('"gap_count":3', '"gap_count":3,"gap_count":0');
    expect(() => parseQualityDiagnosis(JSON.parse(invalid) as unknown)).toThrow();
  });
  it("reads an explicit null controller gap as absent", () => {
    for (const conclusion of ["selected-checks-matched", "controller-continuity-unknown", "latest-run-unmeasured"] satisfies DiagnosisConclusion[]) {
      const v = { ...diagnosisFixture(conclusion), controller_gap: null };
      const out = parseQualityDiagnosis(v);
      expect(Object.hasOwn(out, "controller_gap")).toBe(false); expect(out).toEqual(diagnosisFixture(conclusion));
    }
  });
  it("rejects a controller gap beside a comparison or another unknown", () => {
    for (const conclusion of ["selected-checks-matched", "latest-run-unmeasured", "controller-continuity-unknown"] satisfies DiagnosisConclusion[]) {
      const v = diagnosisFixture(conclusion); v.controller_gap = { kind: "restarted" }; expect(() => parseQualityDiagnosis(v)).toThrow();
    }
    const stale = diagnosisFixture("latest-run-unmeasured"); stale.conclusion = "controller-clock-changed"; expect(() => parseQualityDiagnosis(stale)).toThrow();
  });
  it("keeps the thirty-second boundary unknown", () => {
    const v = diagnosisFixture(); const g = v.selected[0]!; g.started_at = "2026-09-12T11:59:26Z"; g.completed_at = "2026-09-12T11:59:29Z";
    v.conclusion = "insufficient-evidence"; v.confidence = "unknown"; v.compared = []; delete v.evidence_start; delete v.evidence_end;
    expect(parseQualityDiagnosis(v)).toEqual(v);
  });
  it("performs only a bounded authenticated read", async () => {
    const fetcher = vi.spyOn(globalThis, "fetch").mockResolvedValue(new Response(JSON.stringify(diagnosisFixture()), { headers: { "Content-Type": "application/json" } }));
    const signal = new AbortController().signal; expect(await loadQualityDiagnosisFromWeb(signal)).toEqual(diagnosisFixture());
    expect(fetcher).toHaveBeenCalledWith("/api/network-quality/diagnosis", { method: "GET", credentials: "same-origin", cache: "no-store", redirect: "error", signal });
  });
  it("rejects bad status, content type, size and UTF-8", async () => {
    for (const response of [new Response("private", { status: 503 }), new Response("{}"), new Response("x".repeat(65537), { headers: { "Content-Type": "application/json" } }), new Response(new Uint8Array([255]), { headers: { "Content-Type": "application/json" } })]) {
      vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(response); await expect(loadQualityDiagnosisFromWeb(new AbortController().signal)).rejects.toThrow();
    }
  });
});

it("compares three retained layers and DNS/HTTPS over IPv6", () => {
 const v = httpsDiagnosisFixture();
 expect(parseQualityDiagnosis(v)).toEqual(v);
 v.selected = v.selected.filter(r => r.kind !== "gateway"); v.compared = v.compared.filter(r => r.kind !== "gateway");
 v.selected[0]!.selection!.family = "ipv6"; v.selected[1]!.https!.selection.family = "ipv6";
 v.evidence_start = v.selected[1]!.started_at!;
 expect(parseQualityDiagnosis(v)).toEqual(v);
});
it("retains an unexpected HTTP response independently of execution", () => {
 const v = httpsDiagnosisFixture(), h = v.selected[2]!.https!;
 h.selection.expected_status = 204; h.expectation_matched = false;
 h.outcome = "failed"; v.selected[2]!.execution_outcome = "failed";
 v.conclusion = "external-check-issue-with-responses";
 expect(parseQualityDiagnosis(v)).toEqual(v);
});
it("rejects missing, inconsistent or cherry-picked HTTPS evidence", () => {
 const changes: ((v: ReturnType<typeof httpsDiagnosisFixture>) => void)[] = [
 v => { delete v.selected[2]!.https; },
 v => { v.selected[2]!.https!.measurement!.status_code = 600; },
 v => { v.selected[2]!.https!.selection.family = "ipv6"; },
 v => { v.selected[2]!.https!.interface_index++; },
 v => { v.selected[2]!.https!.run_id = "d".repeat(32); },
 v => { v.selected[2]!.https!.measurement!.completed_at = "2026-09-12T11:59:58Z"; },
 v => { v.selected[2]!.https!.selection.expected_status = 204; },
 v => { v.selected[0]!.https = v.selected[2]!.https!; },
 v => { v.compared.pop(); },
 v => { v.selected[2]!.https!.selection.expected_status = 204; v.selected[2]!.https!.expectation_matched = false; },
 v => { v.conclusion = "external-check-issue-with-responses"; },
 ];
 for (const change of changes) { const v = httpsDiagnosisFixture(); change(v); expect(() => parseQualityDiagnosis(v)).toThrow(); }
});
it("preserves newest missing HTTPS evidence as an unknown comparison", () => {
 const v = httpsDiagnosisFixture(), r = v.selected[2]!, h = r.https!;
 h.terminal_retained = false; h.outcome = "unknown"; h.evidence = "unknown"; h.confidence = "unknown";
 delete h.measurement; delete h.expectation_matched;
 r.execution_outcome = "unknown"; r.sample_status = "missing-terminal"; delete r.started_at; delete r.completed_at;
 v.conclusion = "latest-run-unmeasured"; v.confidence = "unknown"; v.compared = []; delete v.evidence_start; delete v.evidence_end;
 expect(parseQualityDiagnosis(v)).toEqual(v);
});
