package devicewatch

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/capability"
	sharedcoverage "github.com/fijimunkii/cozysoc/internal/controller/coverage"
)

func TestEnrolledNeighborFamiliesFollowEnrolledPrefixes(t *testing.T) {
	tests := []struct {
		name     string
		prefixes []string
		want     NeighborFamilies
	}{
		{name: "IPv4 only", prefixes: []string{"192.168.1.0/24"}, want: NeighborFamilies{IPv4: true, Interface: "en0"}},
		{name: "IPv4 with link-local IPv6", prefixes: []string{"192.168.1.0/24", "fe80::/64"}, want: NeighborFamilies{IPv4: true, IPv6: true, Interface: "en0"}},
		{name: "dual stack", prefixes: []string{"192.168.1.0/24", "2001:db8::/64", "fe80::/64"}, want: NeighborFamilies{IPv4: true, IPv6: true, Interface: "en0"}},
		{name: "IPv6 only", prefixes: []string{"2001:db8::/64", "fe80::/64"}, want: NeighborFamilies{IPv6: true, Interface: "en0"}},
		{name: "IPv6 with link-local IPv4", prefixes: []string{"169.254.0.0/16", "2001:db8::/64"}, want: NeighborFamilies{IPv4: true, IPv6: true, Interface: "en0"}},
		{name: "unreadable binding expects both", prefixes: []string{"not-a-prefix"}, want: NeighborFamilies{IPv4: true, IPv6: true}},
		{name: "empty binding expects both", want: NeighborFamilies{IPv4: true, IPv6: true}},
		{name: "IPv4-mapped IPv6 prefix expects both and keeps the interface", prefixes: []string{"192.168.1.0/24", "::ffff:192.0.2.0/120"}, want: NeighborFamilies{IPv4: true, IPv6: true, Interface: "en0"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := EnrolledNeighborFamilies(ScopeBinding{InterfaceName: "en0", InterfaceIndex: 7, Prefixes: test.prefixes})
			if got != test.want {
				t.Fatalf("families = %+v, want %+v", got, test.want)
			}
		})
	}
	if unset := (NeighborFamilies{}); !unset.expects("ipv4") || !unset.expects("ipv6") {
		t.Fatal("unset families removed an expected source")
	}
}

func TestCoverageFollowsEnrolledAddressFamilies(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	ipv4Only := []string{"192.168.1.0/24"}
	linkLocalIPv6 := []string{"192.168.1.0/24", "fe80::/64"}
	dualStack := []string{"192.168.1.0/24", "2001:db8::/64", "fe80::/64"}
	ipv6Only := []string{"2001:db8::/64", "fe80::/64"}

	tests := []struct {
		name           string
		prefixes       []string
		noEvidence     bool
		status         string
		arpAvailable   bool
		ndpAvailable   bool
		wantState      CoverageState
		wantReason     string
		wantSignal     capability.VerificationSignalStatus
		wantSources    map[string]CoverageSourceState
		wantConfigured []string
		wantVerified   []string
		wantUnverified []string
		wantFamilyGap  string
	}{
		{
			name: "IPv4-only scope with ARP healthy", prefixes: ipv4Only,
			status: "partial", arpAvailable: true, ndpAvailable: true,
			wantState: CoverageActiveLimited, wantReason: "fresh-limited", wantSignal: capability.SignalFresh,
			wantSources:    map[string]CoverageSourceState{"arp-cache": CoverageSourceCurrent},
			wantConfigured: []string{"ipv4"}, wantVerified: []string{"ipv4"}, wantFamilyGap: "ipv6-not-enrolled",
		},
		{
			name: "IPv4-only scope ignores a failing NDP utility", prefixes: ipv4Only,
			status: "partial", arpAvailable: true, ndpAvailable: false,
			wantState: CoverageActiveLimited, wantReason: "fresh-limited", wantSignal: capability.SignalFresh,
			wantSources:    map[string]CoverageSourceState{"arp-cache": CoverageSourceCurrent},
			wantConfigured: []string{"ipv4"}, wantVerified: []string{"ipv4"}, wantFamilyGap: "ipv6-not-enrolled",
		},
		{
			name: "IPv4-only scope cannot substitute NDP for a failing ARP source", prefixes: ipv4Only,
			status: "partial", arpAvailable: false, ndpAvailable: true,
			wantState: CoverageDegraded, wantReason: "source-unavailable", wantSignal: capability.SignalFailed,
			wantSources:    map[string]CoverageSourceState{"arp-cache": CoverageSourceUnavailable},
			wantConfigured: []string{"ipv4"}, wantUnverified: []string{"ipv4"}, wantFamilyGap: "ipv6-not-enrolled",
		},
		{
			name: "IPv4-only scope before the first sample", prefixes: ipv4Only, noEvidence: true,
			wantState: CoverageUnverified, wantReason: "no-evidence", wantSignal: capability.SignalMissing,
			wantSources:    map[string]CoverageSourceState{"arp-cache": CoverageSourceMissing},
			wantConfigured: []string{"ipv4"}, wantUnverified: []string{"ipv4"}, wantFamilyGap: "ipv6-not-enrolled",
		},
		{
			name: "dual-stack scope healthy", prefixes: dualStack,
			status: "partial", arpAvailable: true, ndpAvailable: true,
			wantState: CoverageActiveLimited, wantReason: "fresh-limited", wantSignal: capability.SignalFresh,
			wantSources:    map[string]CoverageSourceState{"arp-cache": CoverageSourceCurrent, "ndp-cache": CoverageSourceCurrent},
			wantConfigured: []string{"ipv4", "ipv6"}, wantVerified: []string{"ipv4", "ipv6"},
		},
		{
			name: "dual-stack scope with an NDP gap stays degraded", prefixes: dualStack,
			status: "partial", arpAvailable: true, ndpAvailable: false,
			wantState: CoverageDegraded, wantReason: "source-partial", wantSignal: capability.SignalFailed,
			wantSources:    map[string]CoverageSourceState{"arp-cache": CoverageSourceCurrent, "ndp-cache": CoverageSourceUnavailable},
			wantConfigured: []string{"ipv4", "ipv6"}, wantVerified: []string{"ipv4"}, wantUnverified: []string{"ipv6"},
		},
		{
			name: "link-local-only IPv6 still expects NDP", prefixes: linkLocalIPv6,
			status: "partial", arpAvailable: true, ndpAvailable: false,
			wantState: CoverageDegraded, wantReason: "source-partial", wantSignal: capability.SignalFailed,
			wantSources:    map[string]CoverageSourceState{"arp-cache": CoverageSourceCurrent, "ndp-cache": CoverageSourceUnavailable},
			wantConfigured: []string{"ipv4", "ipv6"}, wantVerified: []string{"ipv4"}, wantUnverified: []string{"ipv6"},
		},
		{
			name: "IPv6-only scope ignores a failing ARP utility", prefixes: ipv6Only,
			status: "partial", arpAvailable: false, ndpAvailable: true,
			wantState: CoverageActiveLimited, wantReason: "fresh-limited", wantSignal: capability.SignalFresh,
			wantSources:    map[string]CoverageSourceState{"ndp-cache": CoverageSourceCurrent},
			wantConfigured: []string{"ipv6"}, wantVerified: []string{"ipv6"}, wantFamilyGap: "ipv4-not-enrolled",
		},
		{
			name: "both utilities failing degrades every scope", prefixes: ipv4Only,
			status: "unavailable", arpAvailable: false, ndpAvailable: false,
			wantState: CoverageDegraded, wantReason: "source-unavailable", wantSignal: capability.SignalFailed,
			wantSources:    map[string]CoverageSourceState{"arp-cache": CoverageSourceUnavailable},
			wantConfigured: []string{"ipv4"}, wantUnverified: []string{"ipv4"}, wantFamilyGap: "ipv6-not-enrolled",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			families := EnrolledNeighborFamilies(ScopeBinding{InterfaceName: "en0", InterfaceIndex: 7, Prefixes: test.prefixes})
			reader := fakeCoverageReader{}
			if !test.noEvidence {
				reader = fakeCoverageReader{ok: true, sample: coverageDetailFixture(t, now.Add(-time.Minute), test.status, test.arpAvailable, test.ndpAvailable, 0)}
			}

			report, err := CurrentCoverage(context.Background(), reader, "scope.home", families, now)
			if err != nil {
				t.Fatal(err)
			}
			if report.State != test.wantState || report.Reason != test.wantReason || report.NextStep == "" {
				t.Fatalf("coverage = state %s reason %s next step %q", report.State, report.Reason, report.NextStep)
			}
			gotSources := map[string]CoverageSourceState{}
			for _, source := range report.Sources {
				gotSources[source.ID] = source.State
			}
			if len(gotSources) != len(test.wantSources) {
				t.Fatalf("sources = %+v, want %+v", gotSources, test.wantSources)
			}
			for id, state := range test.wantSources {
				if gotSources[id] != state {
					t.Fatalf("sources = %+v, want %+v", gotSources, test.wantSources)
				}
			}

			signal, err := coverageVerificationSignal(context.Background(), reader, "scope.home", families, now)
			if err != nil {
				t.Fatal(err)
			}
			if signal.Status != test.wantSignal {
				t.Fatalf("verification signal = %+v, want %s", signal, test.wantSignal)
			}

			contract, err := CoverageContract(report, healthyCoverageOperational())
			if err != nil {
				t.Fatal(err)
			}
			point := contract.ObservationPoints[0]
			if contract.State != sharedcoverage.State(test.wantState) || len(point.Sources) != len(test.wantSources) {
				t.Fatalf("shared coverage = %+v", contract)
			}
			if got := sharedFamilies(point.Scope.Configured); !slices.Equal(got, test.wantConfigured) {
				t.Fatalf("configured families = %v, want %v", got, test.wantConfigured)
			}
			if got := sharedFamilies(point.Scope.Verified); !slices.Equal(got, test.wantVerified) {
				t.Fatalf("verified families = %v, want %v", got, test.wantVerified)
			}
			if got := sharedFamilies(point.Scope.ExpectedUnverified); !slices.Equal(got, test.wantUnverified) {
				t.Fatalf("expected-unverified families = %v, want %v", got, test.wantUnverified)
			}

			var familyGaps []string
			for _, gap := range point.Gaps {
				if gap.Kind != "address-family-not-enrolled" {
					continue
				}
				familyGaps = append(familyGaps, gap.ID)
				family := strings.TrimSuffix(gap.ID, "-not-enrolled")
				if !slices.Equal(sharedFamilies(gap.Dimensions), []string{family}) || !strings.Contains(gap.Summary, "not applicable") || !strings.Contains(gap.Detail, "not a source failure") {
					t.Fatalf("family gap = %+v", gap)
				}
			}
			var wantFamilyGaps []string
			if test.wantFamilyGap != "" {
				wantFamilyGaps = []string{test.wantFamilyGap}
			}
			if !slices.Equal(familyGaps, wantFamilyGaps) {
				t.Fatalf("family gaps = %v, want %v", familyGaps, wantFamilyGaps)
			}
		})
	}
}

func TestCoverageAlwaysListsPassiveObservationLimits(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	tests := []struct {
		name     string
		families NeighborFamilies
		reader   fakeCoverageReader
	}{
		{name: "no evidence", families: DualStackNeighborFamilies(), reader: fakeCoverageReader{}},
		{name: "healthy dual stack", families: DualStackNeighborFamilies(), reader: fakeCoverageReader{ok: true, sample: coverageDetailFixture(t, now.Add(-time.Minute), "partial", true, true, 1)}},
		{name: "healthy IPv4 only", families: NeighborFamilies{IPv4: true}, reader: fakeCoverageReader{ok: true, sample: coverageDetailFixture(t, now.Add(-time.Minute), "partial", true, true, 1)}},
		{name: "source gap", families: DualStackNeighborFamilies(), reader: fakeCoverageReader{ok: true, sample: coverageDetailFixture(t, now.Add(-time.Minute), "partial", true, false, 1)}},
		{name: "stale", families: DualStackNeighborFamilies(), reader: fakeCoverageReader{ok: true, sample: coverageDetailFixture(t, now.Add(-time.Hour), "partial", true, true, 1)}},
		{name: "invalid evidence", families: DualStackNeighborFamilies(), reader: fakeCoverageReader{ok: true, sample: coverageDetailFixture(t, now.Add(-time.Minute), "unavailable", true, false, 1)}},
	}
	wantKinds := map[string]string{
		"host-neighbor-cache-only":       "observation-point-limited",
		"isolated-segments-not-observed": "scope-not-observed",
		"restricted-broadcast-multicast": "observation-point-limited",
		"no-traffic-monitoring":          "direction-not-observed",
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			report, err := CurrentCoverage(context.Background(), test.reader, "scope.home", test.families, now)
			if err != nil {
				t.Fatal(err)
			}
			contract, err := CoverageContract(report, healthyCoverageOperational())
			if err != nil {
				t.Fatal(err)
			}
			gaps := map[string]sharedcoverage.Gap{}
			for _, gap := range contract.ObservationPoints[0].Gaps {
				gaps[gap.ID] = gap
			}
			for id, kind := range wantKinds {
				if gaps[id].Kind != kind {
					t.Fatalf("limit %s = %+v, want kind %s", id, gaps[id], kind)
				}
			}
			if isolation := gaps["isolated-segments-not-observed"]; !strings.Contains(isolation.Summary, "Client-isolated") {
				t.Fatalf("client isolation limit = %+v", isolation)
			}
			restricted := gaps["restricted-broadcast-multicast"]
			if !strings.Contains(restricted.Summary, "broadcast or multicast") || !strings.Contains(restricted.Detail, "cannot detect") || !strings.Contains(restricted.Detail, "on behalf of other devices") || !strings.Contains(restricted.NextStep, "number of devices on the network") {
				t.Fatalf("restricted broadcast/multicast limit = %+v", restricted)
			}
		})
	}
}

func sharedFamilies(dimensions []sharedcoverage.Dimension) []string {
	var families []string
	for _, dimension := range dimensions {
		if dimension.Kind == sharedcoverage.DimensionAddressFamily {
			families = append(families, dimension.Value)
		}
	}
	slices.Sort(families)
	return families
}

// The expected families come from one enrolled interface. A sample naming a
// different interface must not have those expectations applied to it: with ARP
// current and NDP unavailable it would otherwise read as healthy IPv4-only
// coverage of an interface that was never enrolled.
func TestCoverageRejectsEvidenceFromAnotherInterface(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	// The fixture samples name en0.
	ndpDown := fakeCoverageReader{ok: true, sample: coverageDetailFixture(t, now.Add(-time.Minute), "partial", true, false, 0)}
	bothCurrent := fakeCoverageReader{ok: true, sample: coverageDetailFixture(t, now.Add(-time.Minute), "partial", true, true, 0)}
	ipv4Only := []string{"192.168.1.0/24"}
	dualStack := []string{"192.168.1.0/24", "2001:db8::/64"}
	mapped := []string{"192.168.1.0/24", "::ffff:192.0.2.0/120"}
	for name, test := range map[string]struct {
		reader        fakeCoverageReader
		interfaceName string
		prefixes      []string
		wantState     CoverageState
		wantReason    string
	}{
		"enrolled interface":                           {reader: ndpDown, interfaceName: "en0", prefixes: ipv4Only, wantState: CoverageActiveLimited, wantReason: "fresh-limited"},
		"a different interface":                        {reader: ndpDown, interfaceName: "en1", prefixes: ipv4Only, wantState: CoverageDegraded, wantReason: "invalid-evidence"},
		"a different interface with healthy sources":   {reader: bothCurrent, interfaceName: "en1", prefixes: dualStack, wantState: CoverageDegraded, wantReason: "invalid-evidence"},
		"a different interface behind a mapped prefix": {reader: bothCurrent, interfaceName: "en1", prefixes: mapped, wantState: CoverageDegraded, wantReason: "invalid-evidence"},
	} {
		t.Run(name, func(t *testing.T) {
			families := EnrolledNeighborFamilies(ScopeBinding{InterfaceName: test.interfaceName, InterfaceIndex: 7, Prefixes: test.prefixes})
			report, err := CurrentCoverage(context.Background(), test.reader, "scope.home", families, now)
			if err != nil {
				t.Fatal(err)
			}
			if report.State != test.wantState || report.Reason != test.wantReason {
				t.Fatalf("coverage = %s/%s, want %s/%s", report.State, report.Reason, test.wantState, test.wantReason)
			}
			if test.wantReason == "invalid-evidence" && (report.InterfaceName != "" || report.Sources[0].State != CoverageSourceUnknown) {
				t.Fatalf("rejected evidence still described the other interface: %+v", report)
			}
		})
	}
}
