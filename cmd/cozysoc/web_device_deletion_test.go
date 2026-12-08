package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

const testDeletionReview = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

func nativeDeletionPreview() api.DeviceDeletionPreview {
	expires := time.Now().Add(110 * time.Second).UTC()
	created := time.Now().Add(-48 * time.Hour).UTC()
	remains := []api.DeviceDeletionRemainder{}
	for _, code := range storage.DeviceDeletionRemainders() {
		remains = append(remains, api.DeviceDeletionRemainder{Code: string(code), Text: "private controller prose"})
	}
	return api.DeviceDeletionPreview{SchemaVersion: 1, DeviceID: "device.one", ReviewID: testDeletionReview, ExpiresAt: &expires,
		Label: "Kitchen <b>speaker</b>", CreatedAt: &created, HardwareAddresses: []string{"02:00:00:00:00:01"},
		CurrentAddresses: []string{"192.168.1.20", "fe80::1"},
		Removes:          api.DeviceDeletionRemoves{Observations: 3, Claims: 6, UnlinkedSightings: 2, Text: []string{"private controller prose"}},
		Remains:          remains,
		Settings: []api.DeviceDeletionSetting{{Kind: storage.DeviceDeletionSettingResolver, ID: "selection.0123456789abcdef0123456789abcdef", Text: "private controller prose"},
			{Kind: storage.DeviceDeletionSettingAutomaticGateway, ID: "automatic-checks.1", Text: "private controller prose"}}}
}

func nativeDeletionRecord(state string) api.DeviceDeletionRecord {
	r := api.DeviceDeletionRecord{DeviceID: "device.one", State: state, RequestedAt: time.Now().Add(-time.Minute).UTC(), HardwareAddressesKept: 1}
	switch state {
	case "stuck":
		next := time.Now().Add(time.Hour).UTC()
		r.ErrorClass, r.Attempts, r.NextAttemptAt = "work-budget", 2, &next
	case "complete":
		done := time.Now().UTC()
		r.HardwareAddressesKept, r.CompletedAt = 0, &done
		r.Removed = &api.DeviceDeletionCounts{Observations: 3, Claims: 6, Links: 6, Findings: 1}
	}
	return r
}

type deletionFake struct {
	preview    api.DeviceDeletionPreview
	previewErr error
	previews   []string
	confirmed  []string
	result     api.DeviceDeleteResult
	confirmErr error
	list       api.DeviceDeletionList
	listErr    error
	lists      int
}

func deletionWebHandler(t *testing.T, fake *deletionFake) *webHandler {
	t.Helper()
	h := newMutationTestHandler(t)
	h.previewDeviceDeletion = func(ctx context.Context, deviceID string) (api.DeviceDeletionPreview, error) {
		fake.previews = append(fake.previews, deviceID)
		return fake.preview, fake.previewErr
	}
	h.confirmDeviceDeletion = func(ctx context.Context, reviewID string) (api.DeviceDeleteResult, error) {
		fake.confirmed = append(fake.confirmed, reviewID)
		return fake.result, fake.confirmErr
	}
	h.loadDeviceDeletions = func(ctx context.Context) (api.DeviceDeletionList, error) {
		fake.lists++
		return fake.list, fake.listErr
	}
	return h
}

func newDeletionFake() *deletionFake {
	return &deletionFake{preview: nativeDeletionPreview(),
		result: api.DeviceDeleteResult{SchemaVersion: 1, Outcome: api.DeviceDeleteAccepted, Deletion: nativeDeletionRecord("pending")},
		list:   api.DeviceDeletionList{SchemaVersion: 1, Deletions: []api.DeviceDeletionRecord{nativeDeletionRecord("pending"), nativeDeletionRecord("stuck"), nativeDeletionRecord("complete")}}}
}

func deletionPost(t *testing.T, h *webHandler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, gatewayWebRequest("/api/devices/delete/"+path, body))
	return w
}

func deletionPreviewID(t *testing.T, h *webHandler) string {
	t.Helper()
	w := deletionPost(t, h, "preview", `{"device_id":"device.one"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("preview %d: %s", w.Code, w.Body.String())
	}
	var preview webDeviceDeletionPreview
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil || preview.State != "ready" {
		t.Fatalf("preview %s (%v)", w.Body.String(), err)
	}
	return preview.ReviewID
}

func confirmBody(id string) string { return `{"review_id":"` + id + `","device_id":"device.one"}` }

func TestWebDeviceDeletionPreviewKeepsTheControllerReviewInTheWebProcess(t *testing.T) {
	fake := newDeletionFake()
	h := deletionWebHandler(t, fake)
	w := deletionPost(t, h, "preview", `{"device_id":"device.one"}`)
	body := w.Body.String()
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || len(fake.previews) != 1 || fake.previews[0] != "device.one" {
		t.Fatalf("preview %d: %s", w.Code, body)
	}
	for _, forbidden := range []string{testDeletionReview, "private", "schema_version"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("preview leaked %q: %s", forbidden, body)
		}
	}
	var preview webDeviceDeletionPreview
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.State != "ready" || !webGatewayReviewIDPattern.MatchString(preview.ReviewID) || preview.ExpiresAt == nil ||
		preview.Label != "Kitchen <b>speaker</b>" || len(preview.HardwareAddresses) != 1 || len(preview.CurrentAddresses) != 2 {
		t.Fatalf("preview = %+v", preview)
	}
	if preview.Removes == nil || preview.Removes.Observations != 3 || len(preview.Removes.Text) != 5 ||
		!strings.Contains(preview.Removes.Text[2], "2 unlinked sightings") || !strings.Contains(preview.Removes.Text[2], "any other device that shares the address loses them too") {
		t.Fatalf("removes = %+v", preview.Removes)
	}
	if len(preview.Remains) != 7 {
		t.Fatalf("remains = %+v", preview.Remains)
	}
	for i, code := range storage.DeviceDeletionRemainders() {
		if preview.Remains[i].Code != string(code) || preview.Remains[i].Text != deviceDeletionRemainderText[code] {
			t.Fatalf("remain %d = %+v", i, preview.Remains[i])
		}
	}
	if len(preview.Settings) != 2 || !strings.Contains(preview.Settings[0].Text, "Saved DNS check selection.0123456789abcdef0123456789abcdef") ||
		!strings.Contains(preview.Settings[1].Text, "Automatic checks (authorization automatic-checks.1)") {
		t.Fatalf("settings = %+v", preview.Settings)
	}
	h.deviceDeletionReviewMu.Lock()
	state := h.deviceDeletionReview
	h.deviceDeletionReviewMu.Unlock()
	if state == nil || state.controllerReviewID != testDeletionReview || state.deviceID != "device.one" || state.id != preview.ReviewID {
		t.Fatalf("server-side review = %+v", state)
	}
}

func TestWebDeviceDeletionReviewIsSingleUse(t *testing.T) {
	fake := newDeletionFake()
	h := deletionWebHandler(t, fake)
	id := deletionPreviewID(t, h)
	w := deletionPost(t, h, "confirm", confirmBody(id))
	if w.Code != http.StatusOK || len(fake.confirmed) != 1 || fake.confirmed[0] != testDeletionReview {
		t.Fatalf("confirm %d: %s (%v)", w.Code, w.Body.String(), fake.confirmed)
	}
	var result webDeviceDeleteResult
	if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Outcome != "accepted" || result.Deletion.State != "pending" || result.Deletion.DeviceID != "device.one" {
		t.Fatalf("result = %s", w.Body.String())
	}
	if w := deletionPost(t, h, "confirm", confirmBody(id)); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"review_expired"`) || len(fake.confirmed) != 1 {
		t.Fatalf("replayed review %d, %d confirms", w.Code, len(fake.confirmed))
	}
}

func TestWebDeviceDeletionReviewExpiresSupersedesAndBindsTheDevice(t *testing.T) {
	fake := newDeletionFake()
	h := deletionWebHandler(t, fake)

	id := deletionPreviewID(t, h)
	h.deviceDeletionReviewMu.Lock()
	h.deviceDeletionReview.expiresAt = time.Now().Add(-time.Millisecond)
	h.deviceDeletionReviewMu.Unlock()
	if w := deletionPost(t, h, "confirm", confirmBody(id)); w.Code != http.StatusConflict || len(fake.confirmed) != 0 {
		t.Fatalf("expired review %d, %d confirms", w.Code, len(fake.confirmed))
	}
	if h.deviceDeletionReview != nil {
		t.Fatal("an expired review was kept")
	}

	first := deletionPreviewID(t, h)
	second := deletionPreviewID(t, h)
	if first == second {
		t.Fatal("reused a review ID")
	}
	if w := deletionPost(t, h, "confirm", confirmBody(first)); w.Code != http.StatusConflict || len(fake.confirmed) != 0 {
		t.Fatalf("superseded review %d, %d confirms", w.Code, len(fake.confirmed))
	}

	// A review is for one device; naming another consumes it and sends nothing.
	id = deletionPreviewID(t, h)
	if w := deletionPost(t, h, "confirm", `{"review_id":"`+id+`","device_id":"device.two"}`); w.Code != http.StatusConflict || len(fake.confirmed) != 0 {
		t.Fatalf("other device %d, %d confirms", w.Code, len(fake.confirmed))
	}
	if w := deletionPost(t, h, "confirm", confirmBody(id)); w.Code != http.StatusConflict || len(fake.confirmed) != 0 {
		t.Fatalf("consumed review %d, %d confirms", w.Code, len(fake.confirmed))
	}

	// A refused or pending preview issues no review.
	fake.preview = api.DeviceDeletionPreview{SchemaVersion: 1, DeviceID: "device.one", Refusal: &api.DeviceDeletionRefusal{Code: "address-limit", Message: "private"}}
	w := deletionPost(t, h, "preview", `{"device_id":"device.one"}`)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "review_id") || h.deviceDeletionReview != nil {
		t.Fatalf("refused preview %d: %s", w.Code, w.Body.String())
	}
}

func TestWebDeviceDeletionPreviewShowsRefusalsAndPendingDeletions(t *testing.T) {
	fake := newDeletionFake()
	h := deletionWebHandler(t, fake)
	fake.preview = api.DeviceDeletionPreview{SchemaVersion: 1, DeviceID: "device.one", Refusal: &api.DeviceDeletionRefusal{Code: "corrected", Message: "private controller message",
		Corrections: []api.DeviceDeletionCorrection{{Kind: "merge", SourceDeviceID: "device.one", TargetDeviceID: "device.two"},
			{Kind: "split", SourceDeviceID: "device.three", TargetDeviceID: "device.one", ObservationID: "obs.one"}}}}
	w := deletionPost(t, h, "preview", `{"device_id":"device.one"}`)
	var preview webDeviceDeletionPreview
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &preview) != nil || preview.State != "refused" || preview.Refusal == nil ||
		preview.Refusal.Code != "corrected" || len(preview.Refusal.Corrections) != 2 || preview.Refusal.Corrections[1].ObservationID != "obs.one" ||
		strings.Contains(w.Body.String(), "private") || preview.ReviewID != "" {
		t.Fatalf("refusal %d: %s", w.Code, w.Body.String())
	}
	pending := nativeDeletionRecord("stuck")
	fake.preview = api.DeviceDeletionPreview{SchemaVersion: 1, DeviceID: "device.one", Pending: &pending}
	w = deletionPost(t, h, "preview", `{"device_id":"device.one"}`)
	preview = webDeviceDeletionPreview{}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &preview) != nil || preview.State != "pending" || preview.Pending == nil ||
		preview.Pending.ErrorClass != "work-budget" || preview.ReviewID != "" {
		t.Fatalf("pending %d: %s", w.Code, w.Body.String())
	}
}

// The browser lists only the enrolled network's devices, so it does not
// offer a review for a device the controller found in a retired network.
func TestWebDeviceDeletionPreviewDoesNotOfferARetiredNetworkDevice(t *testing.T) {
	fake := newDeletionFake()
	h := deletionWebHandler(t, fake)
	retired := time.Now().Add(-time.Hour).UTC()
	fake.preview.NetworkRetiredAt = &retired
	w := deletionPost(t, h, "preview", `{"device_id":"device.one"}`)
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "not_found") || strings.Contains(w.Body.String(), fake.preview.ReviewID) {
		t.Fatalf("retired preview %d: %s", w.Code, w.Body.String())
	}
	if len(fake.confirmed) != 0 {
		t.Fatal("confirmed")
	}
	// Nor a pending deletion of one.
	pending := nativeDeletionRecord("pending")
	fake.preview = api.DeviceDeletionPreview{SchemaVersion: 1, DeviceID: "device.one", Pending: &pending, NetworkRetiredAt: &retired}
	if w := deletionPost(t, h, "preview", `{"device_id":"device.one"}`); w.Code != http.StatusNotFound {
		t.Fatalf("retired pending %d: %s", w.Code, w.Body.String())
	}
}

func TestWebDeviceDeletionPreviewRejectsWhatTheControllerCouldNotIssue(t *testing.T) {
	for name, edit := range map[string]func(*api.DeviceDeletionPreview){
		"schema":            func(p *api.DeviceDeletionPreview) { p.SchemaVersion = 2 },
		"other device":      func(p *api.DeviceDeletionPreview) { p.DeviceID = "device.two" },
		"short review":      func(p *api.DeviceDeletionPreview) { p.ReviewID = "abc" },
		"no expiry":         func(p *api.DeviceDeletionPreview) { p.ExpiresAt = nil },
		"expired":           func(p *api.DeviceDeletionPreview) { at := time.Now().Add(-time.Second); p.ExpiresAt = &at },
		"long-lived":        func(p *api.DeviceDeletionPreview) { at := time.Now().Add(time.Hour); p.ExpiresAt = &at },
		"bad MAC":           func(p *api.DeviceDeletionPreview) { p.HardwareAddresses = []string{"<script>"} },
		"unnormalized MAC":  func(p *api.DeviceDeletionPreview) { p.HardwareAddresses = []string{"02:00:00:00:00:AB"} },
		"bad IP":            func(p *api.DeviceDeletionPreview) { p.CurrentAddresses = []string{"192.168.1.020"} },
		"negative count":    func(p *api.DeviceDeletionPreview) { p.Removes.Claims = -1 },
		"missing remainder": func(p *api.DeviceDeletionPreview) { p.Remains = p.Remains[1:] },
		"unknown remainder": func(p *api.DeviceDeletionPreview) { p.Remains[0].Code = "nothing-remains" },
		"unknown setting":   func(p *api.DeviceDeletionPreview) { p.Settings[0].Kind = "shell" },
		"bad setting ID":    func(p *api.DeviceDeletionPreview) { p.Settings[0].ID = "<img>" },
		"long label":        func(p *api.DeviceDeletionPreview) { p.Label = strings.Repeat("x", 161) },
		"unknown refusal": func(p *api.DeviceDeletionPreview) {
			p.ReviewID, p.ExpiresAt, p.Refusal = "", nil, &api.DeviceDeletionRefusal{Code: "other"}
		},
		"corrected without corrections": func(p *api.DeviceDeletionPreview) {
			p.ReviewID, p.ExpiresAt, p.Refusal = "", nil, &api.DeviceDeletionRefusal{Code: "corrected"}
		},
		"unknown correction": func(p *api.DeviceDeletionPreview) {
			p.ReviewID, p.ExpiresAt = "", nil
			p.Refusal = &api.DeviceDeletionRefusal{Code: "corrected", Corrections: []api.DeviceDeletionCorrection{{Kind: "rename", SourceDeviceID: "device.one", TargetDeviceID: "device.two"}}}
		},
		"refusal with review": func(p *api.DeviceDeletionPreview) {
			p.Refusal = &api.DeviceDeletionRefusal{Code: "address-limit"}
		},
		"pending for another device": func(p *api.DeviceDeletionPreview) {
			record := nativeDeletionRecord("pending")
			record.DeviceID = "device.two"
			p.ReviewID, p.ExpiresAt, p.Pending = "", nil, &record
		},
		"unknown pending state": func(p *api.DeviceDeletionPreview) {
			record := nativeDeletionRecord("pending")
			record.State = "paused"
			p.ReviewID, p.ExpiresAt, p.Pending = "", nil, &record
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := nativeDeletionPreview()
			edit(&p)
			if _, err := projectWebDeletionPreview(p, "device.one", time.Now()); err == nil {
				t.Fatal("accepted an invalid preview")
			}
			fake := newDeletionFake()
			fake.preview = p
			h := deletionWebHandler(t, fake)
			w := deletionPost(t, h, "preview", `{"device_id":"device.one"}`)
			if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"unavailable"`) || h.deviceDeletionReview != nil {
				t.Fatalf("preview %d kept=%v: %s", w.Code, h.deviceDeletionReview != nil, w.Body.String())
			}
		})
	}
}

func TestWebDeviceDeletionErrorsMapToFixedCodes(t *testing.T) {
	native := func(code string) error {
		return &localapi.ResponseError{Code: code, Message: "private controller message"}
	}
	for _, tc := range []struct {
		name, path string
		previewErr error
		confirmErr error
		result     *api.DeviceDeleteResult
		want       int
		code       string
	}{
		{"preview not found", "preview", native(localapi.DeletionNotFound), nil, nil, 404, "not_found"},
		{"preview unavailable", "preview", native(localapi.DeletionUnavailable), nil, nil, 503, "unavailable"},
		{"preview unauthorized", "preview", native("unauthorized"), nil, nil, 503, "unavailable"},
		{"preview transport", "preview", errors.New("private dial error"), nil, nil, 503, "unavailable"},
		{"expired at controller", "confirm", nil, native(localapi.DeletionReviewExpired), nil, 409, "review_expired"},
		{"changed", "confirm", nil, native(localapi.DeletionReviewChanged), nil, 409, "review_changed"},
		{"refused", "confirm", nil, native(localapi.DeletionRefused), nil, 409, "refused"},
		{"not found", "confirm", nil, native(localapi.DeletionNotFound), nil, 404, "not_found"},
		{"unavailable", "confirm", nil, native(localapi.DeletionUnavailable), nil, 503, "unavailable"},
		{"other controller code", "confirm", nil, native("invalid_request"), nil, 503, "unavailable"},
		// These can follow a committed deletion, so the outcome is unknown.
		{"internal error", "confirm", nil, native("internal_error"), nil, 503, "status_unknown"},
		{"transport", "confirm", nil, errors.New("private read controller response: EOF"), nil, 503, "status_unknown"},
		{"timeout", "confirm", nil, context.DeadlineExceeded, nil, 503, "status_unknown"},
		{"decode", "confirm", nil, errors.New("invalid device deletion response"), nil, 503, "status_unknown"},
		{"bad schema", "confirm", nil, nil, &api.DeviceDeleteResult{SchemaVersion: 2, Outcome: "accepted", Deletion: nativeDeletionRecord("pending")}, 503, "status_unknown"},
		{"bad outcome", "confirm", nil, nil, &api.DeviceDeleteResult{SchemaVersion: 1, Outcome: "deleted", Deletion: nativeDeletionRecord("pending")}, 503, "status_unknown"},
		{"other device", "confirm", nil, nil, &api.DeviceDeleteResult{SchemaVersion: 1, Outcome: "accepted", Deletion: api.DeviceDeletionRecord{DeviceID: "device.two", State: "pending", RequestedAt: time.Now()}}, 503, "status_unknown"},
		{"bad record", "confirm", nil, nil, &api.DeviceDeleteResult{SchemaVersion: 1, Outcome: "accepted", Deletion: api.DeviceDeletionRecord{DeviceID: "device.one", State: "gone", RequestedAt: time.Now()}}, 503, "status_unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newDeletionFake()
			h := deletionWebHandler(t, fake)
			body := `{"device_id":"device.one"}`
			if tc.path == "confirm" {
				body = confirmBody(deletionPreviewID(t, h))
				fake.confirmErr = tc.confirmErr
				if tc.result != nil {
					fake.result = *tc.result
				}
			} else {
				fake.previewErr = tc.previewErr
			}
			w := deletionPost(t, h, tc.path, body)
			if w.Code != tc.want || !strings.Contains(w.Body.String(), `"error":"`+tc.code+`"`) || strings.Contains(w.Body.String(), "private") ||
				strings.Contains(w.Body.String(), "EOF") {
				t.Fatalf("%d: %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestWebDeviceDeletionAlreadyPendingIsDefinite(t *testing.T) {
	fake := newDeletionFake()
	fake.result = api.DeviceDeleteResult{SchemaVersion: 1, Outcome: api.DeviceDeleteAlreadyPending, Deletion: nativeDeletionRecord("stuck")}
	h := deletionWebHandler(t, fake)
	w := deletionPost(t, h, "confirm", confirmBody(deletionPreviewID(t, h)))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"outcome":"already_pending"`) || !strings.Contains(w.Body.String(), `"error_class":"work-budget"`) {
		t.Fatalf("%d: %s", w.Code, w.Body.String())
	}
}

func TestWebDeviceDeletionMutationsRequireAuthOriginAndCSRF(t *testing.T) {
	for _, path := range []string{"preview", "confirm"} {
		fake := newDeletionFake()
		h := deletionWebHandler(t, fake)
		id := ""
		if path == "confirm" {
			id = deletionPreviewID(t, h)
			fake.previews = nil
		}
		body := `{"device_id":"device.one"}`
		if path == "confirm" {
			body = confirmBody(id)
		}
		for name, edit := range map[string]func(*http.Request){
			"no session":   func(r *http.Request) { r.Header.Del("Cookie") },
			"no CSRF":      func(r *http.Request) { r.Header.Del(webCSRFHeader) },
			"wrong CSRF":   func(r *http.Request) { r.Header.Set(webCSRFHeader, strings.Repeat("B", 43)) },
			"two CSRF":     func(r *http.Request) { r.Header.Add(webCSRFHeader, testCSRFToken) },
			"no origin":    func(r *http.Request) { r.Header.Del("Origin") },
			"cross origin": func(r *http.Request) { r.Header.Set("Origin", "https://evil.test") },
			"GET":          func(r *http.Request) { r.Method = http.MethodGet },
			"query":        func(r *http.Request) { r.URL.RawQuery = "device_id=device.one" },
			"no JSON":      func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
			"unknown field": func(r *http.Request) {
				*r = *gatewayWebRequest(r.URL.Path, strings.TrimSuffix(body, "}")+`,"scope_id":"x"}`)
			},
			"bad device": func(r *http.Request) {
				*r = *gatewayWebRequest(r.URL.Path, strings.Replace(body, "device.one", "Device One", 1))
			},
			"trailing content": func(r *http.Request) { *r = *gatewayWebRequest(r.URL.Path, body+`{}`) },
		} {
			r := gatewayWebRequest("/api/devices/delete/"+path, body)
			edit(r)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code < 400 || strings.Contains(w.Body.String(), "review_id") {
				t.Fatalf("%s %s: %d %s", path, name, w.Code, w.Body.String())
			}
		}
		if len(fake.previews) != 0 || len(fake.confirmed) != 0 {
			t.Fatalf("%s: a refused request reached the controller (%v, %v)", path, fake.previews, fake.confirmed)
		}
		// The refused requests did not consume the review.
		if path == "confirm" {
			if w := deletionPost(t, h, "confirm", body); w.Code != http.StatusOK {
				t.Fatalf("confirm after refused requests: %d %s", w.Code, w.Body.String())
			}
		}
	}
}

func TestWebDeviceDeletionStatus(t *testing.T) {
	fake := newDeletionFake()
	fake.list.Truncated = true
	h := deletionWebHandler(t, fake)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, authenticatedRequest(http.MethodGet, "http://127.0.0.1:43821/api/devices/deletions", nil))
	var list webDeviceDeletionList
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &list) != nil || !list.Truncated || len(list.Deletions) != 3 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if list.Deletions[0].State != "pending" || list.Deletions[1].ErrorClass != "work-budget" || list.Deletions[1].Attempts != 2 ||
		list.Deletions[2].Removed == nil || list.Deletions[2].Removed.Findings != 1 || list.Deletions[2].CompletedAt == nil {
		t.Fatalf("status = %+v", list)
	}

	for name, request := range map[string]*http.Request{
		"no session": httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43821/api/devices/deletions", nil),
		"POST":       gatewayWebRequest("/api/devices/deletions", `{}`),
		"query":      authenticatedRequest(http.MethodGet, "http://127.0.0.1:43821/api/devices/deletions?all=1", nil),
	} {
		before := fake.lists
		w := httptest.NewRecorder()
		h.ServeHTTP(w, request)
		if w.Code < 400 || fake.lists != before {
			t.Fatalf("%s: %d", name, w.Code)
		}
	}

	for name, edit := range map[string]func(*deletionFake){
		"error":         func(f *deletionFake) { f.listErr = &localapi.ResponseError{Code: "unavailable", Message: "private"} },
		"schema":        func(f *deletionFake) { f.list.SchemaVersion = 3 },
		"unknown state": func(f *deletionFake) { f.list.Deletions[0].State = "private" },
		"unknown class": func(f *deletionFake) { f.list.Deletions[1].ErrorClass = "private" },
		"incomplete": func(f *deletionFake) {
			f.list.Deletions[2].Removed = nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newDeletionFake()
			edit(fake)
			h := deletionWebHandler(t, fake)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, authenticatedRequest(http.MethodGet, "http://127.0.0.1:43821/api/devices/deletions", nil))
			if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "private") {
				t.Fatalf("%d: %s", w.Code, w.Body.String())
			}
		})
	}
}

// The routes' real path: the web process calls the controller's native
// methods over its socket, against real storage, and the browser never sees
// the controller's review ID.
func TestWebDeviceDeletionReachesTheRealNativeMethods(t *testing.T) {
	h, _, _, wakes := deletionHandler(t)
	dir := t.TempDir()
	server, err := localapi.NewServer(dir, h, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx) }()
	defer func() { cancel(); _ = server.Close(); <-done }()
	web := newMutationTestHandler(t)
	configureWebDeviceDeletion(web, dir)

	w := httptest.NewRecorder()
	web.ServeHTTP(w, gatewayWebRequest("/api/devices/delete/preview", `{"device_id":"`+deletionDevice+`"}`))
	var preview webDeviceDeletionPreview
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &preview) != nil || preview.State != "ready" || preview.Label != "Kitchen speaker" ||
		len(preview.HardwareAddresses) != 1 || preview.HardwareAddresses[0] != deletionMAC || len(preview.Settings) != 1 || len(preview.Remains) != 7 {
		t.Fatalf("preview %d: %s", w.Code, w.Body.String())
	}
	web.deviceDeletionReviewMu.Lock()
	controllerID := web.deviceDeletionReview.controllerReviewID
	web.deviceDeletionReviewMu.Unlock()
	if strings.Contains(w.Body.String(), controllerID) {
		t.Fatal("preview leaked the controller review ID")
	}

	w = httptest.NewRecorder()
	web.ServeHTTP(w, gatewayWebRequest("/api/devices/delete/confirm", `{"review_id":"`+preview.ReviewID+`","device_id":"`+deletionDevice+`"}`))
	var result webDeviceDeleteResult
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Outcome != "accepted" || result.Deletion.DeviceID != deletionDevice || *wakes == 0 {
		t.Fatalf("confirm %d: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	web.ServeHTTP(w, authenticatedRequest(http.MethodGet, "http://127.0.0.1:43821/api/devices/deletions", nil))
	var list webDeviceDeletionList
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Deletions) != 1 || list.Deletions[0].DeviceID != deletionDevice {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}

	// The device is hidden now, so a second preview reports the pending deletion.
	w = httptest.NewRecorder()
	web.ServeHTTP(w, gatewayWebRequest("/api/devices/delete/preview", `{"device_id":"`+deletionDevice+`"}`))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"state":"pending"`) {
		t.Fatalf("second preview %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	web.ServeHTTP(w, gatewayWebRequest("/api/devices/delete/preview", `{"device_id":"device.never"}`))
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), `"not_found"`) {
		t.Fatalf("unknown device %d: %s", w.Code, w.Body.String())
	}
}
