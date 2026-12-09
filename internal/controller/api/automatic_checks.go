package api

import "time"

// Automatic network-quality checks (ADR 0008). These native methods review,
// approve, inspect and turn off one standing authorization. Approval needs the
// token of a review the controller issued; no method accepts a target, budget,
// interval or attachment evidence from the caller.
const (
	MethodAutomaticReview  = "network-quality.automatic-review"
	MethodAutomaticConfirm = "network-quality.automatic-confirm"
	MethodAutomaticRevoke  = "network-quality.automatic-revoke"
	MethodAutomaticStatus  = "network-quality.automatic-status"
)

// AutomaticReviewParams names an optional saved resolver selection ("" for
// gateway only), whether to include router names (ADR 0013), and whether the
// review may replace the active authorization.
type AutomaticReviewParams struct {
	ResolverSelectionID string `json:"resolver_selection_id"`
	RouterNames         bool   `json:"router_names"`
	Replace             bool   `json:"replace"`
}

type AutomaticConfirmParams struct {
	Token string `json:"token"`
}

// AutomaticResolverDisclosure is what a scheduled resolver check sends.
type AutomaticResolverDisclosure struct {
	SelectionID             string `json:"selection_id"`
	Endpoint                string `json:"endpoint"`
	Name                    string `json:"name"`
	QueryType               string `json:"query_type"`
	OutsideEnrolledPrefixes bool   `json:"outside_enrolled_prefixes"`
	MayForwardUpstream      bool   `json:"may_forward_upstream"`
}

// AutomaticReview is the disclosure a person approves. Token is single-use and
// expires at ExpiresAt; it is not approval by itself.
type AutomaticReview struct {
	SchemaVersion   int                          `json:"schema_version"`
	Token           string                       `json:"token"`
	ExpiresAt       time.Time                    `json:"expires_at"`
	ScopeID         string                       `json:"scope_id"`
	InterfaceName   string                       `json:"interface_name"`
	Prefixes        []string                     `json:"prefixes"`
	Gateway         string                       `json:"gateway"`
	IntervalSeconds int                          `json:"interval_seconds"`
	Resolver        *AutomaticResolverDisclosure `json:"resolver,omitempty"`
	RouterNames     bool                         `json:"router_names"`
	Replaces        bool                         `json:"replaces"`
	Disclosure      []string                     `json:"disclosure"`
}

// AutomaticStatus describes the schedule. It is not network coverage.
type AutomaticStatus struct {
	SchemaVersion       int               `json:"schema_version"`
	State               string            `json:"state"`
	Reason              string            `json:"reason,omitempty"`
	AuthorizationID     string            `json:"authorization_id,omitempty"`
	ScopeID             string            `json:"scope_id,omitempty"`
	Gateway             string            `json:"gateway,omitempty"`
	ResolverSelectionID string            `json:"resolver_selection_id,omitempty"`
	RouterNames         bool              `json:"router_names,omitempty"`
	LastCycleAt         *time.Time        `json:"last_cycle_at,omitempty"`
	LastCycle           map[string]string `json:"last_cycle,omitempty"`
}
