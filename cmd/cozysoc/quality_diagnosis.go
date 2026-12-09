package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/gatewayrun"
	"github.com/fijimunkii/cozysoc/internal/controller/httpsrun"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	nq "github.com/fijimunkii/cozysoc/internal/controller/networkquality"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverrun"
	"github.com/fijimunkii/cozysoc/internal/controller/runstamp"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

const (
	qualityDiagnosisSchemaVersion = 4
	// qualityCompletionSkew is how far apart the selected samples may complete
	// on the wall clock: each within this of the latest audit.
	qualityCompletionSkew = 30 * time.Second
	// stampWallTolerance is how far the wall clock and the controller's own
	// clock may disagree about the time between two stamped events of the
	// selected runs before their saved times are taken not to be comparable.
	// Each event reads the wall clock next to its stamp, so the two normally
	// agree to well within this; it absorbs clock resolution, slewing and
	// scheduling between the two readings.
	//
	// The run controls bracket each event's wall-clock read with two stamps at
	// most runstamp.MaxStampBracket apart, and leave the event unstamped when
	// they are further apart, which makes the diagnosis unknown. The delay
	// between an event's stamp and its wall-clock read is therefore at most
	// that bracket, in either direction. Two events can each be off by it the
	// opposite way, so a wall-clock change of up to about stampWallTolerance +
	// 2 * runstamp.MaxStampBracket (1.2 s) can go unnoticed, and larger changes
	// are caught. That is small against the 30-second comparison window.
	stampWallTolerance = time.Second

	conclusionContinuityUnknown = "controller-continuity-unknown"
	conclusionObservationGap    = "controller-observation-gap"
	conclusionClockChanged      = "controller-clock-changed"
	controllerGapPaused         = "paused"
	controllerGapRestarted      = "restarted"

	qualityContinuityLimitation = "The controller recorded no pause, restart or clock reset between the earliest and latest stamped records of the compared checks. Pauses are recorded when more than six seconds pass between the controller's health ticks, so a shorter interruption may not be, and this says nothing about time outside the checks."
)

type qualityHistoryReader interface {
	ReadQualityHistoryWithHTTPS(context.Context, string, time.Time) (storage.QualityHistoryWithHTTPSPage, error)
}

type automaticCycleReader interface {
	ReadLatestAutomaticCycle(context.Context, string, time.Time) (storage.AutomaticCycleRuns, bool, error)
}

// oneShotQualityPage keeps only runs a person approved (ADR 0008 §5). The
// lists are newest first, so a layer's latest one-shot run is known whenever
// one is listed, even if the list was cut short; a cut-short layer with none
// listed stays incomplete.
func oneShotQualityPage(page storage.QualityHistoryWithHTTPSPage) storage.QualityHistoryWithHTTPSPage {
	gateway := page.Gateway.Runs[:0:0]
	for _, r := range page.Gateway.Runs {
		if r.Automatic == nil {
			gateway = append(gateway, r)
		}
	}
	if len(gateway) > 0 {
		page.Gateway.Truncated, page.Gateway.ScanTruncated = false, false
	}
	resolver := page.Resolver.Runs[:0:0]
	for _, r := range page.Resolver.Runs {
		if r.Automatic == nil {
			resolver = append(resolver, r)
		}
	}
	if len(resolver) > 0 {
		page.Resolver.Truncated, page.Resolver.ScanTruncated = false, false
	}
	page.Gateway.Runs, page.Resolver.Runs = gateway, resolver
	return page
}

// automaticCyclePage is the latest cycle's runs as a comparison input. HTTPS
// is not part of automatic cycles.
func automaticCyclePage(c storage.AutomaticCycleRuns) storage.QualityHistoryWithHTTPSPage {
	var page storage.QualityHistoryWithHTTPSPage
	page.Gateway.ScanTruncated, page.Resolver.ScanTruncated = c.ScanTruncated, c.ScanTruncated
	if c.Gateway != nil {
		page.Gateway.Runs = []gatewayrun.RetainedRun{*c.Gateway}
	}
	if c.Resolver != nil {
		page.Resolver.Runs = []resolverrun.RetainedRun{*c.Resolver}
	}
	return page
}

// diagnosisCycle validates the cycle's own summary. An unfinished cycle's
// layers are unknown, never filled in from an earlier cycle.
func diagnosisCycle(c storage.AutomaticCycleRuns) (api.QualityDiagnosisCycle, error) {
	out := api.QualityDiagnosisCycle{ID: c.Cycle.ID, StartedAt: c.Cycle.StartedAt.UTC(), Gateway: "unknown", Resolver: "unknown"}
	if !webHistoryTime(out.StartedAt) || c.Cycle.ID == "" {
		return api.QualityDiagnosisCycle{}, storage.ErrQualityHistory
	}
	if c.Cycle.FinishedAt.IsZero() {
		return out, nil
	}
	var summary map[string]string
	if json.Unmarshal(c.Cycle.Summary, &summary) != nil {
		return api.QualityDiagnosisCycle{}, storage.ErrQualityHistory
	}
	// A cycle of an approval with router names (ADR 0013) also records that
	// layer and its counts. They are not part of the comparison, but they
	// must be exactly what the scheduler writes, as the browser status checks
	// them; the gateway and DNS entries keep their old values.
	_, hasNames := summary[routerNamesLayer]
	if _, err := projectWebAutomaticNames(summary, hasNames); err != nil && hasNames {
		return api.QualityDiagnosisCycle{}, storage.ErrQualityHistory
	}
	if hasNames && summary[routerNamesLayer] == layerRan && summary["gateway"] != layerRan {
		return api.QualityDiagnosisCycle{}, storage.ErrQualityHistory
	}
	gateway, resolver := 0, 0
	for layer, value := range summary {
		switch layer {
		case "gateway":
			gateway++
		case "resolver":
			resolver++
		case routerNamesLayer, namesAsked, namesNamed, namesNone, namesNoAnswer:
			if !hasNames {
				return api.QualityDiagnosisCycle{}, storage.ErrQualityHistory
			}
			continue
		default:
			return api.QualityDiagnosisCycle{}, storage.ErrQualityHistory
		}
		if value != "ran" && value != "skipped" && value != "disabled" {
			return api.QualityDiagnosisCycle{}, storage.ErrQualityHistory
		}
	}
	if gateway != 1 || resolver != 1 {
		return api.QualityDiagnosisCycle{}, storage.ErrQualityHistory
	}
	out.Finished, out.Gateway, out.Resolver = true, summary["gateway"], summary["resolver"]
	return out, nil
}

func (h *controllerAPIHandler) QualityDiagnosis(ctx context.Context) (api.QualityDiagnosis, error) {
	if h == nil || h.store == nil || h.now == nil {
		return api.QualityDiagnosis{}, storage.ErrQualityHistory
	}
	readAt := h.now().Round(0).UTC()
	since := readAt.Add(-storage.GatewayHistoryWindow)
	if !webHistoryTime(readAt) || !webHistoryTime(since) {
		return api.QualityDiagnosis{}, storage.ErrQualityHistory
	}
	out := api.QualityDiagnosis{SchemaVersion: qualityDiagnosisSchemaVersion, Mode: "retained-comparison", ReadAt: readAt, Since: since, RunLimitPerLayer: storage.MaxGatewayHistoryRuns, ScanLimitPerLayer: storage.MaxGatewayHistoryScan,
		MaxCompletionSkewMS: int(qualityCompletionSkew / time.Millisecond), FreshnessMS: 30000, Basis: "one-shot", Selected: []api.QualityDiagnosisRun{}, Compared: []api.QualityDiagnosisReference{}, Conclusion: "not-enrolled", Confidence: "unknown",
		Summary: "No enrolled network was selected for this historical comparison.", NextStep: "Review network enrollment. Enrollment does not enable monitoring or authorize active checks.",
		Limitations: []string{
			"This compares retained evidence from this controller's local audit store, not current connectivity. Reading sends no probes, collects no OS metadata and restores no approval.",
			"Only the latest retained runs of each layer in the enrolled scope are selected, as the comparison basis describes. Missing, incomplete or newer unknown results never revive older successes.",
			"Read time is separate from the historical assessment anchor. Original sample times and execution outcomes are retained; completion is not proof of successful connectivity or resolution.",
			"A shared local store supplies the observation-device reference. Stored interface metadata cannot prove an unchanged route or network. Run audits carry the controller's stamp, which shows pauses and restarts between saved checks only; they do not provide a binding-change timeline.",
			"The ICMP target's gateway role is unverified. DNS errors are replies, not packet loss. No local-link measurement is supplied by this adapter; HTTPS describes only the selected endpoint and request, and no internet, security or coverage verdict is made.",
		}}
	binding, _, err := h.enrolledGatewayBinding(ctx)
	if errors.Is(err, localapi.ErrReadTargetNotFound) {
		return out, nil
	}
	if err != nil {
		return api.QualityDiagnosis{}, err
	}
	reader, ok := h.store.(qualityHistoryReader)
	if !ok {
		return api.QualityDiagnosis{}, storage.ErrQualityHistory
	}
	page, err := reader.ReadQualityHistoryWithHTTPS(ctx, binding.ScopeID, readAt)
	if errors.Is(err, storage.ErrGatewayHistoryNotFound) || errors.Is(err, storage.ErrResolverHistoryNotFound) || errors.Is(err, storage.ErrHTTPSHistoryNotFound) {
		return api.QualityDiagnosis{}, localapi.ErrReadTargetNotFound
	}
	if err != nil {
		return api.QualityDiagnosis{}, err
	}
	// Automatic cycles that include a DNS check compare as a unit. A
	// gateway-only cycle has nothing to compare with, so one-shot runs are used.
	out.Basis = "one-shot"
	if cycles, ok := h.store.(automaticCycleReader); ok {
		latest, found, err := cycles.ReadLatestAutomaticCycle(ctx, binding.ScopeID, readAt)
		if err != nil {
			return api.QualityDiagnosis{}, err
		}
		if found && latest.ResolverIncluded {
			cycle, err := diagnosisCycle(latest)
			if err != nil {
				return api.QualityDiagnosis{}, err
			}
			out.Basis, out.Cycle, page = "automatic-cycle", &cycle, automaticCyclePage(latest)
		}
	}
	if out.Basis == "one-shot" {
		page = oneShotQualityPage(page)
		out.Limitations = append(out.Limitations, "Runs made by automatic checks are left out; each layer's latest run that a person approved is used.")
	} else {
		out.Limitations = append(out.Limitations, "Only the latest automatic cycle's gateway and DNS runs are compared; HTTPS is not part of automatic cycles. A layer the cycle skipped, or one without a final record, is not replaced by an earlier run.")
	}
	current, _, err := h.enrolledGatewayBinding(ctx)
	if err != nil {
		return api.QualityDiagnosis{}, err
	}
	a, b := slices.Clone(binding.Prefixes), slices.Clone(current.Prefixes)
	slices.Sort(a)
	slices.Sort(b)
	if binding.ScopeID != current.ScopeID || binding.InterfaceName != current.InterfaceName || binding.InterfaceIndex != current.InterfaceIndex || !slices.Equal(a, b) {
		return api.QualityDiagnosis{}, localapi.ErrReadTargetNotFound
	}
	if err := ctx.Err(); err != nil {
		return api.QualityDiagnosis{}, err
	}
	out.Enrolled, out.ScopeID = true, binding.ScopeID
	return diagnoseRetainedQuality(out, page)
}

func diagnoseRetainedQuality(out api.QualityDiagnosis, page storage.QualityHistoryWithHTTPSPage) (api.QualityDiagnosis, error) {
	invalid := func() (api.QualityDiagnosis, error) { return api.QualityDiagnosis{}, storage.ErrQualityHistory }
	if len(page.Gateway.Runs) > storage.MaxGatewayHistoryRuns || len(page.Resolver.Runs) > storage.MaxResolverHistoryRuns || len(page.HTTPS.Runs) > storage.MaxHTTPSHistoryRuns {
		return invalid()
	}
	out.Truncated = page.Gateway.Truncated || page.Resolver.Truncated || page.HTTPS.Truncated
	out.ScanTruncated = page.Gateway.ScanTruncated || page.Resolver.ScanTruncated || page.HTTPS.ScanTruncated
	unknown := func(code, summary, next string) (api.QualityDiagnosis, error) {
		out.Conclusion, out.Confidence, out.Summary, out.NextStep = code, "unknown", summary, next
		return out, nil
	}
	var g *gatewayrun.RetainedRun
	var d *resolverrun.RetainedRun
	var h *httpsrun.RetainedRun
	seen := map[string]bool{}
	for i := range page.Gateway.Runs {
		r := &page.Gateway.Runs[i]
		if !gatewayrun.ValidRunID(r.RunID) || seen["gateway."+r.RunID] || r.ScopeID != out.ScopeID || !webHistoryTime(r.LastAuditAt) || r.LastAuditAt.Before(out.Since) || r.LastAuditAt.After(out.ReadAt) {
			return invalid()
		}
		seen["gateway."+r.RunID] = true
		if g == nil || r.LastAuditAt.After(g.LastAuditAt) {
			g = r
		}
	}
	for i := range page.Resolver.Runs {
		r := &page.Resolver.Runs[i]
		if !resolverrun.ValidRunID(r.RunID) || seen["resolver."+r.RunID] || r.Observer.ScopeID != out.ScopeID || !webHistoryTime(r.LastAuditAt) || r.LastAuditAt.Before(out.Since) || r.LastAuditAt.After(out.ReadAt) {
			return invalid()
		}
		seen["resolver."+r.RunID] = true
		if d == nil || r.LastAuditAt.After(d.LastAuditAt) {
			d = r
		}
	}
	for i := range page.HTTPS.Runs {
		r := &page.HTTPS.Runs[i]
		if !httpsrun.ValidRunID(r.RunID) || seen["https."+r.RunID] || r.Observer.ScopeID != out.ScopeID || !webHistoryTime(r.LastAuditAt) || r.LastAuditAt.Before(out.Since) || r.LastAuditAt.After(out.ReadAt) {
			return invalid()
		}
		seen["https."+r.RunID] = true
		if h == nil || r.LastAuditAt.After(h.LastAuditAt) {
			h = r
		}
	}
	if h != nil {
		for _, r := range page.HTTPS.Runs {
			if r.RunID != h.RunID && r.LastAuditAt.Equal(h.LastAuditAt) {
				return invalid()
			}
		}
	}
	// Tied latest runs have no authoritative ordering, regardless of input order.
	if g != nil {
		for _, r := range page.Gateway.Runs {
			if r.RunID != g.RunID && r.LastAuditAt.Equal(g.LastAuditAt) {
				return invalid()
			}
		}
	}
	if d != nil {
		for _, r := range page.Resolver.Runs {
			if r.RunID != d.RunID && r.LastAuditAt.Equal(d.LastAuditAt) {
				return invalid()
			}
		}
	}
	var anchor time.Time
	if g != nil {
		item := api.QualityDiagnosisRun{QualityDiagnosisReference: api.QualityDiagnosisReference{Kind: "gateway", RunID: g.RunID}, InterfaceName: g.InterfaceName, InterfaceIndex: g.InterfaceIndex, LastAuditAt: g.LastAuditAt, ExecutionOutcome: g.Outcome, SampleStatus: "no-measurement"}
		if !g.TerminalRetained {
			item.SampleStatus = "missing-terminal"
		} else if m := g.Measurement; m != nil {
			if gatewayrun.ValidateMeasurement(*m, g.LastAuditAt) != nil {
				return invalid()
			}
			item.SampleStatus = "incomplete"
			start := m.StartedAt
			item.StartedAt = &start
			if m.CompletedAt != nil {
				end := *m.CompletedAt
				item.CompletedAt = &end
			}
			if m.Complete {
				item.SampleStatus = "recorded"
			}
		}
		out.Selected = append(out.Selected, item)
		anchor = g.LastAuditAt
	}
	if d != nil {
		item := api.QualityDiagnosisRun{QualityDiagnosisReference: api.QualityDiagnosisReference{Kind: "resolver", RunID: d.RunID}, InterfaceName: d.Observer.InterfaceName, InterfaceIndex: d.Observer.InterfaceIndex, LastAuditAt: d.LastAuditAt, ExecutionOutcome: d.Outcome, SampleStatus: "no-measurement",
			Selection: &api.ResolverHistorySelection{ID: d.Selection.ID, ResolverID: d.Selection.ResolverID, QueryID: d.Selection.QueryID, Family: string(d.Selection.Family), Transport: string(d.Selection.Transport), QueryType: string(d.Selection.QueryType), Expect: string(d.Selection.Expect)}}
		if !d.TerminalRetained {
			item.SampleStatus = "missing-terminal"
		} else if m := d.Measurement; m != nil {
			start, end := m.StartedAt, m.CompletedAt
			item.StartedAt, item.CompletedAt = &start, &end
			item.SampleStatus = "incomplete"
			if m.Exchange == nq.DNSResponseReceived || m.Exchange == nq.DNSTimeout || m.Exchange == nq.DNSTransportError {
				item.SampleStatus = "recorded"
			}
		}
		out.Selected = append(out.Selected, item)
		if d.LastAuditAt.After(anchor) {
			anchor = d.LastAuditAt
		}
	}
	if h != nil {
		history := httpsHistoryRun(*h)
		if _, err := validatedHTTPSHistoryRun(history, out.ReadAt); err != nil {
			return invalid()
		}

		item := api.QualityDiagnosisRun{QualityDiagnosisReference: api.QualityDiagnosisReference{Kind: "https", RunID: h.RunID}, InterfaceName: h.Observer.InterfaceName, InterfaceIndex: h.Observer.InterfaceIndex, LastAuditAt: h.LastAuditAt, ExecutionOutcome: h.Outcome, SampleStatus: "no-measurement", HTTPS: &history}
		if !h.TerminalRetained {
			item.SampleStatus = "missing-terminal"
		} else if m := h.Measurement; m != nil {
			start, end := m.StartedAt, m.CompletedAt
			item.StartedAt, item.CompletedAt = &start, &end
			item.SampleStatus = "recorded"
			if m.Exchange == nq.HTTPSIncomplete || m.Exchange == nq.HTTPSNotMeasured {
				item.SampleStatus = "incomplete"
			}
		}
		out.Selected = append(out.Selected, item)
		if h.LastAuditAt.After(anchor) {
			anchor = h.LastAuditAt
		}
	}
	if !anchor.IsZero() {
		out.AssessmentAt = &anchor
	}
	if out.Truncated || out.ScanTruncated {
		return unknown("history-incomplete", "The bounded history read is incomplete; no comparison is made.", "Inspect individual retained runs and the history limits. Missing history does not prove that no traffic was sent.")
	}
	if code := qualityDiagnosisPrecondition(out.Selected, anchor); code != "" {
		summaries := map[string]string{
			"insufficient-evidence":        "At least two layers with usable samples from a comparable time window are needed.",
			"latest-run-unmeasured":        "At least one latest retained run has no complete usable sample for comparison.",
			"observation-context-mismatch": "The latest runs do not describe the same interface and transport family.",
			"observations-too-far-apart":   "The latest runs are outside the supported comparison window.",
		}
		return unknown(code, summaries[code], "Inspect the original samples, observation context and execution outcomes. Any new check requires separate native approval; older successes cannot replace newer unknowns.")
	}
	var stamped []stampedRun
	if g != nil {
		stamped = append(stamped, stampedRun{{g.AuthorizedAt, g.AuthorizationStamp}, {g.AdmittedAt, g.AdmissionStamp}, {g.TerminalAt, g.TerminalStamp}})
	}
	if d != nil {
		stamped = append(stamped, stampedRun{{d.AuthorizedAt, d.AuthorizationStamp}, {d.AdmittedAt, d.AdmissionStamp}, {d.TerminalAt, d.TerminalStamp}})
	}
	if h != nil {
		stamped = append(stamped, stampedRun{{h.AuthorizedAt, h.AuthorizationStamp}, {h.AdmittedAt, h.AdmissionStamp}, {h.TerminalAt, h.TerminalStamp}})
	}
	continuity, err := diagnoseControllerContinuity(stamped)
	if err != nil {
		return invalid()
	}
	switch continuity.conclusion {
	case conclusionContinuityUnknown:
		return unknown(continuity.conclusion, "These saved checks cannot show whether the controller recorded a gap in its health checks, restarted or had its clock reset between them.",
			"Run the checks again so the controller can stamp them. Any new check requires separate native approval; older successes cannot replace newer unknowns.")
	case conclusionObservationGap:
		out.ControllerGap = continuity.gap
		if continuity.gap.Kind == controllerGapRestarted {
			return unknown(continuity.conclusion, "The controller restarted, or its clock was reset, between these checks, so they were not observed in one continuous controller run.",
				"Run the checks again close together. Any new check requires separate native approval; a restart or clock reset is not a network result.")
		}
		return unknown(continuity.conclusion, "The controller recorded a gap in its regular health checks while these checks were taken, so they are not comparable. The computer may have slept, or the controller was held up or could not read its clock; the missing time is not network loss.",
			"Run the checks again. Any new check requires separate native approval; a gap in the controller's health checks is not a network result.")
	case conclusionClockChanged:
		return unknown(continuity.conclusion, "The saved times of these checks disagree with the controller's own clock by more than a second. The computer's clock may have been changed, or the controller stalled while saving them, so they are not compared.",
			"Run the checks again. Any new check requires separate native approval; a timing mismatch is not a network result.")
	}
	out.Limitations = append(out.Limitations, qualityContinuityLimitation)
	first := out.Selected[0]
	family := diagnosisRunFamily(first)
	observer := nq.Observer{ScopeID: out.ScopeID, SensorID: "gateway-run-audit", InterfaceName: first.InterfaceName, InterfaceIndex: first.InterfaceIndex}
	start := *first.StartedAt
	for _, r := range out.Selected {
		if r.StartedAt.Before(start) {
			start = *r.StartedAt
		}
	}
	in := nq.CorroborationInput{NetworkDeviceID: "local-controller-audits", ResolverDeviceID: "local-controller-audits", Family: nq.AddressFamily(family), MaxCompletionSkew: qualityCompletionSkew,
		Network:   nq.Snapshot{Observer: observer, AsOf: anchor, WindowStart: start, Freshness: 30 * time.Second},
		Resolvers: nq.ResolverSnapshot{Observer: observer, AsOf: anchor, WindowStart: start, Freshness: 30 * time.Second}}
	if g != nil {
		m := g.Measurement
		if gatewayrun.ValidateMeasurement(*m, g.LastAuditAt) != nil {
			return invalid()
		}
		outcome := nq.OutcomeSucceeded
		if m.Replies == 0 {
			outcome = nq.OutcomeFailed
		} else if m.Replies < m.AcceptedRequests {
			outcome = nq.OutcomePartial
		}
		id := "gateway." + g.RunID
		in.Network.Targets = []nq.Target{{ID: id, Layer: nq.LayerGateway, Method: nq.MethodICMP, Family: nq.FamilyIPv4}}
		in.Network.Measurements = []nq.Measurement{{ID: id, TargetID: id, Observer: observer, StartedAt: m.StartedAt, CompletedAt: *m.CompletedAt, Outcome: outcome, Attempts: m.AcceptedRequests, Successes: m.Replies}}
	}
	if d != nil {
		e := resolverrun.Event{SchemaVersion: d.SchemaVersion, RunID: d.RunID, State: "finished", Outcome: d.Outcome, Reason: d.Reason, At: d.LastAuditAt, Profile: d.Profile, Selection: d.Selection, Observer: d.Observer, Measurement: d.Measurement}
		if resolverrun.ValidateEvent(e) != nil {
			return invalid()
		}
		dm := d.Measurement
		sample := nq.ResolverMeasurement{ID: "resolver." + d.RunID, Selection: d.Selection, Observer: d.Observer, StartedAt: dm.StartedAt, CompletedAt: dm.CompletedAt, Exchange: dm.Exchange, Request: dm.Request, Gap: dm.Gap, Reply: dm.Reply}
		if dm.ResponseTimeNanoseconds != nil {
			duration := time.Duration(*dm.ResponseTimeNanoseconds)
			sample.ResponseTime = &duration
		}
		in.Resolvers.Observer = d.Observer
		in.Resolvers.Selections = []nq.ResolverSelection{d.Selection}
		in.Resolvers.Measurements = []nq.ResolverMeasurement{sample}
	}
	if h != nil {
		m := h.Measurement
		sample := nq.HTTPSMeasurement{ID: "https." + h.RunID, Selection: h.Selection, Observer: h.Observer, StartedAt: m.StartedAt, CompletedAt: m.CompletedAt, Exchange: m.Exchange, Request: m.Request, Stage: m.Stage, Gap: m.Gap, StatusCode: m.StatusCode}
		if m.ResponseTimeNanoseconds != nil {
			duration := time.Duration(*m.ResponseTimeNanoseconds)
			sample.ResponseTime = &duration
		}
		in.HTTPSDeviceID = "local-controller-audits"
		in.HTTPS = &nq.HTTPSSnapshot{Observer: h.Observer, AsOf: anchor, WindowStart: start, Freshness: 30 * time.Second, Selections: []nq.HTTPSSelection{h.Selection}, Measurements: []nq.HTTPSMeasurement{sample}}
	}
	result, err := nq.Corroborate(in)
	if err != nil {
		return invalid()
	}
	out.Conclusion, out.Confidence, out.Summary, out.NextStep = result.Conclusion, string(result.Confidence), "Historical comparison: "+result.Summary, result.NextStep
	out.Limitations = append(out.Limitations, result.Limitations...)
	for _, id := range result.Compared {
		found := false
		for _, r := range out.Selected {
			if id == r.Kind+"."+r.RunID {
				out.Compared = append(out.Compared, r.QualityDiagnosisReference)
				found = true
				break
			}
		}
		if !found {
			return invalid()
		}
	}
	if len(out.Compared) > 0 {
		start, end := result.EvidenceStart, result.EvidenceEnd
		out.EvidenceStart, out.EvidenceEnd = &start, &end
	}
	return out, nil
}

func diagnosisRunFamily(r api.QualityDiagnosisRun) string {
	if r.Kind == "resolver" && r.Selection != nil {
		return r.Selection.Family
	}
	if r.Kind == "https" && r.HTTPS != nil {
		return r.HTTPS.Selection.Family
	}
	return "ipv4"
}

// All selected layers must be usable. Do not cherry-pick a convenient subset
// when a newer unknown, incompatible context or stale sample is present.
func qualityDiagnosisPrecondition(selected []api.QualityDiagnosisRun, anchor time.Time) string {
	if len(selected) < 2 {
		return "insufficient-evidence"
	}
	for _, r := range selected {
		if r.SampleStatus != "recorded" {
			return "latest-run-unmeasured"
		}
	}
	first := selected[0]
	for _, r := range selected {
		if r.InterfaceName != first.InterfaceName || r.InterfaceIndex != first.InterfaceIndex || diagnosisRunFamily(r) != diagnosisRunFamily(first) {
			return "observation-context-mismatch"
		}
	}
	for _, r := range selected {
		if anchor.Sub(*r.StartedAt) > nq.MaxWindow {
			return "observations-too-far-apart"
		}
	}
	for _, r := range selected {
		if anchor.Sub(*r.CompletedAt) >= qualityCompletionSkew {
			return "insufficient-evidence"
		}
	}
	return ""
}

type controllerContinuity struct {
	conclusion string // empty when the selected runs were observed continuously
	gap        *api.QualityDiagnosisControllerGap
}

// stampedEvent is one retained phase's wall-clock event time and its
// controller stamp, when it has one.
type stampedEvent struct {
	at    time.Time
	stamp *runstamp.Stamp
}

// stampedRun is one selected run's authorization, admission and terminal
// events.
type stampedRun [3]stampedEvent

// diagnoseControllerContinuity decides from the selected runs' controller
// stamps whether one controller ran without a recorded pause from the
// earliest stamp to the latest, and then whether the wall clock that timed the
// runs kept pace with the controller's own clock throughout. An error means
// the stamps contradict each other or a stamped event has no usable time.
func diagnoseControllerContinuity(selected []stampedRun) (controllerContinuity, error) {
	var events []stampedEvent
	for _, r := range selected {
		if r[1].stamp == nil || r[2].stamp == nil {
			return controllerContinuity{conclusion: conclusionContinuityUnknown}, nil
		}
		for _, e := range r {
			if e.stamp == nil {
				continue
			}
			if !webHistoryTime(e.at) {
				return controllerContinuity{}, runstamp.ErrInvalid
			}
			events = append(events, e)
		}
	}
	if len(events) == 0 {
		return controllerContinuity{conclusion: conclusionContinuityUnknown}, nil
	}
	for _, e := range events {
		if e.stamp.Validate() != nil {
			return controllerContinuity{}, runstamp.ErrInvalid
		}
		// A run's own phases may span a restart or clock reset too.
		if e.stamp.Lifetime != events[0].stamp.Lifetime {
			return controllerContinuity{conclusion: conclusionObservationGap, gap: &api.QualityDiagnosisControllerGap{Kind: controllerGapRestarted}}, nil
		}
	}
	// One controller's stamps form one consistent timeline in reading order,
	// whichever run wrote them. Equal readings are ordered by count, so two
	// readings of one instant with different counts are a contradiction.
	ordered := make([]runstamp.Stamp, 0, len(events))
	for _, e := range events {
		ordered = append(ordered, *e.stamp)
	}
	slices.SortFunc(ordered, func(a, b runstamp.Stamp) int {
		if a.ElapsedNS != b.ElapsedNS {
			return cmp.Compare(a.ElapsedNS, b.ElapsedNS)
		}
		return cmp.Compare(a.GapCount, b.GapCount)
	})
	for i := 1; i < len(ordered); i++ {
		if _, _, ok := runstamp.Between(ordered[i-1], ordered[i]); !ok {
			return controllerContinuity{}, runstamp.ErrInvalid
		}
	}
	// The span runs from the earliest stamp, normally an authorization, to the
	// latest, a terminal record. The run controls give an authorized or
	// admitted event the stamp taken before its wall-clock read and a finished
	// event the one taken after, so a suspend just outside an event's bracket
	// closes at a stamp inside this span and is counted here, before the
	// wall-clock check below can mistake it for a clock change. A stall inside
	// a bracket longer than runstamp.MaxStampBracket leaves the event unstamped.
	first, last := ordered[0], ordered[len(ordered)-1]
	gaps, paused, ok := runstamp.Between(first, last)
	if !ok {
		return controllerContinuity{}, runstamp.ErrInvalid
	}
	if gaps > 0 {
		// Round up, so that any paused time is reported as at least 1 ms.
		ms := paused / int64(time.Millisecond)
		if paused%int64(time.Millisecond) != 0 {
			ms++
		}
		return controllerContinuity{conclusion: conclusionObservationGap, gap: &api.QualityDiagnosisControllerGap{Kind: controllerGapPaused, GapCount: gaps, PausedMS: ms}}, nil
	}
	// The controller ran throughout, so its clock and the wall clock should
	// have advanced together between any two stamped events, within one run
	// or across runs. The wall-clock policy compared the runs' saved times; a
	// wall clock set back or forward between any two events makes them not
	// comparable. The run controls lock only on a rollback they see and on an
	// overlong run, so a forward step inside one run is caught only here.
	for i := range events {
		for j := i + 1; j < len(events); j++ {
			a, b := events[i], events[j]
			wall := b.at.Sub(a.at)
			elapsed := time.Duration(b.stamp.ElapsedNS - a.stamp.ElapsedNS)
			// Compare without subtracting the two, which could overflow.
			if elapsed > wall+stampWallTolerance || elapsed < wall-stampWallTolerance {
				return controllerContinuity{conclusion: conclusionClockChanged}, nil
			}
		}
	}
	return controllerContinuity{}, nil
}
