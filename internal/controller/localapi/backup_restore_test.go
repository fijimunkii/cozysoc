package localapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
)

type restoreTestHandler struct {
	testHandler
	mu       sync.Mutex
	previews [][]byte
	applies  [][]byte
	bounded  bool
	err      error
}

func (h *restoreTestHandler) record(ctx context.Context, data []byte, apply bool) (api.BackupRestoreResult, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	deadline, ok := ctx.Deadline()
	h.bounded = ok && time.Until(deadline) <= backupRestoreTimeout
	mode := "preview"
	if apply {
		h.applies = append(h.applies, bytes.Clone(data))
		mode = "applied"
	} else {
		h.previews = append(h.previews, bytes.Clone(data))
	}
	return api.BackupRestoreResult{SchemaVersion: 1, Mode: mode}, h.err
}

func (h *restoreTestHandler) PreviewBackupRestore(ctx context.Context, data []byte) (api.BackupRestoreResult, error) {
	return h.record(ctx, data, false)
}

func (h *restoreTestHandler) ApplyBackupRestore(ctx context.Context, data []byte) (api.BackupRestoreResult, error) {
	return h.record(ctx, data, true)
}

func (h *restoreTestHandler) calls() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.previews) + len(h.applies)
}

// rawRestoreCall sends one request line with the given params, then body,
// then closes the sending half, and returns the response error code.
func rawRestoreCall(t *testing.T, s *Server, method, auth string, params json.RawMessage, body []byte) *api.Error {
	t.Helper()
	if auth == "" {
		secret, err := loadSessionSecret(s.stateDir)
		if err != nil {
			t.Fatal(err)
		}
		auth = secret
	}
	conn, err := net.Dial("unix", s.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	request := api.Request{Version: api.Version, ID: "test", Method: method, Auth: auth, Params: params}
	if err := json.NewEncoder(conn).Encode(request); err != nil {
		t.Fatal(err)
	}
	_, _ = conn.Write(body)
	_ = conn.(*net.UnixConn).CloseWrite()
	var response api.Response
	if err := json.NewDecoder(conn).Decode(&response); err != nil {
		t.Fatal(err)
	}
	return response.Error
}

func TestBackupRestoreReadsExactlyTheAnnouncedFile(t *testing.T) {
	h := &restoreTestHandler{}
	s := startMutationTestServer(t, h)
	client := NewClient(s.stateDir)
	ctx := context.Background()
	// Larger than the pre-authentication request bound and the bufio buffer,
	// with newlines, as a real backup file is.
	file := bytes.Repeat([]byte("{\n  \"x\": 1\n}\n"), 2*maxRequestBytes/13)
	for _, method := range []string{api.MethodBackupRestorePreview, api.MethodBackupRestoreApply} {
		raw, err := client.CallBackupRestore(ctx, method, file)
		if err != nil {
			t.Fatal(method, err)
		}
		var result api.BackupRestoreResult
		if err := json.Unmarshal(raw, &result); err != nil || result.SchemaVersion != 1 {
			t.Fatal(method, string(raw), err)
		}
	}
	if len(h.previews) != 1 || len(h.applies) != 1 || !bytes.Equal(h.previews[0], file) || !bytes.Equal(h.applies[0], file) || !h.bounded {
		t.Fatalf("handler got previews=%d applies=%d bounded=%v", len(h.previews), len(h.applies), h.bounded)
	}

	// A file of exactly the bound is accepted.
	maximal := bytes.Repeat([]byte("a"), api.BackupMaxFileBytes)
	if _, err := client.CallBackupRestore(ctx, api.MethodBackupRestorePreview, maximal); err != nil {
		t.Fatal("maximal file", err)
	}
	if _, err := client.CallBackupRestore(ctx, api.MethodBackupRestorePreview, append(maximal, 'a')); err == nil {
		t.Fatal("client sent an oversize file")
	}
	if _, err := client.CallBackupRestore(ctx, api.MethodBackupExport, file); err == nil {
		t.Fatal("client sent a file to another method")
	}
}

func TestBackupRestoreTakesExactParamsAndLength(t *testing.T) {
	h := &restoreTestHandler{}
	s := startMutationTestServer(t, h)
	body := []byte("0123456789")
	for _, params := range []string{
		`null`, `{}`, `[]`, `"10"`, `{"file_bytes":"10"}`, `{"file_bytes":10.5}`, `{"file_bytes":1e1}`, `{"file_bytes":0}`, `{"file_bytes":-10}`,
		fmt.Sprintf(`{"file_bytes":%d}`, api.BackupMaxFileBytes+1), `{"file_bytes":10,"apply":true}`, `{"File_Bytes":10}`,
		`{"file_bytes":10,"file_bytes":10}`, `{"file_bytes":null}`,
	} {
		if e := rawRestoreCall(t, s, api.MethodBackupRestorePreview, "", json.RawMessage(params), body); e == nil || e.Code != "invalid_request" {
			t.Fatalf("params %s accepted: %+v", params, e)
		}
	}
	if e := rawRestoreCall(t, s, api.MethodBackupRestoreApply, "", nil, body); e == nil || e.Code != "invalid_request" {
		t.Fatal("absent params accepted", e)
	}
	// The body must be exactly the announced length.
	for _, announced := range []int{9, 11} {
		params := json.RawMessage(fmt.Sprintf(`{"file_bytes":%d}`, announced))
		if e := rawRestoreCall(t, s, api.MethodBackupRestoreApply, "", params, body); e == nil || e.Code != "invalid_request" {
			t.Fatalf("length %d accepted: %+v", announced, e)
		}
	}
	if h.calls() != 0 {
		t.Fatal("invalid requests reached the handler")
	}
	if e := rawRestoreCall(t, s, api.MethodBackupRestorePreview, "", json.RawMessage(`{"file_bytes":10}`), body); e != nil {
		t.Fatal("exact request refused", e)
	}
	if h.calls() != 1 || !bytes.Equal(h.previews[0], body) {
		t.Fatal("exact request did not reach the handler")
	}
}

func TestBackupRestoreRequiresAuthenticationAndVerifiedPeer(t *testing.T) {
	h := &restoreTestHandler{}
	s := startMutationTestServer(t, h)
	params := json.RawMessage(`{"file_bytes":2}`)
	for _, method := range []string{api.MethodBackupRestorePreview, api.MethodBackupRestoreApply} {
		if e := rawRestoreCall(t, s, method, "wrong", params, []byte("{}")); e == nil || e.Code != "unauthorized" {
			t.Fatal("restore before authentication", method, e)
		}
	}
	unverified, err := newServer(socketTestDir(t), h, nil, func(net.Conn) (PeerIdentity, error) { return PeerIdentity{UID: os.Geteuid(), Verified: false}, nil })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = unverified.Serve(ctx) }()
	defer func() { cancel(); _ = unverified.Close(); <-done }()
	for _, method := range []string{api.MethodBackupRestorePreview, api.MethodBackupRestoreApply} {
		if _, err := NewClient(unverified.stateDir).CallBackupRestore(context.Background(), method, []byte("{}")); err == nil || !strings.Contains(err.Error(), "unauthorized") {
			t.Fatal("unverified identity accepted", method, err)
		}
	}
	if h.calls() != 0 {
		t.Fatal("unauthenticated requests reached the handler")
	}
}

func TestBackupRestoreErrorsAreGeneric(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{fmt.Errorf("%w: label Living room TV 02:00:00:00:00:01", ErrInvalidMutation), "invalid_request"},
		{fmt.Errorf("%w: Living room TV", ErrMutationPrecondition), "precondition_failed"},
		{errors.New("Living room TV 02:00:00:00:00:01 example.com"), "unavailable"},
	} {
		h := &restoreTestHandler{err: tc.err}
		s := startMutationTestServer(t, h)
		_, err := NewClient(s.stateDir).CallBackupRestore(context.Background(), api.MethodBackupRestoreApply, []byte("{}"))
		var response *ResponseError
		if !errors.As(err, &response) || response.Code != tc.code || !strings.Contains(response.Message, "nothing was restored") ||
			strings.Contains(err.Error(), "Living room") || strings.Contains(err.Error(), "02:00") || strings.Contains(err.Error(), "example.com") {
			t.Fatalf("error %v leaked or misclassified: %v", tc.err, err)
		}
	}
}

func TestBackupRestoreUnavailableWithoutHandler(t *testing.T) {
	s := startMutationTestServer(t, testHandler{})
	if _, err := NewClient(s.stateDir).CallBackupRestore(context.Background(), api.MethodBackupRestorePreview, []byte("{}")); err == nil || !strings.Contains(err.Error(), "method_not_found") {
		t.Fatal("restore without handler", err)
	}
}
