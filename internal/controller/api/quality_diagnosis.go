package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"time"
)

const MethodQualityDiagnosis = "network-quality.diagnosis"

// QualityDiagnosis is a comparison of retained runs, never current connectivity.
// It accepts no client-selected scope, time, target, policy or execution options.
type QualityDiagnosis struct {
	SchemaVersion       int                         `json:"schema_version"`
	Mode                string                      `json:"mode"`
	Enrolled            bool                        `json:"enrolled"`
	ScopeID             string                      `json:"scope_id,omitempty"`
	ReadAt              time.Time                   `json:"read_at"`
	Since               time.Time                   `json:"since"`
	RunLimitPerLayer    int                         `json:"run_limit_per_layer"`
	ScanLimitPerLayer   int                         `json:"scan_limit_per_layer"`
	Truncated           bool                        `json:"truncated"`
	ScanTruncated       bool                        `json:"scan_truncated"`
	AssessmentAt        *time.Time                  `json:"assessment_at,omitempty"`
	MaxCompletionSkewMS int                         `json:"max_completion_skew_ms"`
	FreshnessMS         int                         `json:"freshness_ms"`
	Selected            []QualityDiagnosisRun       `json:"selected"`
	Compared            []QualityDiagnosisReference `json:"compared"`
	EvidenceStart       *time.Time                  `json:"evidence_start,omitempty"`
	EvidenceEnd         *time.Time                  `json:"evidence_end,omitempty"`
	Conclusion          string                      `json:"conclusion"`
	Confidence          string                      `json:"confidence"`
	Summary             string                      `json:"summary"`
	NextStep            string                      `json:"next_step"`
	Limitations         []string                    `json:"limitations"`
	// ControllerGap is present exactly when Conclusion is
	// "controller-observation-gap".
	ControllerGap *QualityDiagnosisControllerGap `json:"controller_gap,omitempty"`
	// Basis is "one-shot" (the latest run of each layer that a person
	// approved) or "automatic-cycle" (the runs of the latest automatic cycle).
	Basis string `json:"basis"`
	// Cycle is present exactly when Basis is "automatic-cycle".
	Cycle *QualityDiagnosisCycle `json:"cycle,omitempty"`
}

// QualityDiagnosisCycle describes the automatic cycle a comparison is based
// on. Gateway and Resolver are the cycle's own record of each layer ("ran",
// "skipped", "disabled"), or "unknown" while the cycle has no summary.
type QualityDiagnosisCycle struct {
	ID        string    `json:"id"`
	StartedAt time.Time `json:"started_at"`
	Finished  bool      `json:"finished"`
	Gateway   string    `json:"gateway"`
	Resolver  string    `json:"resolver"`
}

// QualityDiagnosisControllerGap is what the selected runs' controller stamps
// say about the controller between the earliest stamp of any phase and the
// latest terminal stamp of those runs. It is about the controller, never the network.
//
// Kind "paused": the stamps share one controller lifetime and that controller
// recorded GapCount health gaps (each at least 1) in that span, with PausedMS
// of time inside them, rounded up to a whole millisecond (at least 1). Kind
// "restarted": the stamps come from more than one controller lifetime, because
// the controller restarted or saw its monotonic clock go backwards or stop, so
// nothing is known about the time between them; both counts are absent.
type QualityDiagnosisControllerGap struct {
	Kind     string `json:"kind"`
	GapCount uint64 `json:"gap_count,omitempty"`
	PausedMS int64  `json:"paused_ms,omitempty"`
}

var errControllerGap = errors.New("controller gap is malformed")

// UnmarshalJSON decodes exactly the encoded shape: a kind, and counts only
// when they are positive. A repeated field takes its last value, as
// encoding/json and the browser's JSON.parse do, and the final values are
// validated. An explicit zero or null count, an unknown field, or a missing
// kind is rejected, as the browser rejects them, rather than being read as an
// absent count. A null controller_gap itself
// never reaches this decoder and is absent, as the browser also reads it.
func (g *QualityDiagnosisControllerGap) UnmarshalJSON(raw []byte) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return errControllerGap
	}
	// Keep the last value of each field, then decode and validate those.
	fields := map[string]json.RawMessage{}
	for d.More() {
		token, err := d.Token()
		name, ok := token.(string)
		if err != nil || !ok {
			return errControllerGap
		}
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return errControllerGap
		}
		fields[name] = value
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') {
		return errControllerGap
	}
	var out QualityDiagnosisControllerGap
	for name, value := range fields {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return errControllerGap
		}
		var err error
		switch name {
		case "kind":
			err = json.Unmarshal(value, &out.Kind)
		case "gap_count":
			if err = json.Unmarshal(value, &out.GapCount); err == nil && out.GapCount == 0 {
				err = errControllerGap
			}
		case "paused_ms":
			if err = json.Unmarshal(value, &out.PausedMS); err == nil && out.PausedMS == 0 {
				err = errControllerGap
			}
		default:
			err = errControllerGap
		}
		if err != nil {
			return errControllerGap
		}
	}
	if _, ok := fields["kind"]; !ok {
		return errControllerGap
	}
	*g = out
	return nil
}

type QualityDiagnosisReference struct {
	Kind  string `json:"kind"`
	RunID string `json:"run_id"`
}
type QualityDiagnosisRun struct {
	// HTTPS retains phase and response provenance. Its shared identity, times
	// and outcome must agree with the enclosing selected-run fields.
	HTTPS *HTTPSHistoryRun `json:"https,omitempty"`
	QualityDiagnosisReference
	InterfaceName    string                    `json:"interface_name"`
	InterfaceIndex   int                       `json:"interface_index"`
	LastAuditAt      time.Time                 `json:"last_audit_at"`
	ExecutionOutcome string                    `json:"execution_outcome"`
	SampleStatus     string                    `json:"sample_status"`
	StartedAt        *time.Time                `json:"started_at,omitempty"`
	CompletedAt      *time.Time                `json:"completed_at,omitempty"`
	Selection        *ResolverHistorySelection `json:"selection,omitempty"`
}
