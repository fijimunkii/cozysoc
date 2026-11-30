package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/core"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
)

// webControllerPauses tells the browser about gaps in the controller's health
// ticks. It carries no health state: a responding controller is not evidence
// of coverage, and an empty record is not evidence of continuous observation,
// before RecordedSince or after it.
type webControllerPauses struct {
	RecordedSince time.Time `json:"recorded_since"`
	// GapCount counts every gap since RecordedSince, grouped or not.
	GapCount  uint64              `json:"gap_count"`
	LastPause *webControllerPause `json:"last_pause,omitempty"`
}

// webControllerPause is the controller's latest pause: its most recent gap
// grouped with the gaps shortly before it. A health tick was recorded between
// each two grouped gaps. PausedMS is the time inside the gaps; two gaps can be
// back to back, with one tick between them, so it is not necessarily shorter
// than the span from StartedAt to EndedAt.
type webControllerPause struct {
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
	GapCount  uint64    `json:"gap_count"`
	PausedMS  int64     `json:"paused_ms"`
	Truncated bool      `json:"truncated,omitempty"`
}

const (
	// maxWebPauseCount keeps a count exact in a browser number.
	maxWebPauseCount = 1<<53 - 1
	// maxControllerHealthFrameBytes bounds the whole native response frame,
	// envelope included, as it is read from the socket and before any of it is
	// decoded. A health answer with nanosecond times is under 500 bytes.
	maxControllerHealthFrameBytes = 4096
)

// What the controller guarantees about any pause it reports. These restate
// constants of internal/controller/core (controller.go) and of this command.
// A controller built with different values would have its valid pauses
// rejected here, as a failed read, until both processes are the same build.
const (
	// A gap is recorded when more than gapMultiplier (3, unexported in core)
	// tick intervals passed between two health ticks. serve constructs the
	// controller with defaultTickInterval. Every gap is longer than this.
	controllerGapThreshold = 3 * defaultTickInterval
	// pauseJoinWindow (unexported in core): gaps are grouped into one pause
	// while no more than this much running separates two neighbours.
	controllerPauseJoinWindow = 5 * time.Minute
	// The controller keeps this many gaps, so it cannot group more, and it
	// marks a pause truncated only when the pause is all of them and older
	// gaps were dropped.
	controllerKeptGaps = core.MaxKeptGaps
)

var errWebControllerPauses = errors.New("controller pause record is unavailable")

func configureWebControllerPauses(h *webHandler, dir string) {
	h.loadControllerHealth = func(ctx context.Context) (api.Health, error) {
		// Not Call: that decodes the response as it streams and has no size
		// limit, so a faulty peer could make this process buffer a large one.
		raw, err := localapi.NewClient(dir).CallBounded(ctx, api.MethodHealth, maxControllerHealthFrameBytes)
		if err != nil {
			return api.Health{}, err
		}
		return decodeControllerHealth(raw)
	}
}

// decodeControllerHealth reads the native health answer as untrusted input.
// encoding/json matches field names without regard to case and lets a repeated
// key replace an earlier value, so the answer is read key by key instead: only
// the exact names this build knows, each at most once, none null. A zero value
// must not stand in for a field the controller did not send, since a missing
// gap_count would otherwise read as "no pauses".
//
// The size check repeats the frame bound for a caller that did not read the
// answer through CallBounded.
func decodeControllerHealth(raw json.RawMessage) (api.Health, error) {
	invalid := func() (api.Health, error) { return api.Health{}, errWebControllerPauses }
	if len(raw) > maxControllerHealthFrameBytes {
		return invalid()
	}
	fields, err := localapi.ExactObject(raw, []string{"state", "gap_count"}, []string{"last_tick_at", "last_gap_at", "last_pause", "recorded_since"})
	if err != nil {
		return invalid()
	}
	var health api.Health
	if json.Unmarshal(fields["state"], &health.State) != nil || json.Unmarshal(fields["gap_count"], &health.GapCount) != nil {
		return invalid()
	}
	if health.State != "ok" && health.State != "degraded" {
		return invalid()
	}
	if value, ok := fields["last_tick_at"]; ok {
		if !decodeControllerHealthTime(value, &health.LastTickAt) {
			return invalid()
		}
	}
	for name, target := range map[string]**time.Time{"last_gap_at": &health.LastGapAt, "recorded_since": &health.RecordedSince} {
		if value, ok := fields[name]; ok {
			var at time.Time
			if !decodeControllerHealthTime(value, &at) {
				return invalid()
			}
			*target = &at
		}
	}
	if value, ok := fields["last_pause"]; ok {
		pause, err := localapi.ExactObject(value, []string{"started_at", "ended_at", "gap_count", "paused_ms"}, []string{"truncated"})
		if err != nil {
			return invalid()
		}
		var out api.HealthPause
		if !decodeControllerHealthTime(pause["started_at"], &out.StartedAt) || !decodeControllerHealthTime(pause["ended_at"], &out.EndedAt) ||
			json.Unmarshal(pause["gap_count"], &out.GapCount) != nil || json.Unmarshal(pause["paused_ms"], &out.PausedMS) != nil {
			return invalid()
		}
		if value, ok := pause["truncated"]; ok && json.Unmarshal(value, &out.Truncated) != nil {
			return invalid()
		}
		health.LastPause = &out
	}
	return health, nil
}

// decodeControllerHealthTime accepts only a time the web projections can carry:
// non-zero and inside the range of a Unix nanosecond count, roughly the years
// 1678 to 2262. The controller labels times from the host's wall clock and can
// emit one outside that range, for example with the clock set to the year
// 2300. That answer is rejected here and the route answers 503: the pause
// state is then unknown to the browser. It is never read as "no pause".
func decodeControllerHealthTime(raw json.RawMessage, out *time.Time) bool {
	return json.Unmarshal(raw, out) == nil && webHistoryTime(*out)
}

// projectWebControllerPauses publishes only the record start, the gap count
// and the latest pause. Every time in one health answer comes from the same
// clock sample, so an answer whose values contradict each other, or that the
// controller could not have produced, is malformed and is rejected instead of
// being shown as a pause or as no pause.
//
// A health read is a tick: the controller records the read like a tick, so a
// read taken just after the computer wakes already counts the gap that covers
// the sleep. After such a read the answer is degraded only when the
// controller could not read or pair its clocks, and then it omits every time
// and still reports gap_count. That answer does not say when the record
// started or when anything in it happened, so it is rejected: the state is
// unknown, which is not the same as no pauses. Any other answer that is not
// ok is rejected too.
func projectWebControllerPauses(v api.Health) (webControllerPauses, error) {
	invalid := func() (webControllerPauses, error) { return webControllerPauses{}, errWebControllerPauses }
	if v.State != "ok" || v.GapCount > maxWebPauseCount {
		return invalid()
	}
	if v.RecordedSince == nil || !webHistoryTime(*v.RecordedSince) || !webHistoryTime(v.LastTickAt) || v.LastTickAt.Before(*v.RecordedSince) {
		return invalid()
	}
	// Every gap and the pause lie between these two, so the controller cannot
	// report them further apart than a duration holds.
	if _, exact := exactControllerInterval(*v.RecordedSince, v.LastTickAt); !exact {
		return invalid()
	}
	out := webControllerPauses{RecordedSince: v.RecordedSince.UTC(), GapCount: v.GapCount}
	if v.GapCount == 0 {
		if v.LastGapAt != nil || v.LastPause != nil {
			return invalid()
		}
	} else {
		pause := v.LastPause
		if pause == nil || v.LastGapAt == nil || !webHistoryTime(pause.StartedAt) || !webHistoryTime(pause.EndedAt) {
			return invalid()
		}
		if !pause.StartedAt.Before(pause.EndedAt) || !pause.EndedAt.Equal(*v.LastGapAt) || pause.EndedAt.After(v.LastTickAt) ||
			pause.StartedAt.Before(*v.RecordedSince) {
			return invalid()
		}
		// A pause groups kept gaps only. It is truncated exactly when it is all
		// of the kept gaps and more gaps than that were ever recorded.
		if pause.GapCount < 1 || pause.GapCount > v.GapCount || pause.GapCount > controllerKeptGaps ||
			pause.Truncated != (pause.GapCount == controllerKeptGaps && v.GapCount > controllerKeptGaps) {
			return invalid()
		}
		// The times of one answer are labels from one clock sample, so the
		// difference between two of them is the controller's own measurement
		// to the nanosecond. paused_ms is the summed time inside the gaps
		// truncated to a millisecond, so that time is at least paused_ms and
		// less than paused_ms+1 milliseconds.
		//
		// A gap is a whole number of nanoseconds strictly over the threshold,
		// so it is at least one nanosecond more.
		const shortestGap = controllerGapThreshold + time.Nanosecond
		gaps := time.Duration(pause.GapCount)
		span, exact := exactControllerInterval(pause.StartedAt, pause.EndedAt)
		if !exact {
			return invalid()
		}
		// The gaps lie inside the span, so the span holds at least the
		// shortest gap for each, and the time inside them is over one
		// threshold for each and no more than the span.
		if span < gaps*shortestGap || pause.PausedMS < int64(gaps)*controllerGapThreshold.Milliseconds() || pause.PausedMS > span.Milliseconds() {
			return invalid()
		}
		// The rest of the span is the running time between grouped gaps, at
		// most the join window for each pair of neighbours. With the time
		// inside the gaps under paused_ms+1 milliseconds, the span less that
		// is strictly under the windows. For a single gap this makes paused_ms
		// the span.
		if span-time.Duration(pause.PausedMS)*time.Millisecond-time.Millisecond >= (gaps-1)*controllerPauseJoinWindow {
			return invalid()
		}
		// Gaps counted outside the pause came after the record began and
		// before the pause did, so that stretch holds at least the shortest
		// gap for each. When none was dropped, the nearest of them is a kept
		// gap that was left out of the pause, which happens only when more
		// than the join window of running separates the two. A truncated
		// pause reaches the oldest kept gap, and a dropped gap may adjoin it.
		if outside := v.GapCount - pause.GapCount; outside > 0 {
			room, exact := exactControllerInterval(*v.RecordedSince, pause.StartedAt)
			if !exact {
				return invalid()
			}
			if !pause.Truncated {
				room -= controllerPauseJoinWindow + time.Nanosecond
			}
			if room < 0 || uint64(room/shortestGap) < outside {
				return invalid()
			}
		}
		out.LastPause = &webControllerPause{
			StartedAt: pause.StartedAt.UTC(), EndedAt: pause.EndedAt.UTC(),
			GapCount: pause.GapCount, PausedMS: pause.PausedMS, Truncated: pause.Truncated,
		}
	}
	return out, nil
}

// exactControllerInterval is to minus from, or false when time.Sub could not
// represent it. Sub saturates at about 292 years, while two times the web
// projections accept can be up to about 584 years apart. The controller labels
// times by adding Elapsed-clock differences, which are durations, so it cannot
// report two times further apart than a duration holds.
func exactControllerInterval(from, to time.Time) (time.Duration, bool) {
	d := to.Sub(from)
	return d, from.Add(d).Equal(to)
}

func (h *webHandler) handleControllerPauses(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.authenticated(r) {
		writeWebError(w, http.StatusUnauthorized, "web_session_required", "open the authenticated local Cozy SOC web URL")
		return
	}
	if !validateParameterlessWebRead(w, r, "controller pauses") {
		return
	}
	unavailable := func() {
		writeWebError(w, http.StatusServiceUnavailable, "controller_unavailable", "controller pause record is unavailable")
	}
	if h.loadControllerHealth == nil {
		unavailable()
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), webRequestTimeout)
	defer cancel()
	health, err := h.loadControllerHealth(ctx)
	if err != nil || ctx.Err() != nil {
		unavailable()
		return
	}
	out, err := projectWebControllerPauses(health)
	if err != nil {
		unavailable()
		return
	}
	writeWebJSON(w, http.StatusOK, out)
}
