package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/domain"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// retentionHandler has an enrolled network and one standard identity claim
// observed 20 days ago, which a 7- or 14-day setting would expire now.
func retentionHandler(t *testing.T) (*controllerAPIHandler, *storage.Store) {
	t.Helper()
	h, s, _ := resolverHandler(t)
	ctx := context.Background()
	scopes, err := s.ListActiveDeviceWatchScopes(ctx)
	if err != nil || len(scopes) != 1 {
		t.Fatal("enrolled scope", err)
	}
	if err := s.CreateSensor(ctx, domain.Sensor{ID: "sensor.retention", ScopeID: scopes[0].ID, Kind: "fixture", Ownership: "builtin",
		RegisteredAt: time.Now().Add(-30 * 24 * time.Hour).UTC(), Metadata: json.RawMessage(`{"fixture":true}`)}); err != nil {
		t.Fatal(err)
	}
	confidence := 0.9
	if err := s.InsertIdentityClaim(ctx, domain.IdentityClaim{ID: "claim.retention.old", ScopeID: scopes[0].ID, Kind: domain.ClaimMAC, Value: "02:00:00:00:00:81",
		ObservedAt: time.Now().Add(-20 * 24 * time.Hour).Round(0).UTC(), Confidence: &confidence, SourceSensorID: "sensor.retention",
		Retention: domain.RetentionStandard}); err != nil {
		t.Fatal(err)
	}
	h.retentionSettings = s
	return h, s
}

func retentionCode(t *testing.T, err error) string {
	t.Helper()
	var public localapi.PublicError
	if !errors.As(err, &public) {
		t.Fatalf("not a public error: %v", err)
	}
	return public.Code
}

func TestRetentionSettingsShowPresetsFixedClassesAndApplyState(t *testing.T) {
	h, _ := retentionHandler(t)
	view, err := h.StorageRetention(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if view.SchemaVersion != 1 || view.StandardSeconds != 30*86400 || view.Saved || view.DefaultDays != 30 || view.ChangedAt != nil ||
		jsonString(t, view.PresetDays) != "[7,14,30,60,90]" ||
		view.Apply.State != "idle" || len(view.Fixed) != 3 {
		t.Fatalf("settings = %+v", view)
	}
	for i, want := range []api.StorageRetention{{Class: "ephemeral", DurationSeconds: 86400}, {Class: "short", DurationSeconds: 7 * 86400}, {Class: "audit", DurationSeconds: 180 * 86400}} {
		if view.Fixed[i] != want {
			t.Fatalf("fixed[%d] = %+v", i, view.Fixed[i])
		}
	}
	if _, err := (&controllerAPIHandler{}).StorageRetention(context.Background()); retentionCode(t, err) != localapi.RetentionUnavailable {
		t.Fatal("no store", err)
	}
}

func jsonString(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestRetentionPreviewThenApplyUsesTheReviewOnce(t *testing.T) {
	h, s := retentionHandler(t)
	ctx := context.Background()
	preview, err := h.StorageRetentionPreview(ctx, api.StorageRetentionPreviewParams{StandardDays: 7})
	if err != nil {
		t.Fatal(err)
	}
	if preview.Direction != api.RetentionShorter || preview.CurrentSeconds != 30*86400 || preview.TargetDays != 7 || preview.Expiring == nil ||
		preview.Expiring.IdentityClaims != 1 || preview.Database != nil || preview.ReplacesApplying || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(preview.ReviewID) ||
		preview.ExpiresAt == nil || preview.ExpiresAt.Sub(time.Now()) > retentionReviewLifetime {
		t.Fatalf("preview = %+v", preview)
	}
	if got, _ := s.RetentionSettings(ctx); got.Standard != storage.DefaultStandardRetention {
		t.Fatal("preview changed the setting")
	}
	result, err := h.StorageRetentionApply(ctx, api.StorageRetentionApplyParams{ReviewID: preview.ReviewID})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != api.RetentionApplyChanged || result.PreviousSeconds != 30*86400 || result.StandardSeconds != 7*86400 || !result.Shortened ||
		!result.Clamping || result.Replaced || result.Settings.StandardSeconds != 7*86400 || !result.Settings.Saved || result.Settings.Apply.State != "applying" {
		t.Fatalf("result = %+v", result)
	}
	if _, err := h.StorageRetentionApply(ctx, api.StorageRetentionApplyParams{ReviewID: preview.ReviewID}); retentionCode(t, err) != localapi.RetentionReviewExpired {
		t.Fatal("review reused", err)
	}
	// A preview while the clamp is still being applied says the new change
	// replaces it.
	longer, err := h.StorageRetentionPreview(ctx, api.StorageRetentionPreviewParams{StandardDays: 60})
	if err != nil || longer.Direction != api.RetentionLonger || !longer.ReplacesApplying || longer.Database == nil || longer.Database.MaxBytes <= 0 ||
		longer.Database.UsedBytes <= 0 || longer.Database.QuotaState != "current" || longer.Expiring != nil || longer.ReviewID == "" {
		t.Fatalf("longer preview = %+v, %v", longer, err)
	}
	// The duration in force has nothing to confirm.
	same, err := h.StorageRetentionPreview(ctx, api.StorageRetentionPreviewParams{StandardDays: 7})
	if err != nil || same.Direction != api.RetentionSame || same.ReviewID != "" || same.ExpiresAt != nil {
		t.Fatalf("same preview = %+v, %v", same, err)
	}
	for _, days := range []int{0, 1, 6, 8, 31, 365, 3650} {
		if _, err := h.StorageRetentionPreview(ctx, api.StorageRetentionPreviewParams{StandardDays: days}); retentionCode(t, err) != localapi.RetentionInvalidDuration {
			t.Fatal("duration", days, err)
		}
	}
}

func TestRetentionReviewExpires(t *testing.T) {
	h, s := retentionHandler(t)
	ctx := context.Background()
	elapsed := time.Hour
	h.retentionReviews.elapsed = func() (time.Duration, bool) { return elapsed, true }
	preview, err := h.StorageRetentionPreview(ctx, api.StorageRetentionPreviewParams{StandardDays: 14})
	if err != nil {
		t.Fatal(err)
	}
	elapsed += retentionReviewLifetime
	if _, err := h.StorageRetentionApply(ctx, api.StorageRetentionApplyParams{ReviewID: preview.ReviewID}); retentionCode(t, err) != localapi.RetentionReviewExpired {
		t.Fatal("expired review accepted", err)
	}
	// An expired review is consumed too, and an unknown one is refused alike.
	elapsed -= time.Minute
	for _, id := range []string{preview.ReviewID, strings.Repeat("0", 64), "not-hex"} {
		if _, err := h.StorageRetentionApply(ctx, api.StorageRetentionApplyParams{ReviewID: id}); retentionCode(t, err) != localapi.RetentionReviewExpired {
			t.Fatal("review", id, err)
		}
	}
	// An unavailable clock fails closed.
	fresh, err := h.StorageRetentionPreview(ctx, api.StorageRetentionPreviewParams{StandardDays: 14})
	if err != nil {
		t.Fatal(err)
	}
	h.retentionReviews.elapsed = func() (time.Duration, bool) { return 0, false }
	if _, err := h.StorageRetentionApply(ctx, api.StorageRetentionApplyParams{ReviewID: fresh.ReviewID}); retentionCode(t, err) != localapi.RetentionReviewExpired {
		t.Fatal("review accepted without a clock", err)
	}
	if _, err := h.StorageRetentionPreview(ctx, api.StorageRetentionPreviewParams{StandardDays: 14}); err == nil {
		t.Fatal("review issued without a clock")
	}
	// Only the most recent reviews are kept.
	h.retentionReviews.elapsed = func() (time.Duration, bool) { return elapsed, true }
	first, err := h.StorageRetentionPreview(ctx, api.StorageRetentionPreviewParams{StandardDays: 14})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxRetentionReviews; i++ {
		if _, err := h.StorageRetentionPreview(ctx, api.StorageRetentionPreviewParams{StandardDays: 14}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.StorageRetentionApply(ctx, api.StorageRetentionApplyParams{ReviewID: first.ReviewID}); retentionCode(t, err) != localapi.RetentionReviewExpired {
		t.Fatal("superseded review accepted", err)
	}
	if got, _ := s.RetentionSettings(ctx); got.Saved {
		t.Fatal("an expired review changed the setting")
	}
}

func TestRetentionReviewIsBoundToTheSettingAndApplyState(t *testing.T) {
	h, s := retentionHandler(t)
	ctx := context.Background()
	preview := func(days int) string {
		t.Helper()
		p, err := h.StorageRetentionPreview(ctx, api.StorageRetentionPreviewParams{StandardDays: days})
		if err != nil || p.ReviewID == "" {
			t.Fatal(p, err)
		}
		return p.ReviewID
	}
	apply := func(id string) error {
		_, err := h.StorageRetentionApply(ctx, api.StorageRetentionApplyParams{ReviewID: id})
		return err
	}
	// Another change between preview and apply.
	stale, other := preview(14), preview(60)
	if err := apply(other); err != nil {
		t.Fatal(err)
	}
	if err := apply(stale); retentionCode(t, err) != localapi.RetentionReviewChanged {
		t.Fatal("stale review accepted", err)
	}
	if got, _ := s.RetentionSettings(ctx); got.Standard != 60*24*time.Hour {
		t.Fatal("setting", got.Standard)
	}
	// A shortening starts an apply; finishing it changes the apply state the
	// preview showed ("replaces a change being applied").
	if err := apply(preview(7)); err != nil {
		t.Fatal(err)
	}
	replacing := preview(14)
	finish := func() {
		t.Helper()
		for i := 0; ; i++ {
			step, err := s.RunRetentionApplyStep(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if step.Done || !step.Applying {
				return
			}
			if i > 100 {
				t.Fatal("apply did not finish")
			}
		}
	}
	finish()
	if err := apply(replacing); retentionCode(t, err) != localapi.RetentionReviewChanged {
		t.Fatal("review accepted after the apply finished", err)
	}
	if got, _ := s.RetentionSettings(ctx); got.Standard != 7*24*time.Hour || got.Applying {
		t.Fatalf("setting = %+v", got)
	}
	// Changing back to a duration that matches the preview still differs in
	// when the setting changed.
	back := preview(30)
	if err := apply(preview(14)); err != nil {
		t.Fatal(err)
	}
	if err := apply(preview(7)); err != nil {
		t.Fatal(err)
	}
	finish()
	if err := apply(back); retentionCode(t, err) != localapi.RetentionReviewChanged {
		t.Fatal("review accepted after a change and back", err)
	}
}

// stuckRetentionStore reports the apply as stuck when told to, as storage does
// after a failed clamp step.
type stuckRetentionStore struct {
	*storage.Store
	stuck atomic.Bool
}

func (s *stuckRetentionStore) RetentionSettings(ctx context.Context) (storage.RetentionSettings, error) {
	settings, err := s.Store.RetentionSettings(ctx)
	if err == nil && settings.Applying && s.stuck.Load() {
		settings.Stuck = true
	}
	return settings, err
}

func TestRetentionReviewIsBoundToWhetherTheApplyIsStuck(t *testing.T) {
	h, s := retentionHandler(t)
	ctx := context.Background()
	wrapped := &stuckRetentionStore{Store: s}
	h.retentionSettings = wrapped
	if _, err := h.StorageRetentionApply(ctx, api.StorageRetentionApplyParams{ReviewID: mustNativeRetentionReview(t, h, 7)}); err != nil {
		t.Fatal(err)
	}
	// Previewed while applying; stuck by the time it is confirmed.
	id := mustNativeRetentionReview(t, h, 14)
	wrapped.stuck.Store(true)
	if _, err := h.StorageRetentionApply(ctx, api.StorageRetentionApplyParams{ReviewID: id}); retentionCode(t, err) != localapi.RetentionReviewChanged {
		t.Fatal("review accepted after the apply became stuck", err)
	}
	// Previewed while stuck; a retry moved it on before it was confirmed.
	id = mustNativeRetentionReview(t, h, 14)
	wrapped.stuck.Store(false)
	if _, err := h.StorageRetentionApply(ctx, api.StorageRetentionApplyParams{ReviewID: id}); retentionCode(t, err) != localapi.RetentionReviewChanged {
		t.Fatal("review accepted after the stuck apply moved on", err)
	}
	// Previewed and confirmed while stuck: the review holds.
	wrapped.stuck.Store(true)
	result, err := h.StorageRetentionApply(ctx, api.StorageRetentionApplyParams{ReviewID: mustNativeRetentionReview(t, h, 14)})
	if err != nil || !result.Replaced || result.StandardSeconds != 14*86400 {
		t.Fatalf("stuck review = %+v, %v", result, err)
	}
}

func TestRetentionParallelAppliesWithOneReviewApplyOnce(t *testing.T) {
	h, s := retentionHandler(t)
	ctx := context.Background()
	id := mustNativeRetentionReview(t, h, 14)
	const callers = 16
	var wins, expired atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := h.StorageRetentionApply(ctx, api.StorageRetentionApplyParams{ReviewID: id})
			var public localapi.PublicError
			switch {
			case err == nil:
				wins.Add(1)
			case errors.As(err, &public) && public.Code == localapi.RetentionReviewExpired:
				expired.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 || expired.Load() != callers-1 {
		t.Fatalf("%d applied, %d refused as used", wins.Load(), expired.Load())
	}
	got, err := s.RetentionSettings(ctx)
	if err != nil || got.Standard != 14*24*time.Hour {
		t.Fatalf("setting = %+v, %v", got, err)
	}
}

func TestRetentionApplyFailuresChangeNothing(t *testing.T) {
	h, s := retentionHandler(t)
	ctx := context.Background()
	p, err := h.StorageRetentionPreview(ctx, api.StorageRetentionPreviewParams{StandardDays: 14})
	if err != nil {
		t.Fatal(err)
	}
	h.retentionSettings = nil
	if _, err := h.StorageRetentionApply(ctx, api.StorageRetentionApplyParams{ReviewID: p.ReviewID}); retentionCode(t, err) != localapi.RetentionUnavailable {
		t.Fatal("apply without storage", err)
	}
	if _, err := h.StorageRetentionPreview(ctx, api.StorageRetentionPreviewParams{StandardDays: 14}); retentionCode(t, err) != localapi.RetentionUnavailable {
		t.Fatal("preview without storage", err)
	}
	h.retentionSettings = s
	if got, _ := s.RetentionSettings(ctx); got.Saved {
		t.Fatal("setting changed")
	}
}

// The CLI against a controller serving the real handler and storage.

func retentionCLIServer(t *testing.T) (*controllerAPIHandler, *storage.Store, string) {
	t.Helper()
	h, s := retentionHandler(t)
	return h, s, startRestoreServer(t, h)
}

func useRetentionTerminal(t *testing.T, line string) *restorePromptTerminal {
	t.Helper()
	original := openRetentionTerminal
	t.Cleanup(func() { openRetentionTerminal = original })
	terminal := &restorePromptTerminal{line: line}
	openRetentionTerminal = func(_, _ *os.File) (gatewayCheckTerminal, error) { return terminal, nil }
	return terminal
}

func TestRetentionCLIShowsTheSetting(t *testing.T) {
	_, _, dir := retentionCLIServer(t)
	out, read := outputFile(t)
	if err := run(context.Background(), []string{"storage", "retention", "--state-dir", dir}, out, out); err != nil {
		t.Fatal(err)
	}
	text := read()
	for _, want := range []string{"standard: 30 days (the default; never changed)", "standard presets: 7, 14, 30, 60 or 90 days (default 30)",
		"change in progress: none", "ephemeral: 24 hours. It is already the shortest class", "router neighbor and DNS query views",
		"short: 7 days. Coverage reads the newest Device Watch sample", "audit: 180 days. It records approvals, revocations and identity corrections",
		"Shortening the standard duration applies to records already stored. Lengthening it applies only to records written afterwards.",
		retentionClampedNote, "cozysoc storage retention set standard DAYS"} {
		if !strings.Contains(text, want) {
			t.Errorf("settings lack %q:\n%s", want, text)
		}
	}
}

func TestRetentionCLIPreviewsWithoutChanging(t *testing.T) {
	_, s, dir := retentionCLIServer(t)
	ctx := context.Background()
	out, read := outputFile(t)
	if err := run(ctx, []string{"storage", "retention", "set", "--state-dir", dir, "standard", "7"}, out, out); err != nil {
		t.Fatal(err)
	}
	text := read()
	for _, want := range []string{"retention change preview (nothing has been changed)", "standard: 30 days -> 7 days (shorter)",
		"A shorter duration applies to records already stored", "its own time plus 7 days", "other identity claims: 1", retentionClampedNote,
		retentionFixedNote, "Nothing was changed. To apply this change, run the command again with --apply"} {
		if !strings.Contains(text, want) {
			t.Errorf("preview lacks %q:\n%s", want, text)
		}
	}
	if regexp.MustCompile(`[0-9a-f]{64}`).MatchString(text) {
		t.Errorf("preview shows the review ID:\n%s", text)
	}
	longerOut, readLonger := outputFile(t)
	if err := run(ctx, []string{"storage", "retention", "set", "--state-dir", dir, "standard", "90"}, longerOut, longerOut); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"30 days -> 90 days (longer)", "applies only to records written from now on", "never given a later expiry",
		"Longer retention uses more of the database", "MiB used of the 1024.0 MiB limit (within quota)"} {
		if !strings.Contains(readLonger(), want) {
			t.Errorf("longer preview lacks %q:\n%s", want, readLonger())
		}
	}
	sameOut, readSame := outputFile(t)
	if err := run(ctx, []string{"storage", "retention", "set", "--state-dir", dir, "standard", "30"}, sameOut, sameOut); err != nil || !strings.Contains(readSame(), "already 30 days. Nothing to change") {
		t.Fatal(readSame(), err)
	}
	if got, _ := s.RetentionSettings(ctx); got.Saved {
		t.Fatal("preview changed the setting")
	}
	// A duration that is not a preset is refused by the controller.
	if err := run(ctx, []string{"storage", "retention", "set", "--state-dir", dir, "standard", "10"}, out, out); err == nil || !strings.Contains(err.Error(), "invalid_duration") {
		t.Fatal("non-preset", err)
	}
}

func TestRetentionCLIRequiresTypedConfirmation(t *testing.T) {
	_, s, dir := retentionCLIServer(t)
	ctx := context.Background()
	out, _ := outputFile(t)
	for _, line := range []string{"", "yes", "14 days", "7", " 14", "fourteen"} {
		terminal := useRetentionTerminal(t, line+"\n")
		if err := run(ctx, []string{"storage", "retention", "set", "--state-dir", dir, "--apply", "standard", "14"}, out, out); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
			t.Fatalf("confirmation %q accepted: %v", line, err)
		}
		shown := strings.Join(terminal.writes, "")
		if terminal.reads != 1 || !strings.Contains(shown, "30 days -> 14 days (shorter)") || !strings.Contains(shown, `Type the number of days, "14"`) ||
			!strings.Contains(shown, retentionClampedNote) {
			t.Fatalf("terminal did not show the preview and prompt: %q", terminal.writes)
		}
	}
	if got, _ := s.RetentionSettings(ctx); got.Saved {
		t.Fatal("a cancelled apply changed the setting")
	}

	useRetentionTerminal(t, "14\n")
	applyOut, readApply := outputFile(t)
	if err := run(ctx, []string{"storage", "retention", "set", "--apply", "--state-dir", dir, "standard", "14"}, applyOut, applyOut); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Standard retention is now 14 days (was 30 days)", "being clamped to it in bounded steps",
		"change in progress: stored records are being brought within the setting", "cozysoc storage retention"} {
		if !strings.Contains(readApply(), want) {
			t.Errorf("apply output lacks %q:\n%s", want, readApply())
		}
	}
	if got, _ := s.RetentionSettings(ctx); got.Standard != 14*24*time.Hour || !got.Applying {
		t.Fatalf("setting = %+v", got)
	}
	// Applying the duration in force is refused before any prompt.
	terminal := useRetentionTerminal(t, "14\n")
	if err := run(ctx, []string{"storage", "retention", "set", "--apply", "--state-dir", dir, "standard", "14"}, out, out); err == nil ||
		!strings.Contains(err.Error(), "nothing was changed") || terminal.reads != 0 {
		t.Fatal("same apply", err, terminal.reads)
	}
	showOut, readShow := outputFile(t)
	if err := run(ctx, []string{"storage", "retention", "--state-dir", dir}, showOut, showOut); err != nil ||
		!regexp.MustCompile(`standard: 14 days \(set \S+; previously 30 days\)`).MatchString(readShow()) {
		t.Fatal(readShow(), err)
	}
}

// A lengthening that replaces a shortening still being applied restarts the
// clamp at the longer target, so the preview says stored records it has not
// reached are still shortened.
func TestRetentionCLILengtheningThatReplacesAnApplySaysStoredRecordsAreShortened(t *testing.T) {
	h, _, dir := retentionCLIServer(t)
	ctx := context.Background()
	if _, err := h.StorageRetentionApply(ctx, api.StorageRetentionApplyParams{ReviewID: mustNativeRetentionReview(t, h, 7)}); err != nil {
		t.Fatal(err)
	}
	out, read := outputFile(t)
	if err := run(ctx, []string{"storage", "retention", "set", "--state-dir", dir, "standard", "60"}, out, out); err != nil {
		t.Fatal(err)
	}
	text := read()
	for _, want := range []string{"7 days -> 60 days (longer)", "this change replaces it: stored standard records it has not reached yet will expire at the earlier of their current expiry and their own time plus 60 days",
		"still shortened, to the new duration", retentionClampedNote} {
		if !strings.Contains(text, want) {
			t.Errorf("preview lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "applies only to records written from now on") {
		t.Errorf("preview says only new records are affected:\n%s", text)
	}
	useRetentionTerminal(t, "60\n")
	applyOut, readApply := outputFile(t)
	if err := run(ctx, []string{"storage", "retention", "set", "--apply", "--state-dir", dir, "standard", "60"}, applyOut, applyOut); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Standard retention is now 60 days (was 7 days)", "stored standard records not yet reached are being brought within the new duration",
		"It replaced a change that was still being applied", "change in progress: stored records are being brought within the setting"} {
		if !strings.Contains(readApply(), want) {
			t.Errorf("apply output lacks %q:\n%s", want, readApply())
		}
	}
}

func TestRetentionCLIRefusesWithoutATerminal(t *testing.T) {
	out, _ := outputFile(t)
	// No controller runs in this state directory: the refusal comes before
	// any connection attempt.
	if err := run(context.Background(), []string{"storage", "retention", "set", "--state-dir", t.TempDir(), "--apply", "standard", "14"}, out, out); !errors.Is(err, errRetentionTerminal) {
		t.Fatal("apply without a terminal", err)
	}
	_, s, dir := retentionCLIServer(t)
	if err := run(context.Background(), []string{"storage", "retention", "set", "--state-dir", dir, "--apply", "standard", "14"}, out, out); !errors.Is(err, errRetentionTerminal) {
		t.Fatal("apply without a terminal", err)
	}
	if got, _ := s.RetentionSettings(context.Background()); got.Saved {
		t.Fatal("refused apply changed the setting")
	}
	for _, args := range [][]string{
		{"storage"}, {"storage", "usage"}, {"storage", "retention", "extra"}, {"storage", "retention", "set"}, {"storage", "retention", "set", "standard"},
		{"storage", "retention", "set", "standard", "14d"}, {"storage", "retention", "set", "standard", "014"}, {"storage", "retention", "set", "standard", "-7"},
		{"storage", "retention", "set", "standard", "14", "extra"}, {"storage", "retention", "set", "--yes", "standard", "14"},
		{"storage", "retention", "set", "nonsense", "14"},
	} {
		if err := run(context.Background(), args, out, out); err == nil {
			t.Fatal("accepted", args)
		}
	}
	for _, class := range []string{"ephemeral", "short", "audit"} {
		err := run(context.Background(), []string{"storage", "retention", "set", "--state-dir", dir, class, "14"}, out, out)
		if err == nil || !strings.Contains(err.Error(), class+" retention is fixed in this version: "+retentionFixedReasons[class]) {
			t.Fatal(class, err)
		}
	}
}

// After the typed confirmation, a lost or unreadable answer leaves the outcome
// unknown; only a controller error code means nothing was changed.
func TestRetentionCLIUnknownOutcome(t *testing.T) {
	ctx := context.Background()
	out, _ := outputFile(t)
	originalCall := callRetentionSettings
	t.Cleanup(func() { callRetentionSettings = originalCall })
	// apply confirms a change on a fresh controller whose answer to
	// storage.retention-apply is replaced after the real call.
	apply := func(after func(json.RawMessage, error) (json.RawMessage, error)) (storage.RetentionSettings, error) {
		_, s, dir := retentionCLIServer(t)
		useRetentionTerminal(t, "60\n")
		callRetentionSettings = func(ctx context.Context, client *localapi.Client, method string, params any) (json.RawMessage, error) {
			raw, err := client.CallRetentionSettings(ctx, method, params)
			if method != api.MethodStorageRetentionApply {
				return raw, err
			}
			return after(raw, err)
		}
		err := run(ctx, []string{"storage", "retention", "set", "--state-dir", dir, "--apply", "standard", "60"}, out, out)
		settings, readErr := s.RetentionSettings(ctx)
		if readErr != nil {
			t.Fatal(readErr)
		}
		return settings, err
	}

	// A controller error code is decided before the commit.
	_, err := apply(func(json.RawMessage, error) (json.RawMessage, error) {
		return nil, &localapi.ResponseError{Code: localapi.RetentionReviewChanged, Message: "changed"}
	})
	if err == nil || !strings.Contains(err.Error(), "nothing was changed") || errors.Is(err, errRetentionApplyOutcomeUnknown) {
		t.Fatal("error code", err)
	}
	for name, lost := range map[string]func(json.RawMessage, error) (json.RawMessage, error){
		"connection dropped": func(json.RawMessage, error) (json.RawMessage, error) { return nil, io.ErrUnexpectedEOF },
		"timeout":            func(json.RawMessage, error) (json.RawMessage, error) { return nil, context.DeadlineExceeded },
		"unreadable result": func(json.RawMessage, error) (json.RawMessage, error) {
			return json.RawMessage(`{"schema_version":1}`), nil
		},
		"encoding failure": func(json.RawMessage, error) (json.RawMessage, error) {
			return nil, &localapi.ResponseError{Code: "internal_error", Message: "unable to encode response"}
		},
	} {
		settings, err := apply(lost)
		if !errors.Is(err, errRetentionApplyOutcomeUnknown) || !strings.Contains(err.Error(), "cozysoc storage retention") || strings.Contains(err.Error(), "nothing was changed") {
			t.Fatal(name, err)
		}
		// Each answer was lost after the change committed.
		if settings.Standard != 60*24*time.Hour {
			t.Fatalf("%s: setting = %+v", name, settings)
		}
	}
}

// Every value from the controller that reaches the terminal as text is
// escaped.
func TestFormatRetentionEscapesControllerValues(t *testing.T) {
	next := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	text := formatRetentionSettings(api.RetentionSettingsView{SchemaVersion: 1, StandardSeconds: 7 * 86400, Saved: true, DefaultDays: 30, PresetDays: []int{7, 30},
		Fixed: []api.StorageRetention{{Class: "short\x1b[2J", DurationSeconds: 7 * 86400}},
		Apply: api.StorageRetentionApply{State: "stuck", Phase: "batches\x1b]0;x\a", ErrorClass: "work-budget\r\n", Attempts: 2, NextAttemptAt: &next}})
	if strings.ContainsAny(text, "\x1b\a\r") {
		t.Fatalf("control characters reached the terminal: %q", text)
	}
	for _, want := range []string{"stopped, not complete", "2 failed attempts, next retry at 2026-12-04T10:00:00Z", "standard presets: 7 or 30 days"} {
		if !strings.Contains(text, want) {
			t.Errorf("settings lack %q:\n%s", want, text)
		}
	}
	if got := formatRetentionApplyState(api.StorageRetentionApply{State: "made-up\x1b"}); strings.Contains(got, "\x1b") {
		t.Fatalf("state %q", got)
	}
	if got := quotaStateText("weird\x1b"); strings.Contains(got, "\x1b") {
		t.Fatalf("quota %q", got)
	}
	for seconds, want := range map[int64]string{86400: "24 hours", 2 * 86400: "2 days", 7 * 86400: "7 days", 3600: "1 hour", 7200: "2 hours", 90: "1m30s"} {
		if got := formatRetentionSeconds(seconds); got != want {
			t.Errorf("%d = %q, want %q", seconds, got, want)
		}
	}
}
