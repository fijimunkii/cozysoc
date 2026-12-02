package gatewayrun

import (
	"context"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/runstamp"
)

var stampLifetime = strings.Repeat("ab", 16)

// stampThreshold is the controller's gap threshold: three two-second ticks.
const stampThreshold = int64(6 * time.Second)

// stampSource hands out stamps that advance by step and logs, with the event
// clock, the order in which the control consults them. With flip, every
// second stamp is of another lifetime, as after a clock reset.
type stampSource struct {
	mu    sync.Mutex
	next  runstamp.Stamp
	step  time.Duration
	flip  bool
	given []runstamp.Stamp
	calls []string
}

func (s *stampSource) stamp() (runstamp.Stamp, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next.ElapsedNS += int64(s.step)
	out := s.next
	if s.flip && len(s.given)%2 == 1 {
		out.Lifetime = strings.Repeat("cd", 16)
	}
	s.given = append(s.given, out)
	s.calls = append(s.calls, "stamp")
	return out, true
}

func (s *stampSource) clock(now func() time.Time) func() time.Time {
	return func() time.Time {
		s.mu.Lock()
		s.calls = append(s.calls, "now")
		s.mu.Unlock()
		return now()
	}
}

func TestEventsCarryABracketedStamp(t *testing.T) {
	for _, tc := range []struct {
		name    string
		step    time.Duration
		flip    bool
		stamped bool
	}{
		{"within the bracket", 10 * time.Millisecond, false, true},
		{"at the bracket", runstamp.MaxStampBracket, false, true},
		{"beyond the bracket", runstamp.MaxStampBracket + 1, false, false},
		{"across a lifetime change", time.Millisecond, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := &stampSource{next: runstamp.Stamp{Lifetime: stampLifetime, ElapsedNS: int64(time.Hour), ThresholdNS: stampThreshold}, step: tc.step, flip: tc.flip}
			c, clock, audit, _ := fixture(t)
			c.deps.Stamp = source.stamp
			r := prepare(t, c)
			c.deps.Now = source.clock(clock.now)
			if result, err := c.Run(context.Background(), r.Ticket, true); err != nil || result.Outcome != "completed" {
				t.Fatalf("%+v %v", result, err)
			}
			events := audit.copy()
			if len(events) != 3 || len(source.given) != 6 {
				t.Fatalf("%d events, %d stamps", len(events), len(source.given))
			}
			// Each record reads the event clock between two stamps.
			var stamps []int
			for i, call := range source.calls {
				if call == "stamp" {
					stamps = append(stamps, i)
				}
			}
			for k := 0; k < len(stamps); k += 2 {
				if stamps[k]+2 != stamps[k+1] || source.calls[stamps[k]+1] != "now" {
					t.Fatalf("event clock not bracketed by stamps: %v", source.calls)
				}
			}
			for i, e := range events {
				if e.SchemaVersion != EventSchemaVersion {
					t.Fatalf("event %d version %d", i, e.SchemaVersion)
				}
				if !tc.stamped {
					if e.Controller != nil {
						t.Fatalf("event %d carries %+v outside the bracket", i, e.Controller)
					}
					continue
				}
				// Authorized and admitted events carry the stamp before the
				// event clock; a finished event the one after it.
				want := source.given[2*i]
				if e.State == "finished" {
					want = source.given[2*i+1]
				}
				if e.Controller == nil || *e.Controller != want {
					t.Fatalf("event %d (%s) carries %+v, want %+v", i, e.State, e.Controller, want)
				}
			}
			if !tc.stamped {
				return
			}
			run, err := DescribeRetainedRun(events, clock.now())
			if err != nil || !reflect.DeepEqual([]*runstamp.Stamp{run.AuthorizationStamp, run.AdmissionStamp, run.TerminalStamp},
				[]*runstamp.Stamp{events[0].Controller, events[1].Controller, events[2].Controller}) {
				t.Fatalf("phase stamps not carried: %+v %v", run, err)
			}
			run.TerminalStamp.GapCount = 99
			if events[2].Controller.GapCount == 99 {
				t.Fatal("retained run aliases the event's stamp")
			}
		})
	}
}

func runOnce(t *testing.T, c *Control) Result {
	t.Helper()
	r := prepare(t, c)
	result, err := c.Run(context.Background(), r.Ticket, true)
	if err != nil || result.Outcome != "completed" {
		t.Fatalf("%+v %v", result, err)
	}
	return result
}

func TestMissingOrRefusedStampOmitsController(t *testing.T) {
	for name, source := range map[string]runstamp.Source{
		"nil":     nil,
		"refused": func() (runstamp.Stamp, bool) { return runstamp.Stamp{Lifetime: stampLifetime}, false },
		"invalid": func() (runstamp.Stamp, bool) { return runstamp.Stamp{Lifetime: "not-a-lifetime"}, true },
		"panic":   func() (runstamp.Stamp, bool) { panic("stamp failed") },
	} {
		t.Run(name, func(t *testing.T) {
			c, _, audit, _ := fixture(t)
			c.deps.Stamp = source
			runOnce(t, c)
			for _, e := range audit.copy() {
				raw, _ := json.Marshal(e)
				if e.SchemaVersion != EventSchemaVersion || e.Controller != nil || strings.Contains(string(raw), `"controller"`) {
					t.Fatalf("unstamped event: %s", raw)
				}
			}
		})
	}
}

func stampedHistory(t *testing.T) ([]Event, time.Time) {
	t.Helper()
	events, asOf := historicalEvents(t, 3)
	for i := range events {
		events[i].SchemaVersion = EventSchemaVersion
		events[i].Controller = &runstamp.Stamp{Lifetime: stampLifetime, ElapsedNS: int64(time.Hour) + int64(i)*int64(time.Second), GapCount: 2, PausedNS: int64(time.Minute), ThresholdNS: stampThreshold}
	}
	return events, asOf
}

func TestStampedEventDecodingIsExact(t *testing.T) {
	events, _ := stampedHistory(t)
	raw, _ := json.Marshal(events[2])
	got, err := DecodeRetainedEvent(raw)
	if err != nil || !reflect.DeepEqual(got, events[2]) {
		t.Fatal("valid stamped event rejected", err)
	}
	stamp := `"controller":{"lifetime":"` + stampLifetime + `","elapsed_ns":3602000000000,"gap_count":2,"paused_ns":60000000000,"threshold_ns":6000000000}`
	if !strings.Contains(string(raw), stamp) {
		t.Fatalf("unexpected stamp encoding: %s", raw)
	}
	unstamped := events[2]
	unstamped.Controller = nil
	plain, _ := json.Marshal(unstamped)
	if got, err := DecodeRetainedEvent(plain); err != nil || got.Controller != nil {
		t.Fatal("refused stamp must remain readable", err)
	}
	legacy := strings.Replace(string(raw), `"schema_version":`+strconv.Itoa(EventSchemaVersion), `"schema_version":2`, 1)
	for name, malformed := range map[string]string{
		"legacy with stamp": legacy,
		"extra key":         strings.Replace(string(raw), `"gap_count":2`, `"gap_count":2,"wall":1`, 1),
		"missing key":       strings.Replace(string(raw), `,"paused_ns":60000000000`, ``, 1),
		"missing threshold": strings.Replace(string(raw), `,"threshold_ns":6000000000`, ``, 1),
		"zero threshold":    strings.Replace(string(raw), `"threshold_ns":6000000000`, `"threshold_ns":0`, 1),
		"impossible gaps":   strings.Replace(string(raw), `"threshold_ns":6000000000`, `"threshold_ns":60000000000`, 1),
		"duplicate key":     strings.Replace(string(raw), `"gap_count":2`, `"gap_count":2,"gap_count":2`, 1),
		"case":              strings.Replace(string(raw), `"lifetime"`, `"Lifetime"`, 1),
		"null field":        strings.Replace(string(raw), `"gap_count":2`, `"gap_count":null`, 1),
		"null stamp":        strings.Replace(string(raw), stamp, `"controller":null`, 1),
		"not an object":     strings.Replace(string(raw), stamp, `"controller":"`+stampLifetime+`"`, 1),
		"negative count":    strings.Replace(string(raw), `"gap_count":2`, `"gap_count":-2`, 1),
		"fraction":          strings.Replace(string(raw), `"elapsed_ns":3602000000000`, `"elapsed_ns":1.5`, 1),
		"invalid stamp":     strings.Replace(string(raw), `"paused_ns":60000000000`, `"paused_ns":0`, 1),
		"bad lifetime":      strings.Replace(string(raw), stampLifetime, strings.ToUpper(stampLifetime), 1),
	} {
		if _, err := DecodeRetainedEvent([]byte(malformed)); err != ErrHistory {
			t.Errorf("%s: accepted", name)
		}
	}
	old := events[2]
	old.SchemaVersion = 2
	if ValidateEvent(old) == nil {
		t.Fatal("a version 2 event may not carry a stamp")
	}
}

func TestRetainedRunChecksPhaseStamps(t *testing.T) {
	events, asOf := stampedHistory(t)
	run, err := DescribeRetainedRun(events, asOf)
	if err != nil || *run.AuthorizationStamp != *events[0].Controller || *run.AdmissionStamp != *events[1].Controller || *run.TerminalStamp != *events[2].Controller {
		t.Fatalf("phase stamps not carried: %+v %v", run, err)
	}
	// A refused stamp on one phase leaves the others to agree.
	events[1].Controller = nil
	run, err = DescribeRetainedRun(events, asOf)
	if err != nil || run.AdmissionStamp != nil || run.AuthorizationStamp == nil || run.TerminalStamp == nil {
		t.Fatalf("unstamped phase rejected: %+v %v", run, err)
	}
	// A restart or clock reset between phases starts a new lifetime, whose
	// counts start again from zero. The run stays readable, with each phase's
	// own stamp; only stamps of one lifetime are compared.
	for name, mutate := range map[string]func([]Event){
		"before terminal": func(e []Event) {
			*e[2].Controller = runstamp.Stamp{Lifetime: strings.Repeat("cd", 16), ElapsedNS: int64(time.Second), ThresholdNS: stampThreshold}
		},
		"before admission": func(e []Event) {
			for _, st := range []*runstamp.Stamp{e[1].Controller, e[2].Controller} {
				st.Lifetime, st.ElapsedNS, st.GapCount, st.PausedNS = strings.Repeat("cd", 16), st.ElapsedNS-int64(time.Hour), 0, 0
			}
		},
		"across an unstamped phase": func(e []Event) { e[1].Controller = nil; e[2].Controller.Lifetime = strings.Repeat("cd", 16) },
	} {
		t.Run("lifetime changes "+name, func(t *testing.T) {
			e, asOf := stampedHistory(t)
			mutate(e)
			r, err := DescribeRetainedRun(e, asOf)
			if err != nil || !reflect.DeepEqual([]*runstamp.Stamp{r.AuthorizationStamp, r.AdmissionStamp, r.TerminalStamp}, []*runstamp.Stamp{e[0].Controller, e[1].Controller, e[2].Controller}) {
				t.Fatalf("lifetime change rejected: %+v %v", r, err)
			}
			if !r.AuthorizedAt.Equal(e[0].At) || !r.AdmittedAt.Equal(e[1].At) || !r.TerminalAt.Equal(e[2].At) {
				t.Fatalf("phase times not carried: %+v", r)
			}
		})
	}
	for name, mutate := range map[string]func([]Event){
		"lifetime returns": func(e []Event) { e[1].Controller.Lifetime = strings.Repeat("cd", 16) },
		"backwards":        func(e []Event) { e[1].Controller.ElapsedNS = e[0].Controller.ElapsedNS - 1 },
		"fewer gaps":       func(e []Event) { e[2].Controller.GapCount, e[2].Controller.PausedNS = 1, 1 },
		"paused too long": func(e []Event) {
			e[2].Controller.GapCount, e[2].Controller.PausedNS = 3, e[0].Controller.PausedNS+3*int64(time.Second)
		},
		"skipping a phase": func(e []Event) {
			e[1].Controller = nil
			e[2].Controller.GapCount, e[2].Controller.PausedNS = 1, int64(7*time.Second)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, asOf := stampedHistory(t)
			mutate(e)
			if r, err := DescribeRetainedRun(e, asOf); err != ErrHistory || !reflect.DeepEqual(r, RetainedRun{}) {
				t.Fatalf("contradicting stamps accepted: %+v %v", r, err)
			}
		})
	}
}
