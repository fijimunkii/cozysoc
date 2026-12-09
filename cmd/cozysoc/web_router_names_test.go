package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
)

func namesStatus(cycle map[string]string) api.AutomaticStatus {
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	return api.AutomaticStatus{SchemaVersion: 1, State: "on", AuthorizationID: "automatic-checks.a", ScopeID: "scope.home", Gateway: "192.168.1.1",
		RouterNames: true, LastCycleAt: &at, LastCycle: cycle}
}

func TestWebAutomaticStatusProjectsRouterNames(t *testing.T) {
	full := map[string]string{"gateway": "ran", "resolver": "not-included", "names": "ran", "names_asked": "3", "names_named": "2", "names_no_name": "1", "names_no_answer": "0"}
	out, err := projectWebAutomaticStatus(namesStatus(full))
	if err != nil || !out.NamesIncluded || out.LastCycle.Names == nil || out.LastCycle.Names.Result != "ran" || *out.LastCycle.Names.Asked != 3 || *out.LastCycle.Names.Named != 2 {
		t.Fatalf("got %+v %v", out, err)
	}
	raw, _ := json.Marshal(out)
	if !strings.Contains(string(raw), `"names":{"result":"ran","asked":3,"named":2,"no_name":1,"no_answer":0}`) {
		t.Fatalf("json %s", raw)
	}
	if out, err := projectWebAutomaticStatus(namesStatus(map[string]string{"gateway": "disabled", "resolver": "not-included", "names": "skipped"})); err != nil || out.LastCycle.Names.Asked != nil {
		t.Fatalf("skipped without counts: %+v %v", out, err)
	}
	bad := []map[string]string{
		{"gateway": "ran", "resolver": "not-included"},                          // names missing
		{"gateway": "ran", "resolver": "not-included", "names": "ran"},          // ran without counts
		{"gateway": "ran", "resolver": "not-included", "names": "not-included"}, // wrong value
		{"gateway": "ran", "resolver": "not-included", "names": "ran", "names_asked": "1", "names_named": "1", "names_no_name": "1", "names_no_answer": "0"}, // more outcomes than asked
		{"gateway": "ran", "resolver": "not-included", "names": "ran", "names_asked": "9", "names_named": "0", "names_no_name": "0", "names_no_answer": "0"}, // over the limit
		{"gateway": "ran", "resolver": "not-included", "names": "ran", "names_asked": "1", "names_named": "x", "names_no_name": "0", "names_no_answer": "0"},
		{"gateway": "ran", "resolver": "not-included", "names": "ran", "names_asked": "1", "names_named": "0", "names_no_name": "0", "names_nope": "0"},
	}
	for _, cycle := range bad {
		if _, err := projectWebAutomaticStatus(namesStatus(cycle)); err == nil {
			t.Errorf("accepted %v", cycle)
		}
	}
	// Without router names, a summary that names them is refused.
	s := namesStatus(full)
	s.RouterNames = false
	if _, err := projectWebAutomaticStatus(s); err == nil {
		t.Fatal("accepted router-name results for an authorization without them")
	}
}

func TestWebDeviceRowsCarryOnlyAValidRouterName(t *testing.T) {
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	row := func(name string, learned time.Time) []api.ListedDevice {
		return []api.ListedDevice{{DevicePresence: api.DevicePresence{ID: "device.a"}, RouterName: &api.DeviceRouterName{Name: name, LearnedAt: learned}}}
	}
	if !webDeviceAddressesValid(row("Living-Room", at)) {
		t.Fatal("refused a valid router name")
	}
	for _, name := range []string{"", "has space", "<script>", "a.b", strings.Repeat("x", 64), "localhost"} {
		if webDeviceAddressesValid(row(name, at)) {
			t.Errorf("accepted router name %q", name)
		}
	}
	if webDeviceAddressesValid(row("tv", time.Time{})) {
		t.Fatal("accepted a router name without a time")
	}
}

func TestWebAutomaticReviewWithNamesReplacesAndKeepsTheDNSCheck(t *testing.T) {
	fake := &automaticControlFake{}
	h := automaticControlHandler(t, fake)
	fake.current = &api.AutomaticStatus{SchemaVersion: 1, State: "on", AuthorizationID: "automatic-checks.a", ScopeID: "scope.home", Gateway: "192.168.1.1", ResolverSelectionID: "selection.0123456789abcdef0123456789abcdef"}
	review := nativeAutomaticReview()
	review.RouterNames, review.Replaces = true, true
	review.Resolver = &api.AutomaticResolverDisclosure{SelectionID: "selection.0123456789abcdef0123456789abcdef", Endpoint: "192.168.1.1:53", Name: "example.com.", QueryType: "A", MayForwardUpstream: true}
	fake.review = review
	// A disclosure that misdescribes the endpoint is refused.
	for _, bad := range []api.AutomaticResolverDisclosure{
		{SelectionID: review.Resolver.SelectionID, Endpoint: "8.8.8.8:53", Name: "example.com.", QueryType: "A", MayForwardUpstream: true},
		{SelectionID: review.Resolver.SelectionID, Endpoint: "192.168.1.1:53", Name: "example.com.", QueryType: "A", OutsideEnrolledPrefixes: true, MayForwardUpstream: true},
		{SelectionID: review.Resolver.SelectionID, Endpoint: "192.168.1.1:53", Name: "example.com.", QueryType: "A"},
		{SelectionID: review.Resolver.SelectionID, Endpoint: "127.0.0.1:53", Name: "example.com.", QueryType: "A", OutsideEnrolledPrefixes: true, MayForwardUpstream: true},
	} {
		r := review
		r.Resolver = &bad
		if _, err := projectWebAutomaticReview(r, api.AutomaticReviewParams{RouterNames: true, Replace: true}, time.Now()); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	w := automaticPost(t, h, "review", `{"router_names":true}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if len(fake.asked) != 1 || fake.asked[0] != (api.AutomaticReviewParams{RouterNames: true, Replace: true}) {
		t.Fatalf("asked %+v", fake.asked)
	}
	var got webAutomaticReview
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || !got.RouterNames || !got.Replaces || got.Resolver == nil || got.Resolver.Name != "example.com." {
		t.Fatalf("review %+v %v", got, err)
	}
	if strings.Contains(w.Body.String(), "selection.") || strings.Contains(w.Body.String(), review.Token) {
		t.Fatalf("review leaks an identifier: %s", w.Body)
	}
	// A controller review that does not match what was asked is refused.
	h = automaticControlHandler(t, fake)
	fake.review.RouterNames = false
	if w := automaticPost(t, h, "review", `{"router_names":true}`); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("mismatched review: %d", w.Code)
	}
}
