package localapi

import (
	"context"
	"encoding/json"
	"net"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
)

// BackupExportHandler returns a complete cozysoc-backup document. The result
// holds device labels and hardware addresses, so the method is native-only and
// requires a verified OS peer.
type BackupExportHandler interface {
	ExportBackup(context.Context) (json.RawMessage, error)
}

// backupExport runs after the OS-peer, session-secret and API-version checks.
// Params must be exactly an empty object: nothing about the export is chosen
// by the caller.
func (s *Server) backupExport(ctx context.Context, conn net.Conn, request api.Request) (any, bool) {
	handler, ok := s.handler.(BackupExportHandler)
	if !ok {
		s.writeError(conn, request.ID, "method_not_found", "method is not available")
		return nil, false
	}
	if decodeGatewayObject(request.Params, map[string]any{}) != nil {
		s.writeError(conn, request.ID, "invalid_request", "backup export takes an empty params object")
		return nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	document, err := handler.ExportBackup(ctx)
	if err != nil || !json.Valid(document) {
		s.logger.Warn("local_api_request_failed", "method", api.MethodBackupExport)
		s.writeError(conn, request.ID, "unavailable", "unable to export backup")
		return nil, false
	}
	return document, true
}
