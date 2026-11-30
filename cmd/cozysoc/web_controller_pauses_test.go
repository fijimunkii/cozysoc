package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
)

// pausedHealthFixture is one pause made of three gaps: 30 minutes inside the
// gaps over a span of 40. Five gaps were recorded in all, and the latest tick
// came a minute after the pause ended.
func pausedHealthFixture() api.Health {
	since := time.Date(2026, 9, 10, 8, 0, 0, 0, time.UTC)
	started, ended := since.Add(2*time.Hour), since.Add(2*time.Hour+40*time.Minute)
	return api.Health{
		State: "ok", LastTickAt: ended.Add(time.Minute), GapCount: 5, LastGapAt: &ended, RecordedSince: &since,
		LastPause: &api.HealthPause{StartedAt: started, EndedAt: ended, GapCount: 3, PausedMS: 30 * 60_000},
	}
}

const (
	healthSince   = `"2026-09-10T08:00:00Z"`
	healthStarted = `"2026-09-10T10:00:00Z"`
	healthEnded   = `"2026-09-10T10:40:00Z"`
	healthTick    = `"2026-09-10T10:41:00Z"`
	healthPause   = `{"started_at":` + healthStarted + `,"ended_at":` + healthEnded + `,"gap_count":3,"paused_ms":1800000}`
	healthPaused  = `{"state":"ok","last_tick_at":` + healthTick + `,"gap_count":5,"last_gap_at":` + healthEnded + `,"last_pause":` + healthPause + `,"recorded_since":` + healthSince + `}`
	healthQuiet   = `{"state":"ok","last_tick_at":` + healthTick + `,"gap_count":0,"recorded_since":` + healthSince + `}`
)

func servePauses(t *testing.T, load func(context.Context) (api.Health, error)) *httptest.ResponseRecorder {
	t.Helper()
	h := newWebHandler("127.0.0.1:9000", t.TempDir(), "bootstrap", "session", nil)
	h.loadControllerHealth = load
	r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9000/api/controller/pauses", nil)
	r.AddCookie(&http.Cookie{Name: webSessionCookie, Value: "session"})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestWebControllerPausesIsAuthenticatedReadOnlyAndMinimized(t *testing.T) {
	const host = "127.0.0.1:43821"
	calls := 0
	handler := newWebHandler(host, testUIDir(t), testBootstrapToken, testSessionToken, func(context.Context) (coverageEnvelope, error) { return testCoverageEnvelope(), nil })
	handler.loadControllerHealth = func(ctx context.Context) (api.Health, error) {
		calls++
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > webRequestTimeout {
			t.Error("unbounded read")
		}
		return pausedHealthFixture(), nil
	}

	unauth := httptest.NewRecorder()
	handler.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "http://"+host+"/api/controller/pauses", nil))
	if unauth.Code != http.StatusUnauthorized || calls != 0 {
		t.Fatalf("unauthenticated status=%d calls=%d body=%s", unauth.Code, calls, unauth.Body.String())
	}
	for _, test := range []struct {
		method, url, body, host, origin string
		want                            int
	}{
		{http.MethodPost, "http://" + host + "/api/controller/pauses", "", "", "", http.StatusMethodNotAllowed},
		{http.MethodHead, "http://" + host + "/api/controller/pauses", "", "", "", http.StatusMethodNotAllowed},
		{http.MethodGet, "http://" + host + "/api/controller/pauses?since=1", "", "", "", http.StatusBadRequest},
		{http.MethodGet, "http://" + host + "/api/controller/pauses", "unexpected", "", "", http.StatusBadRequest},
		{http.MethodGet, "http://" + host + "/api/controller/pauses", "", "evil.test", "", http.StatusForbidden},
		{http.MethodGet, "http://" + host + "/api/controller/pauses", "", "", "https://evil.test", http.StatusForbidden},
		{http.MethodGet, "http://" + host + "/api/controller/health", "", "", "", http.StatusNotFound},
	} {
		request := authenticatedRequest(test.method, test.url, strings.NewReader(test.body))
		if test.body == "" {
			request.Body = http.NoBody
			request.ContentLength = 0
		}
		if test.host != "" {
			request.Host = test.host
		}
		if test.origin != "" {
			request.Header.Set("Origin", test.origin)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != test.want {
			t.Fatalf("%s %s status=%d want=%d body=%s", test.method, test.url, response.Code, test.want, response.Body.String())
		}
	}
	if calls != 0 {
		t.Fatalf("rejected pause requests reached loader %d times", calls)
	}

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, authenticatedRequest(http.MethodGet, "http://"+host+"/api/controller/pauses", nil))
	body := response.Body.String()
	if response.Code != http.StatusOK || calls != 1 || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("pause response status=%d calls=%d body=%s", response.Code, calls, body)
	}
	const want = `{"recorded_since":"2026-09-10T08:00:00Z","gap_count":5,"last_pause":{"started_at":"2026-09-10T10:00:00Z","ended_at":"2026-09-10T10:40:00Z","gap_count":3,"paused_ms":1800000}}`
	if strings.TrimSpace(body) != want {
		t.Fatalf("pause response is not the minimized projection:\n got %s\nwant %s", body, want)
	}
	for _, forbidden := range []string{`"state"`, `"last_tick_at"`, `"last_gap_at"`, `"pid"`, testBootstrapToken, testSessionToken} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("pause response exposed %q: %s", forbidden, body)
		}
	}
}

func TestWebControllerPausesProjectsOneGapAndATruncatedPause(t *testing.T) {
	// One gap is the whole span between the ticks either side of it.
	v := pausedHealthFixture()
	v.GapCount, v.LastPause.GapCount, v.LastPause.PausedMS = 1, 1, 40*60_000
	out, err := projectWebControllerPauses(v)
	if err != nil || out.GapCount != 1 || out.LastPause == nil || out.LastPause.GapCount != 1 || out.LastPause.PausedMS != 40*60_000 || out.LastPause.Truncated {
		t.Fatalf("%+v %v", out, err)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), "truncated") {
		t.Fatalf("a complete pause carried a truncation marker: %s", raw)
	}

	// paused_ms is the gap's length truncated to a millisecond: for a span of
	// exactly 40 minutes it can be nothing else.
	for _, impossible := range []int64{40*60_000 + 1, 40*60_000 - 1} {
		v.LastPause.PausedMS = impossible
		if out, err := projectWebControllerPauses(v); err == nil {
			t.Fatalf("accepted a 40-minute gap with paused_ms %d: %+v", impossible, out.LastPause)
		}
	}

	// The pause may end at the latest tick itself.
	v = pausedHealthFixture()
	v.LastTickAt = v.LastPause.EndedAt
	if _, err := projectWebControllerPauses(v); err != nil {
		t.Fatalf("rejected a pause that ended at the latest tick: %v", err)
	}

	// A truncated pause is all 1,024 kept gaps after an older one was dropped.
	v = groupedHealth(1025, 1024, 1024*7*time.Second+1023*2*time.Second, 1024*7*time.Second, true)
	out, err = projectWebControllerPauses(v)
	raw, _ = json.Marshal(out)
	if err != nil || !out.LastPause.Truncated || out.GapCount != 1025 || out.LastPause.GapCount != 1024 || !strings.Contains(string(raw), `"truncated":true`) {
		t.Fatalf("%s %v", raw, err)
	}
}

// groupedHealth is a health answer whose latest pause groups the given number
// of gaps over span, with paused of it inside the gaps. The pause starts an
// hour after the record does.
func groupedHealth(total, grouped uint64, span, paused time.Duration, truncated bool) api.Health {
	since := time.Date(2026, 9, 10, 8, 0, 0, 0, time.UTC)
	started := since.Add(time.Hour)
	ended := started.Add(span)
	return api.Health{
		State: "ok", LastTickAt: ended.Add(2 * time.Second), GapCount: total, LastGapAt: &ended, RecordedSince: &since,
		LastPause: &api.HealthPause{StartedAt: started, EndedAt: ended, GapCount: grouped, PausedMS: paused.Milliseconds(), Truncated: truncated},
	}
}

// startingAfter moves the record's start to lead before the pause's.
func startingAfter(lead time.Duration, v api.Health) api.Health {
	since := v.LastPause.StartedAt.Add(-lead)
	v.RecordedSince = &since
	return v
}

// farApart has a record from 1680 and a pause that ends in 2260. With one
// gap counted the pause spans those years; with more, the pause starts a
// minute before its end and the earlier gaps fall between 1680 and then.
func farApart(total, grouped uint64) api.Health {
	since := time.Date(1680, 1, 1, 0, 0, 0, 0, time.UTC)
	ended := time.Date(2260, 1, 1, 0, 0, 0, 0, time.UTC)
	started := since
	if total > grouped {
		started = ended.Add(-time.Minute)
	}
	// What the projection would accept if the saturated span were real.
	paused := ended.Sub(started).Milliseconds()
	return api.Health{
		State: "ok", LastTickAt: ended, GapCount: total, LastGapAt: &ended, RecordedSince: &since,
		LastPause: &api.HealthPause{StartedAt: started, EndedAt: ended, GapCount: grouped, PausedMS: paused},
	}
}

// quietFarApart is a record with no gap that began at since and whose latest
// tick is at tick.
func quietFarApart(since, tick time.Time) api.Health {
	return api.Health{State: "ok", LastTickAt: tick, GapCount: 0, RecordedSince: &since}
}

// nearSaturation is a record whose start and latest gap are as far apart as a
// duration can say exactly, which the controller can report.
func nearSaturation() api.Health {
	since := time.Date(1700, 1, 1, 0, 0, 0, 0, time.UTC)
	ended := since.Add(math.MaxInt64)
	started := ended.Add(-7 * time.Second)
	return api.Health{
		State: "ok", LastTickAt: ended, GapCount: 2, LastGapAt: &ended, RecordedSince: &since,
		LastPause: &api.HealthPause{StartedAt: started, EndedAt: ended, GapCount: 1, PausedMS: 7000},
	}
}

// The projection accepts only pauses the controller can produce. The cases are
// derived from Health and RecordTick in internal/controller/core: a gap is a
// tick-to-tick interval strictly longer than three two-second intervals;
// grouped gaps are separated by at most five minutes; at most 1,024 gaps are
// kept; every gap follows the baseline the record starts at; and paused_ms is
// the summed nanoseconds inside the gaps truncated to a millisecond.
func TestWebControllerPausesAcceptsOnlyWhatTheControllerCanReport(t *testing.T) {
	const ns, ms, threshold, join = time.Nanosecond, time.Millisecond, 6 * time.Second, 5 * time.Minute
	for _, test := range []struct {
		name   string
		health api.Health
		valid  bool
	}{
		// The six-second threshold. A gap is strictly longer than it.
		{"one gap a nanosecond over the threshold", groupedHealth(1, 1, threshold+ns, threshold, false), true},
		{"one gap of 6000.4 ms, reported as 6000", groupedHealth(1, 1, threshold+400*time.Microsecond, threshold, false), true},
		{"one gap spanning exactly six seconds", groupedHealth(1, 1, threshold, threshold, false), false},
		{"one gap a millisecond under the threshold", groupedHealth(1, 1, threshold-ms, threshold-ms, false), false},
		{"one gap far under the threshold", groupedHealth(1, 1, 2*time.Second, 2*time.Second, false), false},
		{"three gaps each just over the threshold", groupedHealth(3, 3, 3*threshold+4*time.Second, 3*threshold, false), true},
		{"three gaps a millisecond short in all", groupedHealth(3, 3, 3*threshold+4*time.Second, 3*threshold-ms, false), false},
		{"three gaps spanning exactly three thresholds", groupedHealth(3, 3, 3*threshold, 3*threshold, false), false},
		// Each gap is at least a nanosecond over the threshold, so two need two.
		{"two gaps spanning one nanosecond over two thresholds", groupedHealth(2, 2, 2*threshold+ns, 2*threshold, false), false},
		{"two gaps spanning two nanoseconds over two thresholds", groupedHealth(2, 2, 2*threshold+2*ns, 2*threshold, false), true},
		{"two gaps with one threshold of paused time", groupedHealth(2, 2, threshold+time.Minute, threshold, false), false},

		// One gap is its whole span: paused_ms is the span truncated.
		{"one gap whose paused time is a millisecond short of its span", groupedHealth(1, 1, 7*time.Second, 7*time.Second-ms, false), false},
		{"one gap whose paused time is a millisecond over its span", groupedHealth(1, 1, 7*time.Second, 7*time.Second+ms, false), false},
		{"one gap of 7000.999999 ms, reported as 7000", groupedHealth(1, 1, 7*time.Second+ms-ns, 7*time.Second, false), true},
		{"one gap with running time", groupedHealth(1, 1, time.Minute, 50*time.Second, false), false},

		// The five-minute join window. Two gaps can also be back to back, with
		// one tick between them and no running time.
		{"two gaps back to back", groupedHealth(2, 2, 14*time.Second, 14*time.Second, false), true},
		{"two gaps five minutes of running apart", groupedHealth(2, 2, 12*time.Second+join, 12*time.Second, false), true},
		{"two gaps just under a millisecond more apart", groupedHealth(2, 2, 12*time.Second+join+ms-ns, 12*time.Second, false), true},
		{"two gaps a millisecond over the join window", groupedHealth(2, 2, 12*time.Second+join+ms, 12*time.Second, false), false},
		{"two gaps ten minutes of running apart", groupedHealth(2, 2, time.Hour, 50*time.Minute, false), false},
		{"three gaps ten minutes of running in all", groupedHealth(3, 3, 40*time.Minute, 30*time.Minute, false), true},
		{"three gaps over ten minutes of running in all", groupedHealth(3, 3, 40*time.Minute+ms, 30*time.Minute, false), false},

		// The 1,024 gaps the controller keeps.
		{"all 1,024 kept gaps with none dropped", groupedHealth(1024, 1024, 1024*7*time.Second+1023*2*time.Second, 1024*7*time.Second, false), true},
		{"all 1,024 kept gaps after one was dropped", groupedHealth(1025, 1024, 1024*7*time.Second+1023*2*time.Second, 1024*7*time.Second, true), true},
		{"1,023 of the kept gaps after one was dropped", groupedHealth(1025, 1023, 1023*7*time.Second+1022*2*time.Second, 1023*7*time.Second, false), true},
		{"more gaps than are kept", groupedHealth(1025, 1025, 1025*7*time.Second+1024*2*time.Second, 1025*7*time.Second, false), false},
		{"more gaps than are kept, marked truncated", groupedHealth(1026, 1025, 1025*7*time.Second+1024*2*time.Second, 1025*7*time.Second, true), false},
		{"truncated with none dropped", groupedHealth(1024, 1024, 1024*7*time.Second+1023*2*time.Second, 1024*7*time.Second, true), false},
		{"truncated without reaching the oldest kept gap", groupedHealth(1025, 1023, 1023*7*time.Second+1022*2*time.Second, 1023*7*time.Second, true), false},
		{"truncated small pause", groupedHealth(5, 3, 40*time.Minute, 30*time.Minute, true), false},
		{"all kept gaps after a drop, not marked truncated", groupedHealth(1025, 1024, 1024*7*time.Second+1023*2*time.Second, 1024*7*time.Second, false), false},

		// Gaps counted outside the pause lie between the record's start and
		// the pause's, each at least a nanosecond over the threshold. Unless
		// the pause is truncated, the nearest of them is a kept gap that more
		// than the join window of running separates from the pause.
		{"a first gap that starts with the record", startingAfter(0, groupedHealth(1, 1, 7*time.Second, 7*time.Second, false)), true},
		{"an earlier gap with no time for it", startingAfter(0, groupedHealth(2, 1, 7*time.Second, 7*time.Second, false)), false},
		{"an earlier gap with room for it and none for the running that kept it out", startingAfter(threshold+ns, groupedHealth(2, 1, 7*time.Second, 7*time.Second, false)), false},
		{"an earlier gap with exactly the join window of running after it", startingAfter(threshold+ns+join, groupedHealth(2, 1, 7*time.Second, 7*time.Second, false)), false},
		{"an earlier gap with a nanosecond over the join window after it", startingAfter(threshold+ns+join+ns, groupedHealth(2, 1, 7*time.Second, 7*time.Second, false)), true},
		{"three earlier gaps a nanosecond short of the room they need", startingAfter(3*(threshold+ns)+join, groupedHealth(5, 2, 14*time.Second, 14*time.Second, false)), false},
		{"three earlier gaps with exactly the room they need", startingAfter(3*(threshold+ns)+join+ns, groupedHealth(5, 2, 14*time.Second, 14*time.Second, false)), true},
		// A truncated pause reaches the oldest kept gap, and a dropped gap may
		// end at the tick that pause starts from.
		{"a dropped gap with exactly six seconds for it", startingAfter(threshold, groupedHealth(1025, 1024, 1024*7*time.Second+1023*2*time.Second, 1024*7*time.Second, true)), false},
		{"a dropped gap that adjoins a truncated pause", startingAfter(threshold+ns, groupedHealth(1025, 1024, 1024*7*time.Second+1023*2*time.Second, 1024*7*time.Second, true)), true},
		{"two dropped gaps a nanosecond short of the room they need", startingAfter(2*threshold+ns, groupedHealth(1026, 1024, 1024*7*time.Second+1023*2*time.Second, 1024*7*time.Second, true)), false},
		{"two dropped gaps that adjoin a truncated pause", startingAfter(2*(threshold+ns), groupedHealth(1026, 1024, 1024*7*time.Second+1023*2*time.Second, 1024*7*time.Second, true)), true},
		{"a dropped gap before a pause that is not truncated, without the running between", startingAfter(2*(threshold+ns), groupedHealth(1025, 1023, 1023*7*time.Second+1022*2*time.Second, 1023*7*time.Second, false)), false},
		{"more earlier gaps than the record has time for", startingAfter(time.Hour, groupedHealth(1<<40, 1, 7*time.Second, 7*time.Second, false)), false},

		// Two accepted times can be further apart than time.Sub can say; the
		// difference then saturates and must not be taken as a measurement.
		{"a single gap from 1680 to 2260", farApart(1, 1), false},
		{"a record started 580 years before a pause with earlier gaps", farApart(2, 1), false},
		{"the latest gap a duration's length after the record began", nearSaturation(), true},
		{"no gap, with the latest tick 580 years after the record began", quietFarApart(time.Date(1680, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2260, 1, 1, 0, 0, 0, 0, time.UTC)), false},
		{"no gap, with the latest tick a duration's length after the record began", quietFarApart(time.Date(1700, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(1700, 1, 1, 0, 0, 0, 0, time.UTC).Add(math.MaxInt64)), true},
		{"no gap, with the latest tick a nanosecond more than a duration after the record began", quietFarApart(time.Date(1700, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(1700, 1, 1, 0, 0, 0, 0, time.UTC).Add(math.MaxInt64).Add(time.Nanosecond)), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			out, err := projectWebControllerPauses(test.health)
			if (err == nil) != test.valid {
				t.Fatalf("valid=%v, got %+v %v", test.valid, out.LastPause, err)
			}
		})
	}
}

func TestWebControllerPausesWithoutAPauseReportsOnlyTheRecordStart(t *testing.T) {
	v := pausedHealthFixture()
	v.GapCount, v.LastGapAt, v.LastPause = 0, nil, nil
	out, err := projectWebControllerPauses(v)
	if err != nil || out.GapCount != 0 || out.LastPause != nil || !out.RecordedSince.Equal(*v.RecordedSince) {
		t.Fatalf("%+v %v", out, err)
	}
	raw, _ := json.Marshal(out)
	if string(raw) != `{"recorded_since":"2026-09-10T08:00:00Z","gap_count":0}` {
		t.Fatalf("invented a pause: %s", raw)
	}
}

// Values that cannot hold together within one health answer are a failed read.
func TestWebControllerPausesRejectsContradictoryRecord(t *testing.T) {
	at := func(v *api.Health, offset time.Duration) time.Time { return v.RecordedSince.Add(offset) }
	for name, edit := range map[string]func(*api.Health){
		"older controller without a record start": func(v *api.Health) { v.RecordedSince = nil },
		"zero record start":                       func(v *api.Health) { v.RecordedSince = &time.Time{} },
		"no latest tick":                          func(v *api.Health) { v.LastTickAt = time.Time{} },
		"latest tick before the record":           func(v *api.Health) { v.LastTickAt = at(v, -time.Second) },
		"count without a pause":                   func(v *api.Health) { v.LastGapAt, v.LastPause = nil, nil },
		"latest gap without a pause":              func(v *api.Health) { v.LastPause = nil },
		"pause without a latest gap":              func(v *api.Health) { v.LastGapAt = nil },
		"pause without a count":                   func(v *api.Health) { v.GapCount = 0 },
		"latest gap without a count":              func(v *api.Health) { v.GapCount, v.LastPause = 0, nil },
		"empty pause":                             func(v *api.Health) { v.LastPause.StartedAt = v.LastPause.EndedAt },
		"reversed pause": func(v *api.Health) {
			v.LastPause.StartedAt, v.LastPause.EndedAt = v.LastPause.EndedAt, v.LastPause.StartedAt
			v.LastGapAt = &v.LastPause.EndedAt
		},
		"pause ending away from the latest gap": func(v *api.Health) { v.LastPause.EndedAt = v.LastPause.EndedAt.Add(-time.Second) },
		"pause ending after the latest tick": func(v *api.Health) {
			ended := v.LastTickAt.Add(time.Second)
			v.LastPause.EndedAt, v.LastGapAt = ended, &ended
		},
		"pause before the record": func(v *api.Health) {
			ended := at(v, -time.Hour)
			v.LastPause.StartedAt, v.LastPause.EndedAt, v.LastGapAt = at(v, -2*time.Hour), ended, &ended
		},
		"pause starting before the record": func(v *api.Health) { v.LastPause.StartedAt = at(v, -time.Second) },
		"unrepresentable time": func(v *api.Health) {
			ended := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
			v.LastPause.EndedAt, v.LastGapAt, v.LastTickAt = ended, &ended, ended
		},
		"pause with no gaps":             func(v *api.Health) { v.LastPause.GapCount = 0 },
		"pause with more gaps than all":  func(v *api.Health) { v.LastPause.GapCount = v.GapCount + 1 },
		"pause with no paused time":      func(v *api.Health) { v.LastPause.PausedMS = 0 },
		"pause with negative time":       func(v *api.Health) { v.LastPause.PausedMS = -1 },
		"paused longer than the span":    func(v *api.Health) { v.LastPause.PausedMS = 40*60_000 + 2 },
		"paused beyond any duration":     func(v *api.Health) { v.LastPause.PausedMS = 1<<63 - 1 },
		"one gap shorter than its span":  func(v *api.Health) { v.LastPause.GapCount = 1 },
		"inexact count":                  func(v *api.Health) { v.GapCount = 1 << 53 },
		"clock fault with a count":       func(v *api.Health) { *v = api.Health{State: "degraded", GapCount: 5} },
		"clock fault without a count":    func(v *api.Health) { *v = api.Health{State: "degraded"} },
		"times but no record start":      func(v *api.Health) { *v = api.Health{State: "ok", LastTickAt: v.LastTickAt} },
		"record start but no other time": func(v *api.Health) { *v = api.Health{State: "ok", RecordedSince: v.RecordedSince} },
	} {
		t.Run(name, func(t *testing.T) {
			v := pausedHealthFixture()
			edit(&v)
			if out, err := projectWebControllerPauses(v); err == nil {
				t.Fatalf("accepted contradictory pause record: %+v", out)
			}
		})
	}
}

// A field the controller did not send must be a failed read. Decoding it as
// zero would answer 200 with no pauses and hide the failed-read notice.
func TestControllerHealthDecodingIsExact(t *testing.T) {
	health, err := decodeControllerHealth(json.RawMessage(healthPaused))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := projectWebControllerPauses(health); err != nil || out.GapCount != 5 || out.LastPause == nil || out.LastPause.GapCount != 3 || out.LastPause.PausedMS != 1_800_000 {
		t.Fatalf("%+v %v", out, err)
	}
	truncated := strings.Replace(healthPaused, `"paused_ms":1800000`, `"paused_ms":1800000,"truncated":true`, 1)
	if health, err := decodeControllerHealth(json.RawMessage(truncated)); err != nil || !health.LastPause.Truncated {
		t.Fatalf("%+v %v", health, err)
	}
	none, err := decodeControllerHealth(json.RawMessage(healthQuiet))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := projectWebControllerPauses(none); err != nil || out.GapCount != 0 || out.LastPause != nil {
		t.Fatalf("%+v %v", out, err)
	}
	// What the controller sends during a clock fault decodes, and is then
	// refused by the projection: the state is unknown, not "no pauses".
	fault, err := decodeControllerHealth(json.RawMessage(`{"state":"degraded","gap_count":5}`))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := projectWebControllerPauses(fault); err == nil {
		t.Fatalf("projected a clock fault as %+v", out)
	}

	replace := func(old, new string) string {
		if !strings.Contains(healthPaused, old) {
			t.Fatalf("fixture lacks %s", old)
		}
		return strings.Replace(healthPaused, old, new, 1)
	}
	for name, raw := range map[string]string{
		"missing gap_count":      `{"state":"ok","last_tick_at":` + healthTick + `,"recorded_since":` + healthSince + `}`,
		"null gap_count":         `{"state":"ok","last_tick_at":` + healthTick + `,"gap_count":null,"recorded_since":` + healthSince + `}`,
		"text gap_count":         `{"state":"ok","last_tick_at":` + healthTick + `,"gap_count":"0","recorded_since":` + healthSince + `}`,
		"negative gap_count":     `{"state":"ok","last_tick_at":` + healthTick + `,"gap_count":-1,"recorded_since":` + healthSince + `}`,
		"fractional gap_count":   `{"state":"ok","last_tick_at":` + healthTick + `,"gap_count":0.5,"recorded_since":` + healthSince + `}`,
		"upper-case gap_count":   `{"state":"ok","last_tick_at":` + healthTick + `,"GAP_COUNT":0,"recorded_since":` + healthSince + `}`,
		"mixed-case gap_count":   `{"state":"ok","last_tick_at":` + healthTick + `,"Gap_Count":0,"recorded_since":` + healthSince + `}`,
		"case variant beside it": `{"state":"ok","last_tick_at":` + healthTick + `,"gap_count":5,"GAP_COUNT":0,"recorded_since":` + healthSince + `}`,
		"repeated gap_count":     `{"state":"ok","last_tick_at":` + healthTick + `,"gap_count":5,"gap_count":0,"recorded_since":` + healthSince + `}`,
		"repeated equal count":   `{"state":"ok","last_tick_at":` + healthTick + `,"gap_count":0,"gap_count":0,"recorded_since":` + healthSince + `}`,
		"repeated record start":  replace(`"recorded_since":`+healthSince, `"recorded_since":`+healthSince+`,"recorded_since":`+healthStarted),
		"repeated pause":         replace(`"last_pause":`+healthPause, `"last_pause":`+healthPause+`,"last_pause":`+healthPause),
		"repeated pause end":     replace(`"ended_at":`+healthEnded, `"ended_at":`+healthEnded+`,"ended_at":`+healthTick),
		"repeated paused time":   replace(`"paused_ms":1800000`, `"paused_ms":1,"paused_ms":1800000`),
		"case-variant pause key": replace(`"paused_ms":1800000`, `"Paused_MS":1800000`),
		"case-variant time key":  replace(`"recorded_since":`, `"Recorded_Since":`),
		"unknown key":            replace(`"state":"ok",`, `"state":"ok","cause":"network-outage",`),
		"unknown pause key":      replace(`"paused_ms":1800000`, `"paused_ms":1800000,"cause":"sleep"`),
		"missing state":          replace(`"state":"ok",`, ``),
		"unknown state":          replace(`"state":"ok"`, `"state":"asleep"`),
		"null recorded_since":    replace(`"recorded_since":`+healthSince, `"recorded_since":null`),
		"null pause":             replace(`"last_pause":`+healthPause, `"last_pause":null`),
		"list pause":             replace(`"last_pause":`+healthPause, `"last_pause":[]`),
		"pause without an end":   replace(`"ended_at":`+healthEnded+`,`, ``),
		"pause without a count":  replace(`"gap_count":3,`, ``),
		"pause without a length": replace(`,"paused_ms":1800000`, ``),
		"fractional paused time": replace(`"paused_ms":1800000`, `"paused_ms":1800000.5`),
		"text truncation":        replace(`"paused_ms":1800000`, `"paused_ms":1800000,"truncated":"true"`),
		"numeric time":           replace(`"last_tick_at":`+healthTick, `"last_tick_at":1789000000`),
		"local-format time":      replace(`"last_tick_at":`+healthTick, `"last_tick_at":"2026-09-10 10:41:00"`),
		"zero time":              replace(`"last_tick_at":`+healthTick, `"last_tick_at":"0001-01-01T00:00:00Z"`),
		"trailing value":         healthPaused + `{}`,
		"not an object":          `[]`,
		"empty":                  ``,
		"invalid UTF-8":          replace(`"state":"ok"`, "\"state\":\"ok\xff\""),
		"oversized":              `{"state":"` + strings.Repeat("x", 5000) + `","gap_count":0}`,
	} {
		t.Run(name, func(t *testing.T) {
			if health, err := decodeControllerHealth(json.RawMessage(raw)); err == nil {
				t.Fatalf("decoded a malformed health response as %+v", health)
			}
			// Through the route: a malformed controller response is a failed read.
			w := servePauses(t, func(context.Context) (api.Health, error) { return decodeControllerHealth(json.RawMessage(raw)) })
			if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "gap_count") {
				t.Fatalf("malformed health answered %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestWebControllerPausesUnavailableNeverLeaksErrorsOrClaimsContinuity(t *testing.T) {
	for _, mode := range []string{"missing", "error", "invalid", "clock fault", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			var load func(context.Context) (api.Health, error)
			switch mode {
			case "missing":
			case "error":
				load = func(context.Context) (api.Health, error) { return api.Health{}, errors.New("private-path secret") }
			case "invalid":
				load = func(context.Context) (api.Health, error) { return api.Health{State: "ok"}, nil }
			case "clock fault":
				load = func(context.Context) (api.Health, error) {
					return decodeControllerHealth(json.RawMessage(`{"state":"degraded","gap_count":2}`))
				}
			default:
				load = func(context.Context) (api.Health, error) { return pausedHealthFixture(), nil }
			}
			h := newWebHandler("127.0.0.1:9000", t.TempDir(), "bootstrap", "session", nil)
			h.loadControllerHealth = load
			r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9000/api/controller/pauses", nil)
			r.AddCookie(&http.Cookie{Name: webSessionCookie, Value: "session"})
			if mode == "canceled" {
				ctx, cancel := context.WithCancel(r.Context())
				cancel()
				r = r.WithContext(ctx)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			body := w.Body.String()
			if w.Code != http.StatusServiceUnavailable || w.Header().Get("Cache-Control") != "no-store" ||
				strings.Contains(body, "private") || strings.Contains(body, "secret") || strings.Contains(body, "gap_count") || strings.Contains(body, "recorded_since") {
				t.Fatalf("unsafe response %d: %s", w.Code, body)
			}
		})
	}
}

// startFakeController answers one request per connection on a real controller
// socket with the given bytes, and reports how much of them each client let it
// write. The web process authenticates to it with a well-formed session secret.
func startFakeController(t *testing.T, response []byte) (stateDir string, writes <-chan int) {
	t.Helper()
	dir, err := os.MkdirTemp("", "cz-pauses-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	secret := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	if err := os.WriteFile(filepath.Join(dir, localapi.AuthFilename), []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", filepath.Join(dir, localapi.SocketFilename))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	written := make(chan int, 4)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
				request, err := bufio.NewReader(conn).ReadBytes('\n')
				if err != nil || !strings.Contains(string(request), `"method":"health"`) || strings.Contains(string(request), `"params"`) {
					written <- -1
					return
				}
				n, _ := conn.Write(response)
				written <- n
			}()
		}
	}()
	return dir, written
}

// The route's real path: the web process reads the native answer from a Unix
// socket. The frame is bounded as it is read, before the envelope or the
// health answer is decoded.
func TestWebControllerPausesBoundsAndChecksTheNativeFrame(t *testing.T) {
	serve := func(t *testing.T, response string) (*httptest.ResponseRecorder, int) {
		t.Helper()
		dir, writes := startFakeController(t, []byte(response))
		h := newWebHandler("127.0.0.1:9000", t.TempDir(), "bootstrap", "session", nil)
		configureWebControllerPauses(h, dir)
		r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9000/api/controller/pauses", nil)
		r.AddCookie(&http.Cookie{Name: webSessionCookie, Value: "session"})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		select {
		case n := <-writes:
			if n < 0 {
				t.Fatal("the web process did not send one parameterless health request")
			}
			return w, n
		case <-time.After(10 * time.Second):
			t.Fatal("the fake controller was still writing after the route answered")
			return nil, 0
		}
	}
	envelope := func(result string) string { return `{"version":1,"id":"cli","result":` + result + `}` + "\n" }

	w, _ := serve(t, envelope(healthPaused))
	const want = `{"recorded_since":"2026-09-10T08:00:00Z","gap_count":5,"last_pause":{"started_at":"2026-09-10T10:00:00Z","ended_at":"2026-09-10T10:40:00Z","gap_count":3,"paused_ms":1800000}}`
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("a valid native answer over the socket: %d %s", w.Code, w.Body.String())
	}
	if w, _ = serve(t, envelope(healthQuiet)); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"recorded_since":"2026-09-10T08:00:00Z","gap_count":0}` {
		t.Fatalf("a valid quiet answer over the socket: %d %s", w.Code, w.Body.String())
	}

	// The whole frame is at the limit, then one byte over it. The result inside
	// is the same small valid answer both times.
	head := `{"version":1,"id":"cli","result":` + healthQuiet
	atLimit := head + strings.Repeat(" ", maxControllerHealthFrameBytes-len(head)-2) + "}\n"
	if w, _ = serve(t, atLimit); len(atLimit) != maxControllerHealthFrameBytes || w.Code != http.StatusOK {
		t.Fatalf("a %d-byte frame answered %d: %s", len(atLimit), w.Code, w.Body.String())
	}
	for name, response := range map[string]string{
		"frame one byte over the limit":  head + strings.Repeat(" ", maxControllerHealthFrameBytes-len(head)-1) + "}\n",
		"padding after a valid frame":    envelope(healthQuiet) + strings.Repeat(" ", maxControllerHealthFrameBytes),
		"oversized envelope key":         `{"version":1,"id":"cli","padding":"` + strings.Repeat("x", maxControllerHealthFrameBytes) + `","result":` + healthQuiet + "}\n",
		"oversized result":               envelope(`{"state":"ok","gap_count":0,"recorded_since":` + healthSince + `,"last_tick_at":` + healthTick + strings.Repeat(" ", maxControllerHealthFrameBytes) + `}`),
		"second frame":                   envelope(healthQuiet) + envelope(healthQuiet),
		"repeated envelope result":       `{"version":1,"id":"cli","result":` + healthPaused + `,"result":` + healthQuiet + "}\n",
		"case-variant envelope result":   `{"version":1,"id":"cli","result":` + healthQuiet + `,"Result":` + healthPaused + "}\n",
		"unknown envelope key":           `{"version":1,"id":"cli","result":` + healthQuiet + `,"note":"x"}` + "\n",
		"result with a controller error": `{"version":1,"id":"cli","result":` + healthQuiet + `,"error":{"code":"internal_error","message":"private detail"}}` + "\n",
		"controller error":               `{"version":1,"id":"cli","error":{"code":"internal_error","message":"private detail"}}` + "\n",
		"another call's answer":          `{"version":1,"id":"other","result":` + healthQuiet + "}\n",
		"case-variant key in the result": envelope(strings.Replace(healthQuiet, `"gap_count"`, `"GAP_COUNT"`, 1)),
		"repeated key in the result":     envelope(strings.Replace(healthQuiet, `"gap_count":0`, `"gap_count":3,"gap_count":0`, 1)),
		"no answer":                      ``,
	} {
		t.Run(name, func(t *testing.T) {
			w, _ := serve(t, response)
			body := w.Body.String()
			if w.Code != http.StatusServiceUnavailable || strings.Contains(body, "gap_count") || strings.Contains(body, "recorded_since") || strings.Contains(body, "private") {
				t.Fatalf("answered %d: %s", w.Code, body)
			}
		})
	}

	// A peer that streams megabytes is cut off after one byte past the limit:
	// the route answers 503 and the peer cannot finish writing.
	const streamed = 8 << 20
	w, n := serve(t, head+strings.Repeat(" ", streamed))
	if w.Code != http.StatusServiceUnavailable || n >= streamed {
		t.Fatalf("a streamed response answered %d after the peer wrote %d of %d bytes", w.Code, n, streamed)
	}
}

// A health read is a tick, so a read taken just after the computer wakes
// already counts the gap that covers the sleep, and is ok. A degraded answer
// is a clock fault or a controller that is not measuring; with or without
// times it is never published, as "no gap" or otherwise.
func TestWebControllerPausesRefusesADegradedAnswer(t *testing.T) {
	answer := func(health string) (int, string) {
		t.Helper()
		dir, _ := startFakeController(t, []byte(`{"version":1,"id":"cli","result":`+health+"}\n"))
		h := newWebHandler("127.0.0.1:9000", t.TempDir(), "bootstrap", "session", nil)
		configureWebControllerPauses(h, dir)
		r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9000/api/controller/pauses", nil)
		r.AddCookie(&http.Cookie{Name: webSessionCookie, Value: "session"})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	for name, health := range map[string]string{
		"clock fault":                         `{"state":"degraded","gap_count":2}`,
		"clock fault before any gap":          `{"state":"degraded","gap_count":0}`,
		"degraded with times and no gap":      `{"state":"degraded","last_tick_at":"2026-09-10T09:00:00Z","gap_count":0,"recorded_since":"2026-09-10T08:00:00Z"}`,
		"degraded with an earlier pause kept": strings.Replace(healthPaused, `"state":"ok"`, `"state":"degraded"`, 1),
	} {
		status, body := answer(health)
		if status != http.StatusServiceUnavailable || strings.Contains(body, "gap_count") || strings.Contains(body, "recorded_since") {
			t.Fatalf("%s answered %d %s, want 503 without a record", name, status, body)
		}
	}
	// The read just after a 30-second sleep closes the gap itself.
	status, body := answer(`{"state":"ok","last_tick_at":"2026-09-10T09:00:30.05Z","gap_count":1,"last_gap_at":"2026-09-10T09:00:30.05Z","last_pause":{"started_at":"2026-09-10T09:00:00Z","ended_at":"2026-09-10T09:00:30.05Z","gap_count":1,"paused_ms":30050},"recorded_since":"2026-09-10T08:00:00Z"}`)
	const want = `{"recorded_since":"2026-09-10T08:00:00Z","gap_count":1,"last_pause":{"started_at":"2026-09-10T09:00:00Z","ended_at":"2026-09-10T09:00:30.05Z","gap_count":1,"paused_ms":30050}}`
	if status != http.StatusOK || body != want {
		t.Fatalf("the gap a wake read recorded answered %d %s", status, body)
	}
}
