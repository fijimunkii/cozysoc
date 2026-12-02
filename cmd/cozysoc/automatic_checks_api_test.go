package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/attachment"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
)

func TestAutomaticErrorsBecomeFixedMessages(t *testing.T) {
	for err, want := range map[error]string{
		errAutomaticActive:                       "already on",
		errAutomaticChanged:                      "changed since the review",
		attachment.ErrMismatch:                   "not attached to the enrolled network",
		errors.New("sqlite: disk I/O at /Users"): "automatic checks are unavailable",
	} {
		var public localapi.PublicError
		if got := publicAutomaticError(err); !errors.As(got, &public) || !strings.Contains(public.Message, want) || strings.Contains(public.Message, "/Users") {
			t.Errorf("%v -> %v; want a message containing %q", err, got, want)
		}
	}
}

func TestAutomaticDisclosureStatesTrafficAndTheResidualRisk(t *testing.T) {
	r := api.AutomaticReview{Gateway: "192.168.1.1", InterfaceName: "en0", Prefixes: []string{"192.168.1.0/24"}, IntervalSeconds: 900,
		Resolver: &api.AutomaticResolverDisclosure{Endpoint: "9.9.9.9:53", Name: "example.com.", QueryType: "A", OutsideEnrolledPrefixes: true, MayForwardUpstream: true}}
	text := strings.Join(automaticDisclosure(r), "\n")
	for _, want := range []string{"Every 15 minutes", "3 ICMP echo requests", "192.168.1.1", "one DNS question (A example.com.) to 9.9.9.9:53, outside the enrolled network",
		"may forward the question upstream", "best effort", "another network", "cozysoc automatic-checks off"} {
		if !strings.Contains(text, want) {
			t.Errorf("disclosure missing %q:\n%s", want, text)
		}
	}
}

func TestAutomaticMethodsWithoutTheScheduler(t *testing.T) {
	h := &controllerAPIHandler{}
	if s, err := h.AutomaticStatus(context.Background()); err != nil || s.State != "off" || s.Reason != "unavailable" {
		t.Fatalf("status = %+v, %v", s, err)
	}
	if _, err := h.AutomaticReview(context.Background(), api.AutomaticReviewParams{}); err == nil {
		t.Fatal("review without a scheduler succeeded")
	}
}
