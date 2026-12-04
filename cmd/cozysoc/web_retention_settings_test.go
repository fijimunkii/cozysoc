package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
)

const testRetentionNativeID = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

func nativeRetentionView(standardDays int) api.RetentionSettingsView {
	return api.RetentionSettingsView{SchemaVersion: 1, StandardSeconds: int64(standardDays) * 86400, Saved: standardDays != 30, DefaultDays: 30,
		PresetDays: []int{7, 14, 30, 60, 90}, Fixed: []api.StorageRetention{{Class: "ephemeral", DurationSeconds: 86400},
			{Class: "short", DurationSeconds: 7 * 86400}, {Class: "audit", DurationSeconds: 180 * 86400}},
		Apply: api.StorageRetentionApply{State: "idle"}}
}

func nativeRetentionPreview(days int) api.RetentionPreview {
	expires := time.Now().Add(time.Minute).UTC()
	p := api.RetentionPreview{SchemaVersion: 1, AsOf: time.Now().UTC(), CurrentSeconds: 30 * 86400, TargetDays: days, ReviewID: testRetentionNativeID, ExpiresAt: &expires}
	switch {
	case days < 30:
		p.Direction, p.Expiring = api.RetentionShorter, &api.RetentionExpiring{IdentityClaims: 3, BatchObservations: 12, BatchCountsAtLeast: true}
	case days > 30:
		p.Direction, p.Database = api.RetentionLonger, &api.RetentionDatabaseUse{UsedBytes: 10 << 20, MaxBytes: 1 << 30, QuotaState: "current"}
	default:
		p.Direction, p.ReviewID, p.ExpiresAt = api.RetentionSame, "", nil
	}
	return p
}

type retentionWebFake struct {
	view       api.RetentionSettingsView
	viewErr    error
	preview    api.RetentionPreview
	previewErr error
	previews   []int
	result     api.RetentionApplyResult
	applyErr   error
	applied    []string
}

func retentionWebHandler(t *testing.T, fake *retentionWebFake) *webHandler {
	t.Helper()
	h := newMutationTestHandler(t)
	h.loadRetentionSettings = func(context.Context) (api.RetentionSettingsView, error) { return fake.view, fake.viewErr }
	h.previewRetention = func(_ context.Context, days int) (api.RetentionPreview, error) {
		fake.previews = append(fake.previews, days)
		return fake.preview, fake.previewErr
	}
	h.applyRetention = func(_ context.Context, id string) (api.RetentionApplyResult, error) {
		fake.applied = append(fake.applied, id)
		return fake.result, fake.applyErr
	}
	return h
}

func retentionPost(t *testing.T, h *webHandler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, gatewayWebRequest("/api/storage/retention/"+path, body))
	return w
}

func retentionWebPreviewID(t *testing.T, h *webHandler, days int) string {
	t.Helper()
	w := retentionPost(t, h, "preview", `{"standard_days":`+jsonString(t, days)+`}`)
	if w.Code != http.StatusOK {
		t.Fatalf("preview %d: %s", w.Code, w.Body.String())
	}
	var preview webRetentionPreview
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	return preview.ReviewID
}

func webErrorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("error body %q: %v", w.Body.String(), err)
	}
	return body.Error
}

func TestWebRetentionRequiresSessionOriginAndCSRF(t *testing.T) {
	fake := &retentionWebFake{view: nativeRetentionView(30), preview: nativeRetentionPreview(7)}
	h := retentionWebHandler(t, fake)
	unauthenticated := httptest.NewRecorder()
	h.ServeHTTP(unauthenticated, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43821/api/storage/retention", nil))
	if unauthenticated.Code != http.StatusUnauthorized {
		t.Fatal("unauthenticated read", unauthenticated.Code)
	}
	for name, edit := range map[string]func(*http.Request){
		"no session":   func(r *http.Request) { r.Header.Del("Cookie") },
		"no csrf":      func(r *http.Request) { r.Header.Del(webCSRFHeader) },
		"wrong csrf":   func(r *http.Request) { r.Header.Set(webCSRFHeader, strings.Repeat("d", len(testCSRFToken))) },
		"cross origin": func(r *http.Request) { r.Header.Set("Origin", "https://evil.test") },
		"get":          func(r *http.Request) { r.Method = http.MethodGet },
		"form body":    func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") },
	} {
		for _, path := range []string{"preview", "apply"} {
			r := gatewayWebRequest("/api/storage/retention/"+path, `{"standard_days":7}`)
			edit(r)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code < 400 || w.Code >= 500 {
				t.Errorf("%s %s: %d", name, path, w.Code)
			}
		}
	}
	for _, body := range []string{`{}`, `{"standard_days":"7"}`, `{"standard_days":0}`, `{"standard_days":7,"class":"audit"}`, `{"standard_days":7}{}`, `[]`} {
		if w := retentionPost(t, h, "preview", body); w.Code != http.StatusBadRequest {
			t.Errorf("preview %s: %d", body, w.Code)
		}
	}
	for _, body := range []string{`{}`, `{"review_id":"short"}`, `{"review_id":"` + strings.Repeat("A", 43) + `","standard_days":7}`} {
		if w := retentionPost(t, h, "apply", body); w.Code != http.StatusBadRequest {
			t.Errorf("apply %s: %d", body, w.Code)
		}
	}
	if len(fake.previews) != 0 || len(fake.applied) != 0 {
		t.Fatal("a refused request reached the controller", fake.previews, fake.applied)
	}
}

func TestWebRetentionReadProjectsOnlyKnownValues(t *testing.T) {
	fake := &retentionWebFake{view: nativeRetentionView(14)}
	h := retentionWebHandler(t, fake)
	read := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, authenticatedRequest(http.MethodGet, "http://127.0.0.1:43821/api/storage/retention", nil))
		return w
	}
	w := read()
	var view webRetentionSettings
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &view) != nil ||
		view.StandardSeconds != 14*86400 || !view.Saved || len(view.PresetDays) != 5 || len(view.Fixed) != 3 || view.Apply.State != "idle" {
		t.Fatalf("read %d: %s", w.Code, w.Body.String())
	}
	// An apply state outside the fixed set is reported as unavailable.
	fake.view.Apply = api.StorageRetentionApply{State: "stuck", Phase: "batches", ErrorClass: "/Users/someone", NextAttemptAt: &time.Time{}}
	if w := read(); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "someone") || !strings.Contains(w.Body.String(), `"unavailable":true`) {
		t.Fatalf("stuck read: %s", w.Body.String())
	}
	for name, edit := range map[string]func(*api.RetentionSettingsView){
		"schema":         func(v *api.RetentionSettingsView) { v.SchemaVersion = 2 },
		"zero standard":  func(v *api.RetentionSettingsView) { v.StandardSeconds = 0 },
		"no presets":     func(v *api.RetentionSettingsView) { v.PresetDays = nil },
		"unsorted":       func(v *api.RetentionSettingsView) { v.PresetDays = []int{7, 30, 14, 60, 90} },
		"default absent": func(v *api.RetentionSettingsView) { v.DefaultDays = 45 },
		"fixed order":    func(v *api.RetentionSettingsView) { v.Fixed[0], v.Fixed[1] = v.Fixed[1], v.Fixed[0] },
		"fixed standard": func(v *api.RetentionSettingsView) { v.Fixed[2].Class = "standard" },
	} {
		fake.view = nativeRetentionView(14)
		edit(&fake.view)
		if w := read(); w.Code != http.StatusServiceUnavailable || webErrorCode(t, w) != "unavailable" {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
	fake.view, fake.viewErr = nativeRetentionView(14), errors.New("open /Users/someone/state")
	if w := read(); w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "someone") {
		t.Fatalf("failed read: %s", w.Body.String())
	}
}

func TestWebRetentionPreviewKeepsTheControllerReviewAndIsUsedOnce(t *testing.T) {
	fake := &retentionWebFake{preview: nativeRetentionPreview(7)}
	fake.result = api.RetentionApplyResult{SchemaVersion: 1, Outcome: api.RetentionApplyChanged, PreviousSeconds: 30 * 86400, StandardSeconds: 7 * 86400,
		Shortened: true, Clamping: true, Settings: nativeRetentionView(7)}
	fake.result.Settings.Apply = api.StorageRetentionApply{State: "applying", Phase: "observations"}
	h := retentionWebHandler(t, fake)
	w := retentionPost(t, h, "preview", `{"standard_days":7}`)
	body := w.Body.String()
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(body, testRetentionNativeID) {
		t.Fatalf("preview %d: %s", w.Code, body)
	}
	var preview webRetentionPreview
	if json.Unmarshal(w.Body.Bytes(), &preview) != nil || !webGatewayReviewIDPattern.MatchString(preview.ReviewID) || preview.Direction != "shorter" ||
		preview.Expiring == nil || preview.Expiring.IdentityClaims != 3 || !preview.Expiring.BatchCountsAtLeast || preview.ExpiresAt == nil || len(fake.previews) != 1 || fake.previews[0] != 7 {
		t.Fatalf("preview = %s", body)
	}
	w = retentionPost(t, h, "apply", `{"review_id":"`+preview.ReviewID+`"}`)
	var result webRetentionApplyResult
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Outcome != "changed" || result.StandardSeconds != 7*86400 ||
		result.Settings.Apply.State != "applying" || len(fake.applied) != 1 || fake.applied[0] != testRetentionNativeID {
		t.Fatalf("apply %d: %s (%v)", w.Code, w.Body.String(), fake.applied)
	}
	if w := retentionPost(t, h, "apply", `{"review_id":"`+preview.ReviewID+`"}`); w.Code != http.StatusConflict || webErrorCode(t, w) != "review_expired" || len(fake.applied) != 1 {
		t.Fatalf("replayed review %d, %d applies", w.Code, len(fake.applied))
	}
	// A new preview replaces the pending one.
	first := retentionWebPreviewID(t, h, 7)
	second := retentionWebPreviewID(t, h, 7)
	if w := retentionPost(t, h, "apply", `{"review_id":"`+first+`"}`); w.Code != http.StatusConflict || len(fake.applied) != 1 {
		t.Fatalf("replaced review %d", w.Code)
	}
	// An expired review is refused without asking the controller.
	h.retentionReviewMu.Lock()
	h.retentionReview.expiresAt = time.Now().Add(-time.Second)
	h.retentionReviewMu.Unlock()
	if w := retentionPost(t, h, "apply", `{"review_id":"`+second+`"}`); w.Code != http.StatusConflict || len(fake.applied) != 1 {
		t.Fatalf("expired review %d", w.Code)
	}
	// The duration in force has nothing to confirm.
	fake.preview = nativeRetentionPreview(30)
	if id := retentionWebPreviewID(t, h, 30); id != "" || h.retentionReview != nil {
		t.Fatalf("same duration issued %q", id)
	}
	// A longer duration shows database use.
	fake.preview = nativeRetentionPreview(90)
	w = retentionPost(t, h, "preview", `{"standard_days":90}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"max_bytes":1073741824`) || !strings.Contains(w.Body.String(), `"direction":"longer"`) {
		t.Fatalf("longer preview: %s", w.Body.String())
	}
}

func TestWebRetentionPreviewRejectsWhatTheControllerCouldNotIssue(t *testing.T) {
	for name, edit := range map[string]func(*api.RetentionPreview){
		"schema":          func(p *api.RetentionPreview) { p.SchemaVersion = 2 },
		"other target":    func(p *api.RetentionPreview) { p.TargetDays = 14 },
		"direction":       func(p *api.RetentionPreview) { p.Direction = api.RetentionLonger },
		"made-up":         func(p *api.RetentionPreview) { p.Direction = "sideways" },
		"no counts":       func(p *api.RetentionPreview) { p.Expiring = nil },
		"negative counts": func(p *api.RetentionPreview) { p.Expiring.Findings = -1 },
		"database too":    func(p *api.RetentionPreview) { p.Database = &api.RetentionDatabaseUse{MaxBytes: 1} },
		"bad review":      func(p *api.RetentionPreview) { p.ReviewID = strings.ToUpper(testRetentionNativeID) },
		"no expiry":       func(p *api.RetentionPreview) { p.ExpiresAt = nil },
		"expired":         func(p *api.RetentionPreview) { at := time.Now().Add(-time.Second); p.ExpiresAt = &at },
		"long-lived":      func(p *api.RetentionPreview) { at := time.Now().Add(time.Hour); p.ExpiresAt = &at },
	} {
		fake := &retentionWebFake{preview: nativeRetentionPreview(7)}
		edit(&fake.preview)
		h := retentionWebHandler(t, fake)
		if w := retentionPost(t, h, "preview", `{"standard_days":7}`); w.Code != http.StatusServiceUnavailable || webErrorCode(t, w) != "unavailable" || h.retentionReview != nil {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
	for name, edit := range map[string]func(*api.RetentionPreview){
		"quota state": func(p *api.RetentionPreview) { p.Database.QuotaState = "fine" },
		"overused":    func(p *api.RetentionPreview) { p.Database.UsedBytes = p.Database.MaxBytes + 1 },
		"counts too":  func(p *api.RetentionPreview) { p.Expiring = &api.RetentionExpiring{} },
	} {
		fake := &retentionWebFake{preview: nativeRetentionPreview(60)}
		edit(&fake.preview)
		h := retentionWebHandler(t, fake)
		if w := retentionPost(t, h, "preview", `{"standard_days":60}`); w.Code != http.StatusServiceUnavailable || h.retentionReview != nil {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
}

func TestWebRetentionMapsOnlyDefiniteCodes(t *testing.T) {
	const leak = "secret /Users/someone 02:00:00:00:00:01"
	for code, want := range map[string]struct {
		status int
		code   string
	}{
		localapi.RetentionInvalidDuration: {http.StatusBadRequest, "invalid_duration"},
		localapi.RetentionReviewChanged:   {http.StatusConflict, "review_changed"},
		localapi.RetentionUnavailable:     {http.StatusServiceUnavailable, "unavailable"},
		"made_up":                         {http.StatusServiceUnavailable, "unavailable"},
	} {
		fake := &retentionWebFake{previewErr: &localapi.ResponseError{Code: code, Message: leak}}
		h := retentionWebHandler(t, fake)
		w := retentionPost(t, h, "preview", `{"standard_days":7}`)
		if w.Code != want.status || webErrorCode(t, w) != want.code || strings.Contains(w.Body.String(), "someone") || h.retentionReview != nil {
			t.Errorf("preview %s: %d %s", code, w.Code, w.Body.String())
		}
	}
	valid := api.RetentionApplyResult{SchemaVersion: 1, Outcome: api.RetentionApplyChanged, PreviousSeconds: 30 * 86400, StandardSeconds: 7 * 86400,
		Shortened: true, Clamping: true, Settings: nativeRetentionView(7)}
	for name, tc := range map[string]struct {
		err    error
		result api.RetentionApplyResult
		status int
		code   string
	}{
		"expired":          {&localapi.ResponseError{Code: localapi.RetentionReviewExpired, Message: leak}, valid, http.StatusConflict, "review_expired"},
		"changed":          {&localapi.ResponseError{Code: localapi.RetentionReviewChanged, Message: leak}, valid, http.StatusConflict, "review_changed"},
		"invalid":          {&localapi.ResponseError{Code: localapi.RetentionInvalidDuration, Message: leak}, valid, http.StatusBadRequest, "invalid_duration"},
		"unavailable":      {&localapi.ResponseError{Code: localapi.RetentionUnavailable, Message: leak}, valid, http.StatusServiceUnavailable, "unavailable"},
		"internal error":   {&localapi.ResponseError{Code: "internal_error", Message: leak}, valid, http.StatusServiceUnavailable, "status_unknown"},
		"made-up code":     {&localapi.ResponseError{Code: "made_up", Message: leak}, valid, http.StatusServiceUnavailable, "status_unknown"},
		"dropped":          {io.ErrUnexpectedEOF, valid, http.StatusServiceUnavailable, "status_unknown"},
		"timeout":          {context.DeadlineExceeded, valid, http.StatusServiceUnavailable, "status_unknown"},
		"plain error":      {errors.New(leak), valid, http.StatusServiceUnavailable, "status_unknown"},
		"other duration":   {nil, api.RetentionApplyResult{SchemaVersion: 1, Outcome: "changed", PreviousSeconds: 30 * 86400, StandardSeconds: 14 * 86400, Settings: nativeRetentionView(14)}, http.StatusServiceUnavailable, "status_unknown"},
		"unreadable":       {nil, api.RetentionApplyResult{SchemaVersion: 1}, http.StatusServiceUnavailable, "status_unknown"},
		"settings differ":  {nil, api.RetentionApplyResult{SchemaVersion: 1, Outcome: "changed", PreviousSeconds: 30 * 86400, StandardSeconds: 7 * 86400, Settings: nativeRetentionView(30)}, http.StatusServiceUnavailable, "status_unknown"},
		"made-up outcome":  {nil, api.RetentionApplyResult{SchemaVersion: 1, Outcome: "maybe", PreviousSeconds: 30 * 86400, StandardSeconds: 7 * 86400, Settings: nativeRetentionView(7)}, http.StatusServiceUnavailable, "status_unknown"},
		"settings invalid": {nil, api.RetentionApplyResult{SchemaVersion: 1, Outcome: "changed", PreviousSeconds: 30 * 86400, StandardSeconds: 7 * 86400}, http.StatusServiceUnavailable, "status_unknown"},
	} {
		fake := &retentionWebFake{preview: nativeRetentionPreview(7), result: tc.result, applyErr: tc.err}
		h := retentionWebHandler(t, fake)
		id := retentionWebPreviewID(t, h, 7)
		w := retentionPost(t, h, "apply", `{"review_id":"`+id+`"}`)
		if w.Code != tc.status || webErrorCode(t, w) != tc.code || strings.Contains(w.Body.String(), "someone") || strings.Contains(w.Body.String(), "02:00") ||
			len(fake.applied) != 1 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
		// Whatever the answer, the review was consumed.
		if w := retentionPost(t, h, "apply", `{"review_id":"`+id+`"}`); w.Code != http.StatusConflict || len(fake.applied) != 1 {
			t.Errorf("%s: review reused", name)
		}
	}
}

// The web process against a controller serving the real native methods and
// storage.
func TestWebRetentionAgainstTheController(t *testing.T) {
	controller, s := retentionHandler(t)
	dir := startRestoreServer(t, controller)
	h := newMutationTestHandler(t)
	configureWebRetentionSettings(h, dir)
	ctx := context.Background()

	w := httptest.NewRecorder()
	h.ServeHTTP(w, authenticatedRequest(http.MethodGet, "http://127.0.0.1:43821/api/storage/retention", nil))
	var view webRetentionSettings
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &view) != nil || view.StandardSeconds != 30*86400 || view.Saved || view.Apply.State != "idle" {
		t.Fatalf("read %d: %s", w.Code, w.Body.String())
	}
	if w := retentionPost(t, h, "preview", `{"standard_days":10}`); w.Code != http.StatusBadRequest || webErrorCode(t, w) != "invalid_duration" {
		t.Fatalf("non-preset preview %d: %s", w.Code, w.Body.String())
	}
	w = retentionPost(t, h, "preview", `{"standard_days":7}`)
	var preview webRetentionPreview
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &preview) != nil || preview.Direction != "shorter" || preview.Expiring == nil ||
		preview.Expiring.IdentityClaims != 1 || !webGatewayReviewIDPattern.MatchString(preview.ReviewID) {
		t.Fatalf("preview %d: %s", w.Code, w.Body.String())
	}
	if got, _ := s.RetentionSettings(ctx); got.Saved {
		t.Fatal("preview changed the setting")
	}
	w = retentionPost(t, h, "apply", `{"review_id":"`+preview.ReviewID+`"}`)
	var result webRetentionApplyResult
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Outcome != "changed" || !result.Shortened ||
		result.Settings.StandardSeconds != 7*86400 || result.Settings.Apply.State != "applying" {
		t.Fatalf("apply %d: %s", w.Code, w.Body.String())
	}
	if got, _ := s.RetentionSettings(ctx); got.Standard != 7*24*time.Hour || !got.Applying {
		t.Fatalf("setting = %+v", got)
	}
	// A native review ID the controller does not hold is refused as expired.
	stale := retentionWebPreviewID(t, h, 14)
	h.retentionReviewMu.Lock()
	h.retentionReview.nativeID = strings.Repeat("0", 64)
	h.retentionReviewMu.Unlock()
	if w := retentionPost(t, h, "apply", `{"review_id":"`+stale+`"}`); w.Code != http.StatusConflict || webErrorCode(t, w) != "review_expired" {
		t.Fatalf("unknown native review %d: %s", w.Code, w.Body.String())
	}
	// A change between preview and confirmation is refused as changed.
	changed := retentionWebPreviewID(t, h, 60)
	if _, err := controller.StorageRetentionApply(ctx, api.StorageRetentionApplyParams{ReviewID: mustNativeRetentionReview(t, controller, 90)}); err != nil {
		t.Fatal(err)
	}
	if w := retentionPost(t, h, "apply", `{"review_id":"`+changed+`"}`); w.Code != http.StatusConflict || webErrorCode(t, w) != "review_changed" {
		t.Fatalf("changed review %d: %s", w.Code, w.Body.String())
	}
	if got, _ := s.RetentionSettings(ctx); got.Standard != 90*24*time.Hour {
		t.Fatalf("setting = %+v", got)
	}
}

func mustNativeRetentionReview(t *testing.T, h *controllerAPIHandler, days int) string {
	t.Helper()
	p, err := h.StorageRetentionPreview(context.Background(), api.StorageRetentionPreviewParams{StandardDays: days})
	if err != nil || p.ReviewID == "" {
		t.Fatal(p, err)
	}
	return p.ReviewID
}
