package localapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
)

type mutationTestHandler struct {
	labelErr    error
	identityErr error
}

func (h *mutationTestHandler) MergeDevices(_ context.Context, params api.DeviceMergeParams) (api.DeviceIdentityCorrectionResult, error) {
	if h.identityErr != nil {
		return api.DeviceIdentityCorrectionResult{}, h.identityErr
	}
	return api.DeviceIdentityCorrectionResult{SourceDeviceID: params.SourceDeviceID, TargetDeviceID: params.TargetDeviceID, Changed: true}, nil
}

func (h *mutationTestHandler) UnmergeDevices(_ context.Context, params api.DeviceUnmergeParams) (api.DeviceIdentityCorrectionResult, error) {
	if h.identityErr != nil {
		return api.DeviceIdentityCorrectionResult{}, h.identityErr
	}
	return api.DeviceIdentityCorrectionResult{SourceDeviceID: params.SourceDeviceID, Changed: true}, nil
}

func (*mutationTestHandler) DeviceMerges(context.Context) (api.DeviceMergeList, error) {
	return api.DeviceMergeList{Configured: true, ScopeID: "scope.home", Merges: []api.DeviceMerge{}}, nil
}

func (h *mutationTestHandler) SplitDeviceObservation(_ context.Context, params api.DeviceSplitParams) (api.DeviceSplitResult, error) {
	if h.identityErr != nil {
		return api.DeviceSplitResult{}, h.identityErr
	}
	return api.DeviceSplitResult{SourceDeviceID: params.SourceDeviceID, ObservationID: params.ObservationID, TargetDeviceID: "device.created", Changed: true}, nil
}

func (h *mutationTestHandler) UnsplitDeviceObservation(_ context.Context, params api.DeviceUnsplitParams) (api.DeviceSplitResult, error) {
	if h.identityErr != nil {
		return api.DeviceSplitResult{}, h.identityErr
	}
	return api.DeviceSplitResult{ObservationID: params.ObservationID, Changed: true}, nil
}

func (*mutationTestHandler) DeviceSplits(context.Context) (api.DeviceSplitList, error) {
	return api.DeviceSplitList{Configured: true, ScopeID: "scope.home", Splits: []api.DeviceSplit{}}, nil
}

func (*mutationTestHandler) Status() api.Status {
	return api.Status{APIVersion: api.Version, ControllerVersion: "test", Transport: "unix"}
}

func (*mutationTestHandler) Health() api.Health {
	return api.Health{State: "ok", LastTickAt: time.Unix(1, 0).UTC()}
}

func (*mutationTestHandler) Capabilities() api.CapabilityList {
	return api.CapabilityList{CatalogSchemaVersion: 1}
}

func (h *mutationTestHandler) LabelDevice(_ context.Context, params api.DeviceLabelParams) (api.DeviceLabelResult, error) {
	if h.labelErr != nil {
		return api.DeviceLabelResult{}, h.labelErr
	}
	if params.Label == nil {
		return api.DeviceLabelResult{}, ErrInvalidMutation
	}
	return api.DeviceLabelResult{DeviceID: params.DeviceID, UserLabel: *params.Label, Changed: true}, nil
}

func (*mutationTestHandler) AcknowledgeArrivalFinding(_ context.Context, params api.ArrivalAcknowledgeParams) (api.ArrivalAcknowledgeResult, error) {
	return api.ArrivalAcknowledgeResult{FindingID: params.FindingID, AcknowledgedAt: time.Unix(1, 0).UTC(), Changed: true}, nil
}

func TestArrivalAcknowledgeRoundTripAndStrictParams(t *testing.T) {
	server := startMutationTestServer(t, &mutationTestHandler{})
	client := NewClient(server.stateDir)
	for _, params := range []any{map[string]string{}, map[string]string{"finding_id": "finding.one", "extra": "bad"}} {
		if _, err := client.CallWithParams(context.Background(), api.MethodArrivalAcknowledge, params); err == nil || !strings.Contains(err.Error(), "invalid_request") {
			t.Fatalf("invalid params accepted: %v", err)
		}
	}
	raw, err := client.CallWithParams(context.Background(), api.MethodArrivalAcknowledge, api.ArrivalAcknowledgeParams{FindingID: "finding.one"})
	if err != nil {
		t.Fatal(err)
	}
	var result api.ArrivalAcknowledgeResult
	if err := json.Unmarshal(raw, &result); err != nil || result.FindingID != "finding.one" || !result.Changed {
		t.Fatal(result, err)
	}
}

func startMutationTestServer(t *testing.T, handler Handler) *Server {
	t.Helper()
	server, err := newServer(socketTestDir(t), handler, slog.New(slog.NewTextHandler(io.Discard, nil)), verifyPeer)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = server.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		_ = server.Close()
	})
	return server
}

func TestDeviceLabelRoundTrip(t *testing.T) {
	server := startMutationTestServer(t, &mutationTestHandler{})
	labelValue := "Living Room TV"
	result, err := NewClient(server.stateDir).CallWithParams(context.Background(), api.MethodDeviceLabel, api.DeviceLabelParams{
		DeviceID: "device.one",
		Label:    &labelValue,
	})
	if err != nil {
		t.Fatal(err)
	}
	var label api.DeviceLabelResult
	if err := json.Unmarshal(result, &label); err != nil {
		t.Fatal(err)
	}
	if label.DeviceID != "device.one" || label.UserLabel != "Living Room TV" || !label.Changed {
		t.Fatalf("unexpected label result: %+v", label)
	}
}

func TestReadMethodsRejectUnexpectedParams(t *testing.T) {
	server := startMutationTestServer(t, &mutationTestHandler{})
	_, err := NewClient(server.stateDir).CallWithParams(context.Background(), api.MethodStatus, map[string]string{"ignored": "no"})
	if err == nil || !strings.Contains(err.Error(), "invalid_request") {
		t.Fatalf("read params error = %v", err)
	}
}

func TestDeviceLabelRejectsMissingAndUnknownParams(t *testing.T) {
	server := startMutationTestServer(t, &mutationTestHandler{})
	client := NewClient(server.stateDir)
	for name, params := range map[string]any{
		"missing params": nil,
		"missing label":  map[string]any{"device_id": "device.one"},
		"unknown":        map[string]any{"device_id": "device.one", "label": "TV", "extra": true},
	} {
		t.Run(name, func(t *testing.T) {
			var err error
			if params == nil {
				_, err = client.Call(context.Background(), api.MethodDeviceLabel)
			} else {
				_, err = client.CallWithParams(context.Background(), api.MethodDeviceLabel, params)
			}
			if err == nil || !strings.Contains(err.Error(), "invalid_request") {
				t.Fatalf("params error = %v", err)
			}
		})
	}
}

func TestDeviceLabelMapsSafeHandlerErrors(t *testing.T) {
	labelValue := "TV"
	for name, test := range map[string]struct {
		handlerErr error
		want       string
	}{
		"invalid":   {handlerErr: ErrInvalidMutation, want: "invalid_request"},
		"not found": {handlerErr: ErrMutationTargetNotFound, want: "not_found"},
		"internal":  {handlerErr: context.DeadlineExceeded, want: "internal_error"},
	} {
		t.Run(name, func(t *testing.T) {
			server := startMutationTestServer(t, &mutationTestHandler{labelErr: test.handlerErr})
			_, err := NewClient(server.stateDir).CallWithParams(context.Background(), api.MethodDeviceLabel, api.DeviceLabelParams{
				DeviceID: "device.one",
				Label:    &labelValue,
			})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("handler error = %v", err)
			}
		})
	}
}

func TestRequestRejectsUnknownTopLevelFields(t *testing.T) {
	server := startMutationTestServer(t, &mutationTestHandler{})
	secret, err := loadSessionSecret(server.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("unix", server.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	payload := fmt.Sprintf("{\"version\":1,\"id\":\"x\",\"method\":\"status\",\"auth\":%q,\"surprise\":true}\n", secret)
	if _, err := conn.Write([]byte(payload)); err != nil {
		t.Fatal(err)
	}
	var response api.Response
	if err := json.NewDecoder(conn).Decode(&response); err != nil {
		t.Fatal(err)
	}
	if response.Error == nil || response.Error.Code != "invalid_request" {
		t.Fatalf("unknown top-level field was accepted: %+v", response)
	}
}
