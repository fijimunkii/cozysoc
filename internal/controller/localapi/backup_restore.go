package localapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
)

// backupRestoreTimeout bounds one restore request: reading the file,
// planning and, for apply, the one write transaction.
const backupRestoreTimeout = 15 * time.Second

// BackupRestoreHandler previews or applies a backup restore from the raw file
// bytes. The handler decodes the file with the strict backup decoder; it
// returns an error wrapping ErrInvalidMutation for a refused file and
// ErrMutationPrecondition for low free space.
type BackupRestoreHandler interface {
	PreviewBackupRestore(context.Context, []byte) (api.BackupRestoreResult, error)
	ApplyBackupRestore(context.Context, []byte) (api.BackupRestoreResult, error)
}

// backupRestore runs after the OS-peer, session-secret and API-version checks.
// Params must be exactly {"file_bytes": N} with 1 <= N <= the format's size
// bound. Only then are exactly N more bytes read from the connection, so the
// pre-authentication request bound stays at maxRequestBytes.
func (s *Server) backupRestore(ctx context.Context, conn net.Conn, reader *bufio.Reader, request api.Request) (any, bool) {
	handler, ok := s.handler.(BackupRestoreHandler)
	if !ok {
		s.writeError(conn, request.ID, "method_not_found", "method is not available")
		return nil, false
	}
	var params api.BackupRestoreParams
	if decodeGatewayObject(request.Params, map[string]any{"file_bytes": &params.FileBytes}) != nil ||
		params.FileBytes < 1 || params.FileBytes > api.BackupMaxFileBytes {
		s.writeError(conn, request.ID, "invalid_request", "backup restore takes exactly the file size, at most 4 MiB")
		return nil, false
	}
	_ = conn.SetDeadline(time.Now().Add(backupRestoreTimeout))
	ctx, cancel := context.WithTimeout(ctx, backupRestoreTimeout)
	defer cancel()
	// The bufio reader may already hold the start of the file; it ends at the
	// request bound, after which the rest comes from the connection itself.
	data, err := io.ReadAll(io.LimitReader(io.MultiReader(reader, conn), int64(params.FileBytes)+1))
	if err != nil || len(data) != params.FileBytes {
		s.writeError(conn, request.ID, "invalid_request", "backup file length does not match file_bytes")
		return nil, false
	}
	var result api.BackupRestoreResult
	if request.Method == api.MethodBackupRestoreApply {
		result, err = handler.ApplyBackupRestore(ctx, data)
	} else {
		result, err = handler.PreviewBackupRestore(ctx, data)
	}
	if err != nil {
		switch {
		case errors.Is(err, ErrInvalidMutation):
			s.writeError(conn, request.ID, "invalid_request", "the file is not a valid Cozy SOC backup; nothing was restored")
		case errors.Is(err, ErrMutationPrecondition):
			s.writeError(conn, request.ID, "precondition_failed", "the state directory's disk is low on free space, or its free space cannot be read; nothing was restored")
		default:
			s.logger.Warn("local_api_request_failed", "method", request.Method)
			s.writeError(conn, request.ID, "unavailable", "unable to restore backup; nothing was restored")
		}
		return nil, false
	}
	return result, true
}

// CallBackupRestore sends a restore request line followed by the raw file
// bytes, closes the sending half and reads one response.
func (c *Client) CallBackupRestore(ctx context.Context, method string, file []byte) (json.RawMessage, error) {
	if method != api.MethodBackupRestorePreview && method != api.MethodBackupRestoreApply {
		return nil, fmt.Errorf("unknown backup restore method")
	}
	if len(file) < 1 || len(file) > api.BackupMaxFileBytes {
		return nil, fmt.Errorf("backup file is empty or larger than 4 MiB")
	}
	secret, err := loadSessionSecret(c.stateDir)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: requestTimeout}
	conn, err := dialer.DialContext(ctx, "unix", c.socket)
	if err != nil {
		return nil, fmt.Errorf("connect to controller: %w", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(backupRestoreTimeout + requestTimeout))

	params, err := json.Marshal(api.BackupRestoreParams{FileBytes: len(file)})
	if err != nil {
		return nil, err
	}
	request := api.Request{Version: api.Version, ID: "cli", Method: method, Auth: secret, Params: params}
	if err := json.NewEncoder(conn).Encode(request); err != nil {
		return nil, fmt.Errorf("send controller request: %w", err)
	}
	// A controller that refuses the request line answers without reading the
	// file, so a failed write still reads the answer before reporting.
	_, writeErr := conn.Write(file)
	if writeErr == nil {
		if unix, ok := conn.(*net.UnixConn); ok {
			writeErr = unix.CloseWrite()
		}
	}
	var response api.Response
	if err := json.NewDecoder(conn).Decode(&response); err != nil {
		if writeErr != nil {
			return nil, fmt.Errorf("send backup file: %w", writeErr)
		}
		return nil, fmt.Errorf("read controller response: %w", err)
	}
	if response.Version != api.Version {
		return nil, fmt.Errorf("controller API version mismatch: got %d want %d", response.Version, api.Version)
	}
	if response.Error != nil {
		return nil, &ResponseError{Code: response.Error.Code, Message: response.Error.Message}
	}
	return response.Result, nil
}
