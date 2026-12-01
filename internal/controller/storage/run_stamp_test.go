package storage

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/gatewayrun"
	"github.com/fijimunkii/cozysoc/internal/controller/httpsrun"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverrun"
	"github.com/fijimunkii/cozysoc/internal/controller/runstamp"
)

var testStampLifetime = strings.Repeat("ab", 16)

func testPhaseStamps() []*runstamp.Stamp {
	out := make([]*runstamp.Stamp, 3)
	for i := range out {
		out[i] = &runstamp.Stamp{Lifetime: testStampLifetime, ElapsedNS: int64(time.Hour) + int64(i)*int64(time.Millisecond), GapCount: 1, PausedNS: int64(10 * time.Minute), ThresholdNS: int64(6 * time.Second)}
	}
	return out
}

// corruptStampedRow edits the stored finished row; every edit must fail the read.
var stampedRowCorruptions = map[string]string{
	"older envelope version": `schema_version=schema_version-1`,
	"older payload version":  `payload=json_set(payload,'$.schema_version',json_extract(payload,'$.schema_version')-1)`,
	"extra stamp field":      `payload=json_set(payload,'$.controller.wall_ns',1)`,
	"missing stamp field":    `payload=json_remove(payload,'$.controller.paused_ns')`,
	"missing threshold":      `payload=json_remove(payload,'$.controller.threshold_ns')`,
	"other threshold":        `payload=json_set(payload,'$.controller.threshold_ns',1000000000)`,
	"null stamp":             `payload=json_set(payload,'$.controller',json('null'))`,
	"invalid stamp":          `payload=json_set(payload,'$.controller.paused_ns',0)`,
	"fewer gaps":             `payload=json_set(payload,'$.controller.gap_count',0,'$.controller.paused_ns',0)`,
	"backwards":              `payload=json_set(payload,'$.controller.elapsed_ns',1)`,
}

func TestGatewayStampedAuditsRoundTrip(t *testing.T) {
	s, q, e := historyStore(t)
	stamps := testPhaseStamps()
	for i := range e {
		e[i].SchemaVersion, e[i].Controller = gatewayrun.EventSchemaVersion, stamps[i]
	}
	insertHistory(t, s, e)
	var version int
	if err := s.conn.QueryRowContext(context.Background(), `SELECT schema_version FROM audit_events WHERE id=?`, "audit.gateway-run."+e[0].RunID+".finished").Scan(&version); err != nil || version != gatewayrun.EventSchemaVersion {
		t.Fatalf("row version %d %v", version, err)
	}
	page, err := s.ReadGatewayHistory(context.Background(), q)
	if err != nil || len(page.Runs) != 1 {
		t.Fatalf("%+v %v", page, err)
	}
	r := page.Runs[0]
	if r.SchemaVersion != gatewayrun.EventSchemaVersion || !reflect.DeepEqual([]*runstamp.Stamp{r.AuthorizationStamp, r.AdmissionStamp, r.TerminalStamp}, stamps) {
		t.Fatalf("stamps did not round-trip: %+v", r)
	}
	for name, update := range stampedRowCorruptions {
		t.Run(name, func(t *testing.T) {
			s, q, e := historyStore(t)
			stamps := testPhaseStamps()
			for i := range e {
				e[i].SchemaVersion, e[i].Controller = gatewayrun.EventSchemaVersion, stamps[i]
			}
			insertHistory(t, s, e)
			if _, err := s.conn.ExecContext(context.Background(), `UPDATE audit_events SET `+update+` WHERE id=?`, "audit.gateway-run."+e[0].RunID+".finished"); err != nil {
				t.Fatal(err)
			}
			if page, err := s.ReadGatewayHistory(context.Background(), q); err == nil {
				t.Fatalf("corrupt stamp accepted: %+v", page)
			}
		})
	}
}

func TestResolverStampedAuditsRoundTrip(t *testing.T) {
	s, q, e := dnsHistoryStore(t)
	stamps := testPhaseStamps()
	for i := range e {
		e[i].SchemaVersion, e[i].Controller = resolverrun.EventSchemaVersion, stamps[i]
	}
	insertDNSHistory(t, s, e)
	var version int
	if err := s.conn.QueryRowContext(context.Background(), `SELECT schema_version FROM audit_events WHERE id=?`, "audit.resolver-run."+e[0].RunID+".finished").Scan(&version); err != nil || version != resolverrun.EventSchemaVersion {
		t.Fatalf("row version %d %v", version, err)
	}
	page, err := s.ReadResolverHistory(context.Background(), q)
	if err != nil || len(page.Runs) != 1 {
		t.Fatalf("%+v %v", page, err)
	}
	r := page.Runs[0]
	if r.SchemaVersion != resolverrun.EventSchemaVersion || !reflect.DeepEqual([]*runstamp.Stamp{r.AuthorizationStamp, r.AdmissionStamp, r.TerminalStamp}, stamps) {
		t.Fatalf("stamps did not round-trip: %+v", r)
	}
	for name, update := range stampedRowCorruptions {
		t.Run(name, func(t *testing.T) {
			s, q, e := dnsHistoryStore(t)
			stamps := testPhaseStamps()
			for i := range e {
				e[i].SchemaVersion, e[i].Controller = resolverrun.EventSchemaVersion, stamps[i]
			}
			insertDNSHistory(t, s, e)
			if _, err := s.conn.ExecContext(context.Background(), `UPDATE audit_events SET `+update+` WHERE id=?`, "audit.resolver-run."+e[0].RunID+".finished"); err != nil {
				t.Fatal(err)
			}
			if page, err := s.ReadResolverHistory(context.Background(), q); err == nil {
				t.Fatalf("corrupt stamp accepted: %+v", page)
			}
		})
	}
}

func TestHTTPSStampedAuditsRoundTrip(t *testing.T) {
	s, q, e := httpsHistoryStore(t)
	stamps := testPhaseStamps()
	for i := range e {
		e[i].SchemaVersion, e[i].Controller = httpsrun.EventSchemaVersion, stamps[i]
	}
	insertHTTPSHistory(t, s, e)
	var version int
	if err := s.conn.QueryRowContext(context.Background(), `SELECT schema_version FROM audit_events WHERE id=?`, "audit.https-run."+e[0].RunID+".finished").Scan(&version); err != nil || version != httpsrun.EventSchemaVersion {
		t.Fatalf("row version %d %v", version, err)
	}
	page, err := s.ReadHTTPSHistory(context.Background(), q)
	if err != nil || len(page.Runs) != 1 {
		t.Fatalf("%+v %v", page, err)
	}
	r := page.Runs[0]
	if r.SchemaVersion != httpsrun.EventSchemaVersion || !reflect.DeepEqual([]*runstamp.Stamp{r.AuthorizationStamp, r.AdmissionStamp, r.TerminalStamp}, stamps) {
		t.Fatalf("stamps did not round-trip: %+v", r)
	}
	for name, update := range stampedRowCorruptions {
		t.Run(name, func(t *testing.T) {
			s, q, e := httpsHistoryStore(t)
			stamps := testPhaseStamps()
			for i := range e {
				e[i].SchemaVersion, e[i].Controller = httpsrun.EventSchemaVersion, stamps[i]
			}
			insertHTTPSHistory(t, s, e)
			if _, err := s.conn.ExecContext(context.Background(), `UPDATE audit_events SET `+update+` WHERE id=?`, "audit.https-run."+e[0].RunID+".finished"); err != nil {
				t.Fatal(err)
			}
			if page, err := s.ReadHTTPSHistory(context.Background(), q); err == nil {
				t.Fatalf("corrupt stamp accepted: %+v", page)
			}
		})
	}
}

// Rows written before stamping keep reading, without stamps, under their own
// version; the seeded fixtures use those versions.
func TestUnstampedLegacyRunAuditsStillRead(t *testing.T) {
	gs, gq, ge := historyStore(t)
	insertHistory(t, gs, ge)
	gp, err := gs.ReadGatewayHistory(context.Background(), gq)
	if err != nil || len(gp.Runs) != 1 || gp.Runs[0].SchemaVersion != 2 || gp.Runs[0].TerminalStamp != nil || gp.Runs[0].Measurement == nil {
		t.Fatalf("legacy gateway: %+v %v", gp, err)
	}
	rs, rq, re := dnsHistoryStore(t)
	insertDNSHistory(t, rs, re)
	rp, err := rs.ReadResolverHistory(context.Background(), rq)
	if err != nil || len(rp.Runs) != 1 || rp.Runs[0].SchemaVersion != 1 || rp.Runs[0].TerminalStamp != nil || rp.Runs[0].Measurement == nil {
		t.Fatalf("legacy resolver: %+v %v", rp, err)
	}
	hs, hq, he := httpsHistoryStore(t)
	insertHTTPSHistory(t, hs, he)
	hp, err := hs.ReadHTTPSHistory(context.Background(), hq)
	if err != nil || len(hp.Runs) != 1 || hp.Runs[0].SchemaVersion != 1 || hp.Runs[0].TerminalStamp != nil || hp.Runs[0].Measurement == nil {
		t.Fatalf("legacy HTTPS: %+v %v", hp, err)
	}
}
