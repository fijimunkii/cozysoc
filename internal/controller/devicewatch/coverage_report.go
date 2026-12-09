package devicewatch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"strings"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
)

type CoverageState string

const (
	CoverageUnverified    CoverageState = "unverified"
	CoverageActiveLimited CoverageState = "active-limited"
	CoverageDegraded      CoverageState = "degraded"
	CoverageStale         CoverageState = "stale"
)

type CoverageSourceState string

const (
	CoverageSourceCurrent     CoverageSourceState = "current"
	CoverageSourcePermission  CoverageSourceState = "permission-required"
	CoverageSourceUnavailable CoverageSourceState = "unavailable"
	CoverageSourceStale       CoverageSourceState = "stale"
	CoverageSourceMissing     CoverageSourceState = "missing"
	CoverageSourceUnknown     CoverageSourceState = "unknown"
)

type CoverageSourceDetail struct {
	ID                    string
	AddressFamily         string
	State                 CoverageSourceState
	Observed              bool
	AvailableAtLastSample bool
	NextStep              string
}

type CoverageBlindSpot struct {
	ID       string
	Summary  string
	Detail   string
	NextStep string
}

type CoverageReport struct {
	ScopeID          string
	SensorID         string
	InterfaceName    string
	State            CoverageState
	Reason           string
	HasEvidence      bool
	EvidenceAt       time.Time
	FreshUntil       time.Time
	NeighborsInScope int
	Sources          []CoverageSourceDetail
	BlindSpots       []CoverageBlindSpot
	NextStep         string
}

type CoverageSampleReader interface {
	LatestCoverageSample(context.Context, string, string) (domain.CoverageSample, bool, error)
}

// NeighborFamilies records which neighbor address families an enrolled scope
// can produce in-scope evidence for. A family is expected only when the
// enrolled prefix set contains a prefix of that family, because the collector
// drops every neighbor outside those prefixes. An IPv6 link-local prefix
// counts: enrollment records it and link-local NDP neighbors are persisted.
// The zero value expects both families, so an unset value cannot remove every
// expected source from a report.
//
// Interface, when set, is the enrolled interface the families were read from.
// Evidence naming another interface is then invalid: the expectation must not
// be applied to a sample it was not derived for.
type NeighborFamilies struct {
	IPv4      bool
	IPv6      bool
	Interface string
}

// DualStackNeighborFamilies expects both sources. It is the fallback when the
// enrolled binding cannot be read, so an unreadable scope never hides a source
// failure.
func DualStackNeighborFamilies() NeighborFamilies {
	return NeighborFamilies{IPv4: true, IPv6: true}
}

func EnrolledNeighborFamilies(binding ScopeBinding) NeighborFamilies {
	if ValidateScopeBinding(binding) != nil {
		return DualStackNeighborFamilies()
	}
	var families NeighborFamilies
	for _, raw := range binding.Prefixes {
		prefix, err := netip.ParsePrefix(raw)
		// An IPv4-mapped IPv6 prefix is neither a native ARP nor a native NDP
		// range; enrollment never records one, so do not narrow on it. The
		// binding is still readable, so its interface still constrains evidence.
		if err != nil || prefix.Addr().Is4In6() {
			return NeighborFamilies{IPv4: true, IPv6: true, Interface: binding.InterfaceName}
		}
		if prefix.Addr().Is4() {
			families.IPv4 = true
		} else {
			families.IPv6 = true
		}
	}
	families.Interface = binding.InterfaceName
	return families
}

func (f NeighborFamilies) expects(family string) bool {
	if !f.IPv4 && !f.IPv6 {
		return true
	}
	if family == "ipv4" {
		return f.IPv4
	}
	return f.IPv6
}

type coverageEvidence struct {
	SchemaVersion              int                      `json:"schema_version"`
	Interface                  string                   `json:"interface"`
	Sources                    []coverageEvidenceSource `json:"sources"`
	NeighborsInScope           int                      `json:"neighbors_in_scope"`
	ObservationsInserted       int                      `json:"observations_inserted"`
	ObservationsDeduplicated   int                      `json:"observations_deduplicated"`
	WholeNetworkTrafficVisible bool                     `json:"whole_network_traffic_visible"`
	Limitations                []string                 `json:"limitations"`
}

type coverageEvidenceSource struct {
	Method             NeighborMethod `json:"method"`
	Available          bool           `json:"available"`
	PermissionRequired bool           `json:"permission_required,omitempty"`
}

func CurrentCoverage(ctx context.Context, reader CoverageSampleReader, scopeID string, families NeighborFamilies, now time.Time) (CoverageReport, error) {
	report := CoverageReport{
		ScopeID:    scopeID,
		State:      CoverageUnverified,
		Reason:     "no-evidence",
		Sources:    expectedCoverageSources(missingCoverageSources(), families),
		BlindSpots: deviceWatchBlindSpots(families),
		NextStep:   "Wait for the first Device Watch collection; if evidence does not appear, confirm the enrolled Mac is awake and Device Watch is enabled.",
	}
	if reader == nil {
		return report, nil
	}

	sample, ok, err := reader.LatestCoverageSample(ctx, scopeID, CapabilityID)
	if err != nil {
		return CoverageReport{}, err
	}
	if !ok {
		return report, nil
	}

	report.HasEvidence = true
	report.SensorID = sample.SensorID
	report.EvidenceAt = sample.EndedAt.UTC()
	report.FreshUntil = report.EvidenceAt.Add(coverageFreshnessWindow)

	evidence, err := decodeCoverageEvidence(sample.Evidence)
	if err != nil || sample.SchemaVersion != evidence.SchemaVersion || !coverageStatusConsistent(sample.Status, evidence.Sources) ||
		(families.Interface != "" && evidence.Interface != families.Interface) {
		report.State = CoverageDegraded
		report.Reason = "invalid-evidence"
		report.Sources = expectedCoverageSources(unknownCoverageSources(), families)
		report.NextStep = "Restart the controller; if invalid Device Watch evidence persists, inspect local diagnostics before trusting coverage state."
		return report, nil
	}
	report.InterfaceName = evidence.Interface
	report.NeighborsInScope = evidence.NeighborsInScope
	report.Sources = expectedCoverageSources(currentCoverageSources(evidence.Sources), families)

	now = now.UTC()
	if report.EvidenceAt.After(now.Add(coverageFutureTolerance)) {
		report.State = CoverageDegraded
		report.Reason = "clock-skew"
		for i := range report.Sources {
			report.Sources[i].State = CoverageSourceUnknown
			report.Sources[i].NextStep = "Correct the controller clock before relying on this source timestamp."
		}
		report.NextStep = "Correct the controller clock before relying on Device Watch freshness."
		return report, nil
	}
	if now.Sub(report.EvidenceAt) > coverageFreshnessWindow {
		report.State = CoverageStale
		report.Reason = "stale-evidence"
		for i := range report.Sources {
			report.Sources[i].State = CoverageSourceStale
			report.Sources[i].NextStep = "Wake or reconnect the enrolled Mac and confirm Device Watch is still enabled on this network."
		}
		report.NextStep = "Wake or reconnect the enrolled Mac and confirm Device Watch is still enabled on the enrolled network."
		return report, nil
	}

	// The stored status covers both utilities. The state follows only the
	// sources this scope expects, so a family outside the enrolled prefixes
	// neither degrades coverage nor stands in for an expected source.
	switch unavailable := countUnavailableCoverageSources(report.Sources); {
	case unavailable == 0:
		report.State = CoverageActiveLimited
		report.Reason = "fresh-limited"
		report.NextStep = "Packet and flow visibility needs Traffic Watch, which is not available yet; Device Watch does not show traffic."
	case unavailable < len(report.Sources):
		report.State = CoverageDegraded
		report.Reason = "source-partial"
		if hasPermissionCoverageSource(report.Sources) {
			report.NextStep = "Review the local controller's neighbor-table permissions, then retry Device Watch collection."
		} else {
			report.NextStep = "Restore the unavailable neighbor source if dual-stack device visibility matters; Device Watch remains limited even when both sources are current."
		}
	default:
		report.State = CoverageDegraded
		report.Reason = "source-unavailable"
		if hasPermissionCoverageSource(report.Sources) {
			report.NextStep = "Review the local controller's neighbor-table permissions, then retry Device Watch collection."
		} else {
			report.NextStep = "Check local ARP/NDP neighbor-table access on the enrolled Mac and confirm the interface still matches the enrolled network."
		}
	}
	return report, nil
}

func decodeCoverageEvidence(raw json.RawMessage) (coverageEvidence, error) {
	var evidence coverageEvidence
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&evidence); err != nil {
		return coverageEvidence{}, fmt.Errorf("decode Device Watch coverage evidence: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return coverageEvidence{}, fmt.Errorf("Device Watch coverage evidence contains multiple JSON values")
		}
		return coverageEvidence{}, fmt.Errorf("decode Device Watch coverage evidence trailer: %w", err)
	}
	if evidence.SchemaVersion != 1 && evidence.SchemaVersion != 2 {
		return coverageEvidence{}, fmt.Errorf("unsupported Device Watch coverage evidence schema %d", evidence.SchemaVersion)
	}
	if ValidateEnrollmentInterfaceName(evidence.Interface) != nil {
		return coverageEvidence{}, fmt.Errorf("invalid Device Watch coverage interface")
	}
	if evidence.NeighborsInScope < 0 || evidence.NeighborsInScope > MaxNeighborEntries ||
		evidence.ObservationsInserted < 0 || evidence.ObservationsInserted > MaxNeighborEntries ||
		evidence.ObservationsDeduplicated < 0 || evidence.ObservationsDeduplicated > MaxNeighborEntries ||
		evidence.ObservationsInserted+evidence.ObservationsDeduplicated != evidence.NeighborsInScope {
		return coverageEvidence{}, fmt.Errorf("invalid Device Watch coverage counters")
	}
	if evidence.WholeNetworkTrafficVisible {
		return coverageEvidence{}, fmt.Errorf("Device Watch coverage cannot claim whole-network traffic visibility")
	}
	if len(evidence.Limitations) == 0 || len(evidence.Limitations) > 8 {
		return coverageEvidence{}, fmt.Errorf("invalid Device Watch coverage limitations")
	}
	for _, limitation := range evidence.Limitations {
		if limitation == "" || len(limitation) > 512 || strings.TrimSpace(limitation) != limitation {
			return coverageEvidence{}, fmt.Errorf("invalid Device Watch coverage limitation")
		}
	}
	if len(evidence.Sources) != 2 {
		return coverageEvidence{}, fmt.Errorf("Device Watch coverage must report both neighbor sources")
	}
	seen := map[NeighborMethod]bool{}
	for _, source := range evidence.Sources {
		if source.Method != MethodARPCache && source.Method != MethodNDPCache {
			return coverageEvidence{}, fmt.Errorf("unsupported Device Watch coverage source %q", source.Method)
		}
		if seen[source.Method] {
			return coverageEvidence{}, fmt.Errorf("duplicate Device Watch coverage source %q", source.Method)
		}
		if source.PermissionRequired && (evidence.SchemaVersion == 1 || source.Available) {
			return coverageEvidence{}, fmt.Errorf("invalid Device Watch coverage permission state")
		}
		seen[source.Method] = true
	}
	if !seen[MethodARPCache] || !seen[MethodNDPCache] {
		return coverageEvidence{}, fmt.Errorf("Device Watch coverage is missing a required neighbor source")
	}
	return evidence, nil
}

func coverageStatusConsistent(status string, sources []coverageEvidenceSource) bool {
	available := 0
	for _, source := range sources {
		if source.Available {
			available++
		}
	}
	switch status {
	case "partial":
		return available > 0
	case "unavailable":
		return available == 0
	default:
		return false
	}
}

func currentCoverageSources(sources []coverageEvidenceSource) []CoverageSourceDetail {
	byMethod := make(map[NeighborMethod]coverageEvidenceSource, len(sources))
	for _, source := range sources {
		byMethod[source.Method] = source
	}
	return []CoverageSourceDetail{
		coverageSourceDetail(MethodARPCache, "ipv4", byMethod[MethodARPCache], true),
		coverageSourceDetail(MethodNDPCache, "ipv6", byMethod[MethodNDPCache], true),
	}
}

func missingCoverageSources() []CoverageSourceDetail {
	return []CoverageSourceDetail{
		{ID: string(MethodARPCache), AddressFamily: "ipv4", State: CoverageSourceMissing, NextStep: "Wait for a successful Device Watch collection before judging IPv4 neighbor visibility."},
		{ID: string(MethodNDPCache), AddressFamily: "ipv6", State: CoverageSourceMissing, NextStep: "Wait for a successful Device Watch collection before judging IPv6 neighbor visibility."},
	}
}

func unknownCoverageSources() []CoverageSourceDetail {
	return []CoverageSourceDetail{
		{ID: string(MethodARPCache), AddressFamily: "ipv4", State: CoverageSourceUnknown, NextStep: "Do not rely on IPv4 source health until valid coverage evidence is produced."},
		{ID: string(MethodNDPCache), AddressFamily: "ipv6", State: CoverageSourceUnknown, NextStep: "Do not rely on IPv6 source health until valid coverage evidence is produced."},
	}
}

func coverageSourceDetail(method NeighborMethod, family string, source coverageEvidenceSource, observed bool) CoverageSourceDetail {
	detail := CoverageSourceDetail{
		ID:                    string(method),
		AddressFamily:         family,
		Observed:              observed,
		AvailableAtLastSample: source.Available,
	}
	if source.Available {
		detail.State = CoverageSourceCurrent
		return detail
	}
	if source.PermissionRequired {
		detail.State = CoverageSourcePermission
		detail.NextStep = "Review the local controller's permission to read this Mac's neighbor table, then retry Device Watch collection."
		return detail
	}
	detail.State = CoverageSourceUnavailable
	if method == MethodARPCache {
		detail.NextStep = "Check that the enrolled Mac can read its ARP neighbor table for IPv4 visibility."
	} else {
		detail.NextStep = "Check that the enrolled Mac can read its NDP neighbor table for IPv6 visibility."
	}
	return detail
}

func expectedCoverageSources(sources []CoverageSourceDetail, families NeighborFamilies) []CoverageSourceDetail {
	expected := make([]CoverageSourceDetail, 0, len(sources))
	for _, source := range sources {
		if families.expects(source.AddressFamily) {
			expected = append(expected, source)
		}
	}
	return expected
}

func countUnavailableCoverageSources(sources []CoverageSourceDetail) int {
	unavailable := 0
	for _, source := range sources {
		if source.State == CoverageSourceUnavailable || source.State == CoverageSourcePermission {
			unavailable++
		}
	}
	return unavailable
}

func hasPermissionCoverageSource(sources []CoverageSourceDetail) bool {
	for _, source := range sources {
		if source.State == CoverageSourcePermission {
			return true
		}
	}
	return false
}

func deviceWatchBlindSpots(families NeighborFamilies) []CoverageBlindSpot {
	blindSpots := []CoverageBlindSpot{
		{
			ID:       "host-neighbor-cache-only",
			Summary:  "Only peers recently resolved by this Mac can appear",
			Detail:   "A passive ARP/NDP cache is not a complete inventory of every device on the LAN.",
			NextStep: "Treat an unseen device as unknown rather than absent or safe.",
		},
		{
			ID:       "isolated-segments-not-observed",
			Summary:  "Client-isolated devices and other VLANs/subnets may be absent",
			Detail:   "Device Watch observes the enrolled local link from this Mac; it does not cross isolation or infer visibility from another segment.",
			NextStep: "Use an observation point inside isolated segments when broader device visibility is required.",
		},
		{
			ID:       "restricted-broadcast-multicast",
			Summary:  "Restricted broadcast or multicast can hide devices",
			Detail:   "Neighbor entries come from ARP broadcast and NDP multicast exchanges with this Mac. A network that filters or rate-limits that traffic can leave fewer entries, and one that answers on behalf of other devices can show several addresses behind one hardware address. Device Watch cannot detect either passively.",
			NextStep: "Do not read the device count as the number of devices on the network; it shows only what this Mac could resolve.",
		},
	}
	if !families.expects("ipv4") {
		blindSpots = append(blindSpots, familyNotEnrolledBlindSpot("ipv4", "IPv4", "ARP"))
	}
	if !families.expects("ipv6") {
		blindSpots = append(blindSpots, familyNotEnrolledBlindSpot("ipv6", "IPv6", "NDP"))
	}
	return append(blindSpots, CoverageBlindSpot{
		ID:       "no-traffic-monitoring",
		Summary:  "Device Watch does not observe other devices' traffic",
		Detail:   "ARP/NDP neighbor evidence does not show internet uploads, east-west flows, packet contents, or application behavior.",
		NextStep: "Do not infer traffic coverage from Device Watch. Packet and flow visibility needs Traffic Watch, which is not available yet.",
	})
}

// familyNotEnrolledBlindSpot states that a family is outside the enrolled
// prefixes. It is a scope fact, not a source failure and not a claim that no
// device on the network uses that family.
func familyNotEnrolledBlindSpot(family, label, protocol string) CoverageBlindSpot {
	return CoverageBlindSpot{
		ID:       family + "-not-enrolled",
		Summary:  label + " neighbor evidence is not applicable to this enrolled network",
		Detail:   "The enrolled interface had no " + label + " prefix, so " + protocol + " entries are outside the authorized scope and their absence is not a source failure. This does not show that no device on the network uses " + label + ".",
		NextStep: "If this interface later gains an " + label + " prefix, retire and re-enroll the network to bring " + label + " neighbors into scope.",
	}
}
