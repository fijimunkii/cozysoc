package api

import (
	"encoding/json"
	"testing"
)

func TestControllerGapDecodesOnlyTheEncodedShape(t *testing.T) {
	for raw, want := range map[string]QualityDiagnosisControllerGap{
		`{"kind":"restarted"}`:                           {Kind: "restarted"},
		`{"kind":"paused","gap_count":3,"paused_ms":72}`: {Kind: "paused", GapCount: 3, PausedMS: 72},
		`{"paused_ms":1,"kind":"paused","gap_count":1}`:  {Kind: "paused", GapCount: 1, PausedMS: 1},
		// A repeated field takes its last value, as JSON.parse does.
		`{"kind":"paused","gap_count":0,"gap_count":2,"paused_ms":9}`:      {Kind: "paused", GapCount: 2, PausedMS: 9},
		`{"kind":"restarted","kind":"paused","gap_count":1,"paused_ms":1}`: {Kind: "paused", GapCount: 1, PausedMS: 1},
	} {
		var got QualityDiagnosisControllerGap
		if err := json.Unmarshal([]byte(raw), &got); err != nil || got != want {
			t.Errorf("%s: %+v %v", raw, got, err)
		}
		encoded, _ := json.Marshal(want)
		var again QualityDiagnosisControllerGap
		if err := json.Unmarshal(encoded, &again); err != nil || again != want {
			t.Errorf("%s does not round-trip: %v", encoded, err)
		}
	}
	for _, raw := range []string{
		`{"kind":"restarted","gap_count":0}`,
		`{"kind":"restarted","paused_ms":0}`,
		`{"kind":"paused","gap_count":null,"paused_ms":1}`,
		`{"kind":null}`,
		`{"gap_count":1,"paused_ms":1}`,
		`{"kind":"paused","gap_count":2,"gap_count":0,"paused_ms":9}`,
		`{"kind":"paused","gap_count":2,"paused_ms":9,"paused_ms":null}`,
		`{"kind":"paused","gap_count":1,"paused_ms":1,"started_at":"x"}`,
		`{"kind":"paused","gap_count":-1,"paused_ms":1}`,
		`{"kind":"paused","gap_count":1.5,"paused_ms":1}`,
		`{"kind":1}`,
		`[]`,
		`"restarted"`,
	} {
		var got QualityDiagnosisControllerGap
		if err := json.Unmarshal([]byte(raw), &got); err == nil {
			t.Errorf("%s accepted as %+v", raw, got)
		}
	}
	var diagnosis QualityDiagnosis
	if err := json.Unmarshal([]byte(`{"controller_gap":{"kind":"restarted","gap_count":0}}`), &diagnosis); err == nil {
		t.Fatal("diagnosis with an explicit zero count accepted")
	}
	// An explicit null gap is absent, as the browser reads it too.
	diagnosis = QualityDiagnosis{ControllerGap: &QualityDiagnosisControllerGap{Kind: "restarted"}}
	if err := json.Unmarshal([]byte(`{"controller_gap":null}`), &diagnosis); err != nil || diagnosis.ControllerGap != nil {
		t.Fatalf("explicit null gap: %+v %v", diagnosis.ControllerGap, err)
	}
}
