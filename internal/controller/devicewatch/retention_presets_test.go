package devicewatch

import (
	"testing"

	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// ADR 0011: no standard retention preset may be shorter than the identity
// continuity horizon, which reads standard-class claims. A longer horizon
// must raise the minimum preset first.
func TestStandardRetentionPresetsCoverIdentityContinuity(t *testing.T) {
	presets := storage.RetentionStandardPresets()
	if len(presets) == 0 {
		t.Fatal("no presets")
	}
	for _, preset := range presets {
		if preset < macContinuityHorizon {
			t.Fatalf("preset %s is shorter than the %s identity continuity horizon", preset, macContinuityHorizon)
		}
	}
}
