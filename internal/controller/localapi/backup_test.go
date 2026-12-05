package localapi

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
)

type backupTestHandler struct {
	testHandler
	calls    atomic.Int32
	bounded  atomic.Bool
	document json.RawMessage
	err      error
}

func (h *backupTestHandler) ExportBackup(ctx context.Context) (json.RawMessage, error) {
	h.calls.Add(1)
	deadline, ok := ctx.Deadline()
	h.bounded.Store(ok && time.Until(deadline) <= requestTimeout)
	return h.document, h.err
}

func TestBackupExportTakesExactlyEmptyParams(t *testing.T) {
	h := &backupTestHandler{document: json.RawMessage(`{"format": "cozysoc-backup"}`)}
	s := startMutationTestServer(t, h)
	client := NewClient(s.stateDir)
	ctx := context.Background()
	raw, err := client.CallWithParams(ctx, api.MethodBackupExport, struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"format":"cozysoc-backup"}` || h.calls.Load() != 1 || !h.bounded.Load() {
		t.Fatalf("export result %s calls=%d", raw, h.calls.Load())
	}
	for _, params := range []string{`null`, `[]`, `""`, `{"scope_id":"scope.home"}`, `{"include_credentials":true}`, `{"path":"/tmp/x"}`, `{"":1}`} {
		if _, err := client.CallWithParams(ctx, api.MethodBackupExport, json.RawMessage(params)); err == nil || !strings.Contains(err.Error(), "invalid_request") {
			t.Fatalf("params %s accepted: %v", params, err)
		}
	}
	if _, err := client.Call(ctx, api.MethodBackupExport); err == nil || !strings.Contains(err.Error(), "invalid_request") {
		t.Fatal("absent params accepted", err)
	}
	if h.calls.Load() != 1 {
		t.Fatal("invalid parameters reached the handler")
	}
	for _, method := range []string{"backup.restore", "backup.import", "backup.export-all"} {
		if _, err := client.CallWithParams(ctx, method, struct{}{}); err == nil || !strings.Contains(err.Error(), "method_not_found") {
			t.Fatal("unexpected backup method", method, err)
		}
	}
}

func TestBackupExportErrorsDoNotLeakContent(t *testing.T) {
	for _, h := range []*backupTestHandler{
		{err: errors.New("Living room TV 02:00:00:00:00:01")},
		{document: json.RawMessage(`{"label":"Living room TV"`)},
	} {
		s := startMutationTestServer(t, h)
		_, err := NewClient(s.stateDir).CallWithParams(context.Background(), api.MethodBackupExport, struct{}{})
		if err == nil || !strings.Contains(err.Error(), "unavailable") || strings.Contains(err.Error(), "Living room") || strings.Contains(err.Error(), "02:00") {
			t.Fatal("export error leaked content", err)
		}
	}
}

func TestBackupExportRequiresAuthenticationAndVerifiedPeer(t *testing.T) {
	h := &backupTestHandler{document: json.RawMessage(`{}`)}
	s := startMutationTestServer(t, h)
	conn, err := net.Dial("unix", s.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	if err := json.NewEncoder(conn).Encode(api.Request{Version: api.Version, ID: "test", Method: api.MethodBackupExport, Auth: "wrong", Params: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	var response api.Response
	err = json.NewDecoder(conn).Decode(&response)
	conn.Close()
	if err != nil || response.Error == nil || response.Error.Code != "unauthorized" || h.calls.Load() != 0 {
		t.Fatal("export before authentication", err)
	}

	unverified, err := newServer(socketTestDir(t), h, nil, func(net.Conn) (PeerIdentity, error) { return PeerIdentity{UID: os.Geteuid(), Verified: false}, nil })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = unverified.Serve(ctx) }()
	defer func() { cancel(); _ = unverified.Close(); <-done }()
	if _, err := NewClient(unverified.stateDir).CallWithParams(context.Background(), api.MethodBackupExport, struct{}{}); err == nil || !strings.Contains(err.Error(), "unauthorized") || h.calls.Load() != 0 {
		t.Fatal("unverified identity accepted", err)
	}
}

func TestBackupExportUnavailableWithoutHandler(t *testing.T) {
	s := startMutationTestServer(t, testHandler{})
	if _, err := NewClient(s.stateDir).CallWithParams(context.Background(), api.MethodBackupExport, struct{}{}); err == nil || !strings.Contains(err.Error(), "method_not_found") {
		t.Fatal("export without handler", err)
	}
}
