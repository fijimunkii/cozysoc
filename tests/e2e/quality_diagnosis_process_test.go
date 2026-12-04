package e2e

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/domain"
	"github.com/fijimunkii/cozysoc/internal/controller/gatewayrun"
	"github.com/fijimunkii/cozysoc/internal/controller/httpsrun"
	nq "github.com/fijimunkii/cozysoc/internal/controller/networkquality"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverrun"
	"github.com/fijimunkii/cozysoc/internal/controller/runstamp"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

func TestQualityDiagnosisProcessUsesRetainedEvidenceWithoutExecution(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("Unix controller process evidence")
	}
	binary := os.Getenv(e2eBinaryEnv)
	if binary == "" {
		t.Skip("set process E2E binary")
	}
	binary, err := filepath.Abs(binary)
	if err != nil {
		t.Fatal(err)
	}
	root := shortProcessTempDir(t)
	dir := filepath.Join(root, "state ?#%")
	s, err := storage.Open(dir, storage.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Add(-time.Minute).Round(0)
	end := now.Add(3 * time.Second)
	dend := end.Add(time.Second)
	zero := int64(0)
	scope := domain.NetworkScope{ID: "scope.fixture", Kind: "lan", EnrolledAt: now.Add(-time.Hour), Metadata: json.RawMessage(`{"device_watch":{"interface_name":"fixture0","interface_index":7,"prefixes":["192.168.50.0/24"]}}`)}
	if err := s.CreateNetworkScope(context.Background(), scope); err != nil {
		s.Close()
		t.Fatal(err)
	}
	// The synthetic audits carry stamps from one controller lifetime that
	// recorded a gap before them and none between them, so they are compared.
	stamp := func(at time.Time) *runstamp.Stamp {
		return &runstamp.Stamp{Lifetime: strings.Repeat("ab", 16), ElapsedNS: int64(time.Hour + at.Sub(now)), GapCount: 1, PausedNS: int64(time.Minute), ThresholdNS: int64(6 * time.Second)}
	}
	g := gatewayrun.Event{SchemaVersion: gatewayrun.EventSchemaVersion, Controller: stamp(now), RunID: strings.Repeat("a", 32), ScopeID: scope.ID, Profile: gatewayrun.Profile, SelectionDigest: strings.Repeat("c", 64), InterfaceName: "fixture0", InterfaceIndex: 7, Source: "192.168.50.23", Target: "192.168.50.1", At: now}
	d := resolverrun.Event{SchemaVersion: resolverrun.EventSchemaVersion, Controller: stamp(end), RunID: strings.Repeat("b", 32), Profile: resolverrun.Profile, At: end,
		Selection: nq.ResolverSelection{ID: "selection.test", ResolverID: "resolver.test", QueryID: "query.test", Family: nq.FamilyIPv4, Transport: nq.DNSUDP, QueryType: nq.DNSQueryAAAA, Expect: nq.DNSExpectNXDOMAIN},
		Observer:  nq.Observer{ScopeID: scope.ID, SensorID: "resolver-audit", InterfaceName: "fixture0", InterfaceIndex: 7}}
	https := httpsrun.Event{SchemaVersion: httpsrun.EventSchemaVersion, Controller: stamp(end), RunID: strings.Repeat("c", 32), Profile: httpsrun.Profile, At: end, Observer: d.Observer,
		Selection: nq.HTTPSSelection{ID: "selection.https", EndpointID: "endpoint.test", RequestID: "request.test", Family: nq.FamilyIPv4, Method: "HEAD", ExpectedStatus: 503}}
	for _, phase := range []string{"authorized", "admitted", "finished"} {
		g.State, d.State, https.State = phase, phase, phase
		if phase == "finished" {
			https.At, https.Outcome, https.Controller = dend, "completed", stamp(dend)
			https.Measurement = &httpsrun.Measurement{StartedAt: end, CompletedAt: dend, Exchange: nq.HTTPSResponseReceived, Request: nq.HTTPSRequestAccepted, Stage: nq.HTTPSRequest, StatusCode: 503, ResponseTimeNanoseconds: &zero}
			g.At, g.Controller = end, stamp(end)
			g.Outcome = "completed"
			g.Measurement = &gatewayrun.Measurement{StartedAt: now, CompletedAt: &end, SendCalls: 3, AcceptedRequests: 3, Timeouts: 3, Complete: true}
			d.At, d.Controller = dend, stamp(dend)
			d.Outcome = "completed"
			d.Measurement = &resolverrun.Measurement{StartedAt: end, CompletedAt: dend, Exchange: nq.DNSResponseReceived, Request: nq.DNSRequestAccepted, Reply: &nq.DNSReply{RCode: 3}, ResponseTimeNanoseconds: &zero}
		}
		if err := s.InsertHTTPSRunAudit(context.Background(), https); err != nil {
			s.Close()
			t.Fatal(err)
		}
		if err := s.InsertGatewayRunAudit(context.Background(), g); err != nil {
			s.Close()
			t.Fatal(err)
		}
		if err := s.InsertResolverRunAudit(context.Background(), d); err != nil {
			s.Close()
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	controller := startController(t, binary, dir)
	waitForReady(t, binary, dir, controller)
	assertGatewayExecutionDisabled(t, dir)
	assertResolverExecutionDisabled(t, dir)
	assertHTTPSExecutionDisabled(t, dir)
	first := runCLIJSONArgs[api.QualityDiagnosis](t, binary, "network-quality-diagnosis", "--state-dir", dir)
	second := runCLIJSONArgs[api.QualityDiagnosis](t, binary, "network-quality-diagnosis", "--state-dir", dir)
	if first.Mode != "retained-comparison" || first.Conclusion != "icmp-misses-with-responses" || first.Confidence != "limited" || len(first.Compared) != 3 || first.AssessmentAt == nil || !first.AssessmentAt.Equal(dend) || first.EvidenceStart == nil || !first.EvidenceStart.Equal(now) || len(first.Selected) != 3 || first.Selected[1].Selection.Expect != "nxdomain" {
		t.Fatalf("changed historical diagnosis: %+v", first)
	}
	if first.SchemaVersion != 4 || first.ControllerGap != nil || first.Basis != "one-shot" || first.Cycle != nil {
		t.Fatalf("diagnosis schema or controller gap: %+v", first)
	}
	if first.Selected[2].HTTPS.Measurement.StatusCode != 503 || first.Selected[2].HTTPS.Assessment.ExpectationMatched == nil || !*first.Selected[2].HTTPS.Assessment.ExpectationMatched {
		t.Fatal("lost HTTPS expectation")
	}
	if !reflect.DeepEqual(first.Selected, second.Selected) || !first.AssessmentAt.Equal(*second.AssessmentAt) || first.Conclusion != second.Conclusion || !first.ReadAt.Before(second.ReadAt) {
		t.Fatal("read changed original evidence")
	}
	raw, _ := json.Marshal(first)
	for _, forbidden := range []string{readSecret(t, dir), "192.168.50", `"challenge"`, `"ticket"`, `"endpoint"`, `"name"`} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("diagnosis disclosed %s", forbidden)
		}
	}
	if uiDir := os.Getenv(e2eUIDirEnv); uiDir != "" {
		t.Run("browser-read", func(t *testing.T) { assertWebQualityDiagnosis(t, binary, dir, uiDir, first) })
	}
	stopWithInterrupt(t, controller)
	s, err = storage.Open(dir, storage.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	page, err := s.ReadQualityHistoryWithHTTPS(context.Background(), scope.ID, time.Now().UTC())
	if err != nil || len(page.Gateway.Runs) != 1 || len(page.Resolver.Runs) != 1 || len(page.HTTPS.Runs) != 1 || !page.Gateway.Runs[0].TerminalRetained || !page.Resolver.Runs[0].TerminalRetained {
		t.Fatal("read changed retained runs", err)
	}
	if count, err := s.ObservationCount(context.Background()); err != nil || count != 0 {
		t.Fatal("diagnosis collected observations", err)
	}
}
