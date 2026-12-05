package main

import (
	"strings"
	"testing"

	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
)

// An unavailable check points to the stored opt-in first, with the serve flag
// as the alternative, and never claims a separately started controller is
// the only way.
func TestUnavailableCheckErrorsPointToTheStoredOptIn(t *testing.T) {
	unavailable := &localapi.ResponseError{Code: "unavailable", Message: "unavailable"}
	for name, tc := range map[string]struct {
		err  error
		want []string
	}{
		"gateway":  {gatewayCommandError(unavailable, false), []string{"`cozysoc controller checks set gateway on`", "--experimental-gateway-checks"}},
		"resolver": {resolverCommandError(unavailable, false), []string{"`cozysoc controller checks set resolver on`", "--experimental-resolver-checks", "active saved selection"}},
		"https":    {httpsCommandError(unavailable, false), []string{"`cozysoc controller checks set https on`", "--experimental-https-checks", "active saved selection"}},
	} {
		if tc.err == nil {
			t.Fatalf("%s: no error", name)
		}
		for _, want := range tc.want {
			if !strings.Contains(tc.err.Error(), want) {
				t.Errorf("%s: %q missing %q", name, tc.err, want)
			}
		}
		if strings.Contains(tc.err.Error(), "separately started") {
			t.Errorf("%s: still requires a separately started controller: %q", name, tc.err)
		}
	}
}
