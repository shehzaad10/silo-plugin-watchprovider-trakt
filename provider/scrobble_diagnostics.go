package provider

import (
	"context"
	"log/slog"
	"os"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

func defaultScrobbleLogger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(os.Stderr, nil))
}

// Only fixed reasons, enum operations and HTTP status are logged. Never pass
// events, credentials, response bodies or raw transport errors to this helper.
func (s *Server) scrobbleDiagnostic(ctx context.Context, level slog.Level, operation pluginv1.WatchSyncOperation, status int, reason string) {
	logger := s.logger
	if logger == nil {
		logger = defaultScrobbleLogger()
	}
	logger.Log(ctx, level, "Trakt scrobble HTTP success acknowledged; identity verification concern requires investigation",
		"plugin", "trakt", "operation", operation.String(), "http_status", status, "reason", reason)
}

func (s *Server) scrobbleTransportDiagnostic(ctx context.Context, level slog.Level, path string) {
	operation := "unknown"
	switch path {
	case "/scrobble/start":
		operation = "start"
	case "/scrobble/pause":
		operation = "pause"
	case "/scrobble/stop":
		operation = "stop"
	}
	logger := s.logger
	if logger == nil {
		logger = defaultScrobbleLogger()
	}
	logger.Log(ctx, level, "Trakt scrobble delivery unknown; host recovery may duplicate a play",
		"plugin", "trakt", "operation", operation, "reason", "delivery_unknown")
}
