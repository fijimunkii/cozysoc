package coverage_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	sharedcoverage "github.com/fijimunkii/cozysoc/internal/controller/coverage"
	"github.com/fijimunkii/cozysoc/internal/controller/devicewatch"
	"github.com/fijimunkii/cozysoc/internal/controller/domain"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// The transition matrix drives the same read path as device-watch.coverage:
// retained evidence in a real store, devicewatch.CurrentCoverage, then
// devicewatch.CoverageContract. Each row states the coverage expected before
// an event and after it. Expected states, source states, verified scope and
// limitations are written out per row from docs/development/coverage.md and
// coverage-contract.md; none of them is read back from a fixture or derived by
// the evaluators under test. Reason tokens are pinned as stable wire values.
//
// Operational health is an input here. Its derivation from runtime, ingestion
// and storage state is covered in the devicewatch package.

const (
	matrixScopeID    = "scope.home"
	matrixSensorID   = "sensor.dw.test"
	qualitySensorID  = "sensor.quality.test"
	securitySensorID = "sensor.security.test"
)

// wantCoverage is one independently stated outcome of the coverage read path.
type wantCoverage struct {
	state  sharedcoverage.State
	reason string
	arp    sharedcoverage.SourceState
	ndp    sharedcoverage.SourceState
	// verified lists the address families current evidence establishes. Every
	// other configured family must be expected-unverified.
	verified []string
	// evidence and evidenceAge describe the evidence window that must stay
	// visible under the aggregate state. A negative age is ahead of the clock.
	evidence    bool
	evidenceAge time.Duration
	// nextStep is the exact aggregate next step when the row's operational
	// input supplies it. A next step is always required.
	nextStep string
}

func (w wantCoverage) aged(age time.Duration) wantCoverage {
	w.evidenceAge = age
	return w
}

type transition struct {
	name   string
	given  step
	before wantCoverage
	when   step
	after  wantCoverage
}

var (
	// Current evidence, both expected sources available, healthy operation.
	wantCurrent = wantCoverage{
		state: sharedcoverage.StateActiveLimited, reason: "fresh-limited",
		arp: sharedcoverage.SourceCurrent, ndp: sharedcoverage.SourceCurrent,
		verified: []string{"ipv4", "ipv6"},
		evidence: true, evidenceAge: time.Minute,
	}
	wantNoEvidence = wantCoverage{
		state: sharedcoverage.StateUnverified, reason: "no-evidence",
		arp: sharedcoverage.SourceExpectedUnverified, ndp: sharedcoverage.SourceExpectedUnverified,
	}
	wantSourceGap = wantCoverage{
		state: sharedcoverage.StateDegraded, reason: "source-partial",
		arp: sharedcoverage.SourceCurrent, ndp: sharedcoverage.SourceUnavailable,
		verified: []string{"ipv4"},
		evidence: true, evidenceAge: time.Minute,
	}
	wantStaleEvidence = wantCoverage{
		state: sharedcoverage.StateStale, reason: "stale-evidence",
		arp: sharedcoverage.SourceStale, ndp: sharedcoverage.SourceStale,
		evidence: true,
	}

	currentEvidence = collects(collection{age: time.Minute, neighbors: 2})
)

func TestCoverageTransitionMatrix(t *testing.T) {
	const (
		restartStep   = "Restart Device Watch before trusting current coverage."
		firstRunStep  = "Wait for the first Device Watch collection to complete."
		wakeStep      = "Wake or reconnect the enrolled Mac."
		collectStep   = "Restore successful collection before trusting current coverage."
		throughput    = "Restore ingestion throughput before trusting newly accepted evidence."
		writeRecovery = "Wait for a successful collection to prove write recovery."
		freeQuota     = "Free Cozy SOC database capacity."
		freeVolume    = "Free space on the state-directory volume."
	)
	lagging := pipelineBecomes(devicewatch.PipelineHealth{State: devicewatch.OperationalDegraded, Reason: "latency", NextStep: throughput})
	disconnected := sensorBecomes(devicewatch.SensorHealth{State: devicewatch.OperationalDisconnected, NextStep: restartStep})
	wantDisconnected := wantCoverage{
		state: sharedcoverage.StateDisconnected, reason: "sensor-disconnected",
		arp: sharedcoverage.SourceCurrent, ndp: sharedcoverage.SourceCurrent,
		verified: []string{"ipv4", "ipv6"},
		evidence: true, evidenceAge: time.Minute,
		nextStep: restartStep,
	}
	// Operational degradation keeps the latest evidence facts underneath.
	degradedOverCurrentEvidence := func(reason, nextStep string) wantCoverage {
		return wantCoverage{
			state: sharedcoverage.StateDegraded, reason: reason,
			arp: sharedcoverage.SourceCurrent, ndp: sharedcoverage.SourceCurrent,
			verified: []string{"ipv4", "ipv6"},
			evidence: true, evidenceAge: time.Minute,
			nextStep: nextStep,
		}
	}

	runTransitions(t, []transition{
		// Evidence transitions with healthy operation.
		{
			name:  "first collection verifies a starting sensor",
			given: sensorBecomes(devicewatch.SensorHealth{State: devicewatch.OperationalStarting, Running: true, NextStep: firstRunStep}),
			before: wantCoverage{
				state: sharedcoverage.StateUnverified, reason: "sensor-starting",
				arp: sharedcoverage.SourceExpectedUnverified, ndp: sharedcoverage.SourceExpectedUnverified,
				nextStep: firstRunStep,
			},
			when:  all(collects(collection{neighbors: 2}), operationRecovers()),
			after: wantCurrent.aged(0),
		},
		{
			name:   "one unavailable source degrades coverage and keeps the working source current",
			given:  currentEvidence,
			before: wantCurrent,
			when:   collects(collection{ndp: sourceUnavailable, neighbors: 1}),
			after:  wantSourceGap.aged(0),
		},
		{
			name:   "restored source returns coverage to active-limited",
			given:  collects(collection{age: time.Minute, ndp: sourceUnavailable, neighbors: 1}),
			before: wantSourceGap,
			when:   collects(collection{neighbors: 2}),
			after:  wantCurrent.aged(0),
		},
		{
			name:   "confirmed permission denial is reported on its own source",
			given:  currentEvidence,
			before: wantCurrent,
			when:   collects(collection{ndp: sourcePermissionDenied, neighbors: 1}),
			after: wantCoverage{
				state: sharedcoverage.StateDegraded, reason: "source-partial",
				arp: sharedcoverage.SourceCurrent, ndp: sharedcoverage.SourcePermissionRequired,
				verified: []string{"ipv4"},
				evidence: true,
			},
		},
		{
			name:   "both sources unavailable leaves nothing verified",
			given:  currentEvidence,
			before: wantCurrent,
			when:   collects(collection{arp: sourceUnavailable, ndp: sourceUnavailable}),
			after: wantCoverage{
				state: sharedcoverage.StateDegraded, reason: "source-unavailable",
				arp: sharedcoverage.SourceUnavailable, ndp: sharedcoverage.SourceUnavailable,
				evidence: true,
			},
		},
		{
			name:   "quiet collection with zero neighbors stays active-limited",
			given:  currentEvidence,
			before: wantCurrent,
			when:   collects(collection{neighbors: 0}),
			after:  wantCurrent.aged(0),
		},
		{
			name:   "evidence exactly three minutes old is still current",
			given:  currentEvidence,
			before: wantCurrent,
			when:   clockAdvances(2 * time.Minute),
			after:  wantCurrent.aged(3 * time.Minute),
		},
		{
			name:   "evidence older than three minutes becomes stale",
			given:  currentEvidence,
			before: wantCurrent,
			when:   clockAdvances(2*time.Minute + time.Second),
			after:  wantStaleEvidence.aged(3*time.Minute + time.Second),
		},
		{
			name:   "new collection recovers stale coverage",
			given:  all(currentEvidence, clockAdvances(4*time.Minute)),
			before: wantStaleEvidence.aged(5 * time.Minute),
			when:   collects(collection{neighbors: 2}),
			after:  wantCurrent.aged(0),
		},
		{
			name:   "replayed historical sample does not make missing evidence current",
			given:  nothing,
			before: wantNoEvidence,
			when:   collects(collection{age: time.Hour, neighbors: 2}),
			after:  wantStaleEvidence.aged(time.Hour),
		},
		{
			name:   "replayed healthy sample does not mask a current source gap",
			given:  collects(collection{age: time.Minute, ndp: sourceUnavailable, neighbors: 1}),
			before: wantSourceGap,
			when:   collects(collection{age: time.Hour, neighbors: 2}),
			after:  wantSourceGap,
		},
		{
			name:   "evidence timestamped ahead of the controller clock is untrusted",
			given:  currentEvidence,
			before: wantCurrent,
			when:   collects(collection{age: -2 * time.Minute, neighbors: 2}),
			after: wantCoverage{
				state: sharedcoverage.StateDegraded, reason: "clock-skew",
				arp: sharedcoverage.SourceUnknown, ndp: sharedcoverage.SourceUnknown,
				evidence: true, evidenceAge: -2 * time.Minute,
			},
		},
		{
			name:   "evidence claiming whole-network traffic visibility fails closed",
			given:  currentEvidence,
			before: wantCurrent,
			when:   collects(collection{neighbors: 2, claimsWholeNetworkTraffic: true}),
			after: wantCoverage{
				state: sharedcoverage.StateDegraded, reason: "invalid-evidence",
				arp: sharedcoverage.SourceUnknown, ndp: sharedcoverage.SourceUnknown,
				evidence: true,
			},
		},

		// Operational transitions over current evidence.
		{
			name:   "stopped runtime disconnects coverage and keeps the last evidence visible",
			given:  currentEvidence,
			before: wantCurrent,
			when:   disconnected,
			after:  wantDisconnected,
		},
		{
			name:   "restarted runtime recovers with a new collection",
			given:  all(currentEvidence, disconnected),
			before: wantDisconnected,
			when:   all(operationRecovers(), collects(collection{neighbors: 2})),
			after:  wantCurrent.aged(0),
		},
		{
			name:   "closed ingestion path disconnects coverage while the sensor still runs",
			given:  currentEvidence,
			before: wantCurrent,
			when:   pipelineBecomes(devicewatch.PipelineHealth{State: devicewatch.OperationalDisconnected, Reason: "closed", NextStep: restartStep}),
			after: wantCoverage{
				state: sharedcoverage.StateDisconnected, reason: "ingestion-closed",
				arp: sharedcoverage.SourceCurrent, ndp: sharedcoverage.SourceCurrent,
				verified: []string{"ipv4", "ipv6"},
				evidence: true, evidenceAge: time.Minute,
				nextStep: restartStep,
			},
		},
		{
			name:   "closed ingestion path outranks a failing sensor collection",
			given:  currentEvidence,
			before: wantCurrent,
			when: all(
				sensorBecomes(devicewatch.SensorHealth{State: devicewatch.OperationalDegraded, Running: true, NextStep: collectStep}),
				pipelineBecomes(devicewatch.PipelineHealth{State: devicewatch.OperationalDisconnected, Reason: "closed", NextStep: restartStep}),
			),
			after: wantCoverage{
				state: sharedcoverage.StateDisconnected, reason: "ingestion-closed",
				arp: sharedcoverage.SourceCurrent, ndp: sharedcoverage.SourceCurrent,
				verified: []string{"ipv4", "ipv6"},
				evidence: true, evidenceAge: time.Minute,
				nextStep: restartStep,
			},
		},
		{
			name:   "missed collections make the sensor and its evidence stale",
			given:  currentEvidence,
			before: wantCurrent,
			when: all(
				clockAdvances(4*time.Minute),
				sensorBecomes(devicewatch.SensorHealth{State: devicewatch.OperationalStale, Running: true, NextStep: wakeStep}),
			),
			after: wantCoverage{
				state: sharedcoverage.StateStale, reason: "sensor-stale",
				arp: sharedcoverage.SourceStale, ndp: sharedcoverage.SourceStale,
				evidence: true, evidenceAge: 5 * time.Minute,
				nextStep: wakeStep,
			},
		},
		{
			name:   "failed collection attempt degrades coverage",
			given:  currentEvidence,
			before: wantCurrent,
			when:   sensorBecomes(devicewatch.SensorHealth{State: devicewatch.OperationalDegraded, Running: true, LastErrorClass: "source-unavailable", NextStep: collectStep}),
			after:  degradedOverCurrentEvidence("sensor-degraded", collectStep),
		},
		{
			name:   "measured ingestion lag degrades coverage without erasing verified scope",
			given:  currentEvidence,
			before: wantCurrent,
			when:   lagging,
			after:  degradedOverCurrentEvidence("ingestion-latency", throughput),
		},
		{
			name:   "queue pressure alone does not degrade coverage",
			given:  currentEvidence,
			before: wantCurrent,
			when:   pipelineBecomes(devicewatch.PipelineHealth{State: devicewatch.OperationalCurrent, Reason: "queue-pressure", QueuePressure: true, NextStep: "Queue utilization is high."}),
			after:  wantCurrent,
		},
		{
			name:   "dropped evidence under backpressure degrades coverage",
			given:  currentEvidence,
			before: wantCurrent,
			when:   pipelineBecomes(devicewatch.PipelineHealth{State: devicewatch.OperationalDegraded, Reason: "backpressure", Dropped: 3, NextStep: throughput}),
			after:  degradedOverCurrentEvidence("ingestion-backpressure", throughput),
		},
		{
			name:   "database quota reached with a current host volume",
			given:  currentEvidence,
			before: wantCurrent,
			when:   databaseBecomes(devicewatch.DatabaseHealth{State: devicewatch.OperationalDegraded, Reason: "quota-reached", NextStep: freeQuota}),
			after:  degradedOverCurrentEvidence("storage-quota-reached", freeQuota),
		},
		{
			name:   "SQLite full with a full host volume reports the diagnosed storage cause",
			given:  currentEvidence,
			before: wantCurrent,
			when: all(
				pipelineBecomes(devicewatch.PipelineHealth{State: devicewatch.OperationalDegraded, Reason: "sqlite-full", NextStep: writeRecovery}),
				databaseBecomes(devicewatch.DatabaseHealth{State: devicewatch.OperationalDegraded, Reason: "filesystem-full", NextStep: freeVolume}),
			),
			after: degradedOverCurrentEvidence("storage-filesystem-full", freeVolume),
		},
		{
			name:   "SQLite full stays degraded until a write proves recovery",
			given:  currentEvidence,
			before: wantCurrent,
			when:   pipelineBecomes(devicewatch.PipelineHealth{State: devicewatch.OperationalDegraded, Reason: "sqlite-full", NextStep: writeRecovery}),
			after:  degradedOverCurrentEvidence("ingestion-sqlite-full", writeRecovery),
		},
	})
}

// Coverage evaluation takes neither findings nor network-quality observations
// as input and writes nothing, so that separation is structural. These rows
// add the remaining executable part: retaining either record in the same scope
// and store leaves the coverage result where the contract says it should be.
func TestCoverageTransitionMatrixKeepsConcernBoundariesSeparate(t *testing.T) {
	const throughput = "Restore ingestion throughput before trusting newly accepted evidence."
	lagging := pipelineBecomes(devicewatch.PipelineHealth{State: devicewatch.OperationalDegraded, Reason: "latency", NextStep: throughput})

	runTransitions(t, []transition{
		{
			name:   "retained security finding does not degrade current coverage",
			given:  currentEvidence,
			before: wantCurrent,
			when:   retainsSecurityFinding(),
			after:  wantCurrent,
		},
		{
			name:   "retained security finding does not clear a source gap",
			given:  collects(collection{age: time.Minute, ndp: sourceUnavailable, neighbors: 1}),
			before: wantSourceGap,
			when:   retainsSecurityFinding(),
			after:  wantSourceGap,
		},
		{
			name:   "poor network quality is not a visibility failure",
			given:  currentEvidence,
			before: wantCurrent,
			when:   retainsQualityObservation("degraded", 350),
			after:  wantCurrent,
		},
		{
			name:   "good network quality does not restore a source gap",
			given:  collects(collection{age: time.Minute, ndp: sourceUnavailable, neighbors: 1}),
			before: wantSourceGap,
			when:   retainsQualityObservation("current", 12),
			after:  wantSourceGap,
		},
		{
			name:   "simultaneous lag, poor quality and finding report only the ingestion cause",
			given:  currentEvidence,
			before: wantCurrent,
			when:   all(lagging, retainsQualityObservation("degraded", 350), retainsSecurityFinding()),
			after: wantCoverage{
				state: sharedcoverage.StateDegraded, reason: "ingestion-latency",
				arp: sharedcoverage.SourceCurrent, ndp: sharedcoverage.SourceCurrent,
				verified: []string{"ipv4", "ipv6"},
				evidence: true, evidenceAge: time.Minute,
				nextStep: throughput,
			},
		},
	})
}

func runTransitions(t *testing.T, transitions []transition) {
	t.Helper()
	for _, test := range transitions {
		t.Run(test.name, func(t *testing.T) {
			world := newMatrixWorld(t)
			test.given(world)
			assertCoverage(t, "before", world, test.before)
			test.when(world)
			assertCoverage(t, "after", world, test.after)
		})
	}
}

func assertCoverage(t *testing.T, phase string, world *matrixWorld, want wantCoverage) {
	t.Helper()
	got := world.coverage()
	if got.CapabilityID != "device-watch" || !got.Configured || len(got.ObservationPoints) != 1 {
		t.Fatalf("%s: coverage report = %+v, want one configured device-watch observation point", phase, got)
	}
	point := got.ObservationPoints[0]

	if got.State != want.state || got.Reason != want.reason {
		t.Errorf("%s: coverage = %s/%s, want %s/%s", phase, got.State, got.Reason, want.state, want.reason)
	}
	if point.State != got.State || point.Reason != got.Reason || point.NextStep != got.NextStep {
		t.Errorf("%s: observation point = %s/%s %q, want it to match the aggregate %s/%s %q", phase, point.State, point.Reason, point.NextStep, got.State, got.Reason, got.NextStep)
	}
	if got.NextStep == "" || (want.nextStep != "" && got.NextStep != want.nextStep) {
		t.Errorf("%s: next step = %q, want %q", phase, got.NextStep, want.nextStep)
	}

	sources := map[string]sharedcoverage.Source{}
	for _, source := range point.Sources {
		sources[source.ID] = source
		if source.State != sharedcoverage.SourceCurrent && source.NextStep == "" {
			t.Errorf("%s: non-current source %s has no next step", phase, source.ID)
		}
	}
	if len(point.Sources) != 2 || sources["arp-cache"].State != want.arp || sources["ndp-cache"].State != want.ndp {
		t.Errorf("%s: sources = %+v, want arp-cache=%s ndp-cache=%s", phase, point.Sources, want.arp, want.ndp)
	}

	wantExpected := []string{}
	for _, family := range []string{"ipv4", "ipv6"} {
		if !slices.Contains(want.verified, family) {
			wantExpected = append(wantExpected, family)
		}
	}
	if verified := addressFamilies(point.Scope.Verified); !slices.Equal(verified, want.verified) {
		t.Errorf("%s: verified address families = %v, want %v", phase, verified, want.verified)
	}
	if expected := addressFamilies(point.Scope.ExpectedUnverified); !slices.Equal(expected, wantExpected) {
		t.Errorf("%s: expected-unverified address families = %v, want %v", phase, expected, wantExpected)
	}
	if len(want.verified) == 0 && len(point.Scope.Verified) != 0 {
		t.Errorf("%s: verified scope = %+v, want none without a current source", phase, point.Scope.Verified)
	}

	if want.evidence {
		wantAt := world.now.Add(-want.evidenceAge)
		if !point.Window.HasEvidence || !point.Window.StartedAt.Equal(wantAt) || !point.Window.EndedAt.Equal(wantAt) {
			t.Errorf("%s: evidence window = %+v, want evidence at %s", phase, point.Window, wantAt)
		}
	} else if point.Window.HasEvidence {
		t.Errorf("%s: evidence window = %+v, want no evidence", phase, point.Window)
	}

	assertDeclaredLimitations(t, phase, point)
}

// assertDeclaredLimitations checks the limits every configured Device Watch
// report must keep, whatever its state: no observed traffic directions, and
// the four curated gaps, each with a next step.
func assertDeclaredLimitations(t *testing.T, phase string, point sharedcoverage.ObservationPoint) {
	t.Helper()
	if len(point.Directions) != 0 {
		t.Errorf("%s: observed directions = %v, want none for neighbor-cache evidence", phase, point.Directions)
	}
	gaps := map[string]sharedcoverage.Gap{}
	for _, gap := range point.Gaps {
		gaps[gap.ID] = gap
		if gap.NextStep == "" {
			t.Errorf("%s: gap %s has no next step", phase, gap.ID)
		}
	}
	for _, id := range []string{"host-neighbor-cache-only", "isolated-segments-not-observed", "restricted-broadcast-multicast", "no-traffic-monitoring"} {
		if _, ok := gaps[id]; !ok {
			t.Errorf("%s: gap %s is missing from %+v", phase, id, point.Gaps)
		}
	}
	if len(point.Gaps) != 4 {
		t.Errorf("%s: gaps = %d, want the 4 curated Device Watch gaps", phase, len(point.Gaps))
	}
	unobserved := slices.Clone(gaps["no-traffic-monitoring"].Directions)
	slices.Sort(unobserved)
	wantUnobserved := []sharedcoverage.Direction{sharedcoverage.DirectionEastWest, sharedcoverage.DirectionEgress, sharedcoverage.DirectionIngress}
	if !slices.Equal(unobserved, wantUnobserved) {
		t.Errorf("%s: no-traffic-monitoring directions = %v, want %v", phase, unobserved, wantUnobserved)
	}
}

func addressFamilies(dimensions []sharedcoverage.Dimension) []string {
	families := []string{}
	for _, dimension := range dimensions {
		if dimension.Kind == sharedcoverage.DimensionAddressFamily {
			families = append(families, dimension.Value)
		}
	}
	slices.Sort(families)
	return families
}

// matrixWorld is what device-watch.coverage evaluates at one instant: the
// evidence retained in the store, the evaluation clock and operational health.
type matrixWorld struct {
	t           *testing.T
	store       *storage.Store
	now         time.Time
	operational devicewatch.OperationalHealth
	collections int
}

func newMatrixWorld(t *testing.T) *matrixWorld {
	t.Helper()
	store, err := storage.Open(t.TempDir(), storage.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	now := time.Unix(1_800_000_000, 0).UTC()
	ctx := context.Background()
	if err := store.CreateNetworkScope(ctx, domain.NetworkScope{
		ID: matrixScopeID, Kind: "lan", EnrolledAt: now.Add(-24 * time.Hour), Metadata: json.RawMessage(`{"fixture":true}`),
	}); err != nil {
		t.Fatal(err)
	}
	for id, kind := range map[string]string{
		matrixSensorID:   "desktop-neighbor-cache",
		qualitySensorID:  "quality-probe",
		securitySensorID: "fixture-detector-input",
	} {
		if err := store.CreateSensor(ctx, domain.Sensor{
			ID: id, ScopeID: matrixScopeID, Kind: kind, Ownership: "builtin",
			RegisteredAt: now.Add(-24 * time.Hour), Metadata: json.RawMessage(`{"fixture":true}`),
		}); err != nil {
			t.Fatal(err)
		}
	}
	return &matrixWorld{t: t, store: store, now: now, operational: healthyOperational()}
}

// coverage mirrors the controller's device-watch.coverage handler.
// The fixture scope carries no enrolled binding, for which the handler expects
// both neighbor families.
func (w *matrixWorld) coverage() sharedcoverage.Report {
	w.t.Helper()
	report, err := devicewatch.CurrentCoverage(context.Background(), w.store, matrixScopeID, devicewatch.DualStackNeighborFamilies(), w.now)
	if err != nil {
		w.t.Fatal(err)
	}
	contract, err := devicewatch.CoverageContract(report, w.operational)
	if err != nil {
		w.t.Fatal(err)
	}
	return contract
}

type sourceReading int

const (
	sourceAvailable sourceReading = iota
	sourceUnavailable
	sourcePermissionDenied
)

// collection is one Device Watch coverage sample in the collector's schema-2
// evidence format. Its evidence time is age behind the evaluation clock.
type collection struct {
	age                       time.Duration
	arp                       sourceReading
	ndp                       sourceReading
	neighbors                 int
	claimsWholeNetworkTraffic bool
}

func (w *matrixWorld) collect(c collection) {
	w.t.Helper()
	source := func(method string, reading sourceReading) map[string]any {
		return map[string]any{
			"method":              method,
			"available":           reading == sourceAvailable,
			"permission_required": reading == sourcePermissionDenied,
		}
	}
	evidence, err := json.Marshal(map[string]any{
		"schema_version":                2,
		"interface":                     "en0",
		"sources":                       []map[string]any{source("arp-cache", c.arp), source("ndp-cache", c.ndp)},
		"neighbors_in_scope":            c.neighbors,
		"observations_inserted":         c.neighbors,
		"observations_deduplicated":     0,
		"whole_network_traffic_visible": c.claimsWholeNetworkTraffic,
		"limitations": []string{
			"passive neighbor caches include only peers the host has recently resolved on the local link",
			"client isolation, other VLANs, and devices behind other observation points may be absent",
			"a successful neighbor snapshot does not provide whole-network traffic visibility",
		},
	})
	if err != nil {
		w.t.Fatal(err)
	}
	status := "partial"
	if c.arp != sourceAvailable && c.ndp != sourceAvailable {
		status = "unavailable"
	}
	w.collections++
	at := w.now.Add(-c.age)
	if err := w.store.InsertCoverageSample(context.Background(), domain.CoverageSample{
		ID: fmt.Sprintf("coverage.matrix.%d", w.collections), ScopeID: matrixScopeID, SensorID: matrixSensorID,
		CapabilityID: "device-watch", Status: status, StartedAt: at, EndedAt: at, SchemaVersion: 2,
		Evidence: evidence, Retention: domain.RetentionShort,
	}); err != nil {
		w.t.Fatal(err)
	}
}

// step is a fixture setup or one event applied to the world.
type step func(*matrixWorld)

func nothing(*matrixWorld) {}

func all(steps ...step) step {
	return func(w *matrixWorld) {
		for _, apply := range steps {
			apply(w)
		}
	}
}

func collects(c collection) step {
	return func(w *matrixWorld) { w.collect(c) }
}

func clockAdvances(d time.Duration) step {
	return func(w *matrixWorld) { w.now = w.now.Add(d) }
}

func sensorBecomes(health devicewatch.SensorHealth) step {
	return func(w *matrixWorld) { w.operational.Sensor = health }
}

func pipelineBecomes(health devicewatch.PipelineHealth) step {
	return func(w *matrixWorld) { w.operational.Pipeline = health }
}

func databaseBecomes(health devicewatch.DatabaseHealth) step {
	return func(w *matrixWorld) { w.operational.Database = health }
}

func operationRecovers() step {
	return func(w *matrixWorld) { w.operational = healthyOperational() }
}

func healthyOperational() devicewatch.OperationalHealth {
	return devicewatch.OperationalHealth{
		Sensor:   devicewatch.SensorHealth{State: devicewatch.OperationalCurrent, Running: true},
		Pipeline: devicewatch.PipelineHealth{State: devicewatch.OperationalCurrent},
		Database: devicewatch.DatabaseHealth{State: devicewatch.OperationalCurrent},
	}
}

// retainsQualityObservation stores a normalized network-quality measurement in
// the scope the coverage read uses.
func retainsQualityObservation(status string, latencyMS int) step {
	return func(w *matrixWorld) {
		w.t.Helper()
		payload, err := json.Marshal(map[string]any{
			"metric":     "gateway-rtt-ms",
			"status":     status,
			"latency_ms": latencyMS,
		})
		if err != nil {
			w.t.Fatal(err)
		}
		inserted, err := w.store.InsertObservation(context.Background(), domain.Observation{
			ID:            "obs.quality.gateway-rtt",
			ScopeID:       matrixScopeID,
			SensorID:      qualitySensorID,
			Kind:          "network-quality",
			SourceStream:  "network-quality",
			SourceKey:     "gateway-rtt:current",
			IngestedAt:    w.now,
			SchemaVersion: domain.SchemaVersion,
			Attribution:   "controller-local-quality-probe",
			Payload:       payload,
			Retention:     domain.RetentionEphemeral,
		})
		if err != nil || !inserted {
			w.t.Fatalf("retain network-quality observation: inserted=%v err=%v", inserted, err)
		}
	}
}

// retainsSecurityFinding stores a detector finding together with the security
// observation it cites as evidence, in the scope the coverage read uses.
func retainsSecurityFinding() step {
	return func(w *matrixWorld) {
		w.t.Helper()
		observation := domain.Observation{
			ID:            "obs.security.connection-scan",
			ScopeID:       matrixScopeID,
			SensorID:      securitySensorID,
			Kind:          "connection-pattern",
			SourceStream:  "security-detector-input",
			SourceKey:     "connection-scan:fixture",
			IngestedAt:    w.now,
			SchemaVersion: domain.SchemaVersion,
			Attribution:   "fixture-security-sensor",
			Payload:       json.RawMessage(`{"connection_attempts":32,"window_seconds":30}`),
			Retention:     domain.RetentionShort,
		}
		inserted, err := w.store.InsertObservation(context.Background(), observation)
		if err != nil || !inserted {
			w.t.Fatalf("retain security observation: inserted=%v err=%v", inserted, err)
		}
		confidence := 0.8
		if err := w.store.InsertFinding(context.Background(), domain.Finding{
			ID:                     "finding.connection-scan",
			ScopeID:                matrixScopeID,
			DetectorID:             "detector.connection-scan",
			DetectorVersion:        "1.0.0",
			Category:               "network-scan",
			Severity:               "medium",
			Confidence:             &confidence,
			ObservedAt:             w.now,
			CreatedAt:              w.now,
			SchemaVersion:          domain.SchemaVersion,
			Payload:                json.RawMessage(`{"summary":"connection pattern crossed the fixture detector threshold"}`),
			EvidenceObservationIDs: []string{observation.ID},
			Retention:              domain.RetentionStandard,
		}); err != nil {
			w.t.Fatalf("retain security finding: %v", err)
		}
	}
}
