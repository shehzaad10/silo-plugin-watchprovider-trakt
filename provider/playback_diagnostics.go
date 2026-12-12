package provider

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"strings"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

// Diagnostics retain only a random process-local HMAC key. Correlations survive
// retries within this process, but cannot be linked across process restarts.
type playbackDiagnostics struct {
	logger *slog.Logger
	key    [32]byte
}

type playbackTraceKey struct{}
type playbackTrace struct {
	event, session string
	operation      pluginv1.WatchSyncOperation
}

// WithPlaybackDiagnostics enables opt-in, allowlisted playback tracing.
// Nil selects server stderr. Repeated enablement retains correlations.
// Existing warning diagnostics and all playback decisions remain independent.
func (s *Server) WithPlaybackDiagnostics(logger *slog.Logger) *Server {
	if logger == nil {
		logger = playbackLogger(os.Stderr)
	}
	d := &playbackDiagnostics{logger: logger}
	_, _ = rand.Read(d.key[:])
	if !s.playback.CompareAndSwap(nil, d) {
		return s
	}
	logger.Info("Trakt playback diagnostics enabled", "plugin", capabilityID, "stage", "enabled", "schema", 1)
	return s
}

// go-plugin recognizes hclog's reserved keys and fixed microsecond timestamp.
// Ordinary slog JSON is otherwise treated as unlevelled debug output.
func playbackLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) == 0 {
			switch a.Key {
			case slog.TimeKey:
				return slog.String("@timestamp", a.Value.Time().Format("2006-01-02T15:04:05.000000Z07:00"))
			case slog.LevelKey:
				return slog.String("@level", strings.ToLower(a.Value.String()))
			case slog.MessageKey:
				a.Key = "@message"
			}
		}
		return a
	}}))
}

func isPlayback(event *pluginv1.WatchSyncEvent) bool {
	switch event.GetOperation() {
	case pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START,
		pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_PAUSE,
		pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP:
		return true
	}
	return false
}

func (d *playbackDiagnostics) hash(domain, value string) string {
	if value == "" {
		return ""
	}
	h := hmac.New(sha256.New, d.key[:])
	_, _ = io.WriteString(h, domain+"\x00"+value)
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Server) playbackContext(ctx context.Context, event *pluginv1.WatchSyncEvent) context.Context {
	d := s.playback.Load()
	if d == nil || !isPlayback(event) {
		return ctx
	}
	return context.WithValue(ctx, playbackTraceKey{}, playbackTrace{
		event: d.hash("event", event.GetEventId()), session: d.hash("session", event.GetPlaybackSessionId()), operation: event.GetOperation(),
	})
}

// Only internal fixed strings, enums, numbers and projected identifiers may be
// passed here. Never pass faults, errors, paths, configuration or media objects.
func (s *Server) playbackLog(ctx context.Context, stage string, fields ...any) {
	d := s.playback.Load()
	if d == nil {
		return
	}
	trace, ok := ctx.Value(playbackTraceKey{}).(playbackTrace)
	if !ok {
		return
	}
	attrs := []any{"plugin", capabilityID, "schema", 1, "stage", stage, "event_hash", trace.event, "session_hash", trace.session, "operation", trace.operation.String()}
	d.logger.InfoContext(ctx, "Trakt playback diagnostic", append(attrs, fields...)...)
}

func diagnosticNumber(n float64) any {
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return "non_finite"
	}
	return n
}

// Invalid identifier strings are classified, never copied to logs. Public
// numeric catalogue IDs remain readable so mappings can be compared safely.
func diagnosticIDs(ids map[string]string) []any {
	var fields []any
	for _, key := range []string{"trakt", "tvdb", "tmdb"} {
		n, valid := positiveScrobbleID(ids, key)
		state := "absent"
		if !valid {
			state = "invalid"
		} else if n > 0 {
			state = "present"
			fields = append(fields, key, n)
		}
		fields = append(fields, key+"_state", state)
	}
	// IMDb is free text in the contract; record presence without echoing it.
	return append(fields, "imdb_present", ids["imdb"] != "")
}

func (s *Server) diagnoseIncoming(ctx context.Context, events []*pluginv1.WatchSyncEvent) {
	if s.playback.Load() == nil {
		return
	}
	for _, event := range events {
		if !isPlayback(event) {
			continue
		}
		media := event.GetMedia()
		s.playbackLog(s.playbackContext(ctx, event), "incoming",
			"media_type", media.GetMediaType().String(), "media_present", media != nil,
			"episode_ids", slog.GroupValue(toAttrs(diagnosticIDs(media.GetExternalIds()))...),
			"series_ids", slog.GroupValue(toAttrs(diagnosticIDs(media.GetSeriesExternalIds()))...),
			"season", media.GetSeasonNumber(), "episode", media.GetEpisodeNumber(),
			"position_seconds", diagnosticNumber(event.GetPositionSeconds()), "duration_seconds", diagnosticNumber(event.GetDurationSeconds()),
			"completion_percent", diagnosticNumber(event.GetCompletionPercent()), "completed", event.GetCompleted())
	}
}

func toAttrs(fields []any) []slog.Attr {
	attrs := make([]slog.Attr, 0, len(fields)/2)
	for i := 0; i < len(fields); i += 2 {
		attrs = append(attrs, slog.Any(fields[i].(string), fields[i+1]))
	}
	return attrs
}

func (s *Server) diagnoseSelected(ctx context.Context, payload map[string]any) {
	if s.playback.Load() == nil {
		return
	}
	fields := []any{"progress", diagnosticNumber(payload["progress"].(float64))}
	if episode, ok := payload["episode"].(map[string]any); ok {
		ids, _ := episode["ids"].(map[string]int)
		for _, key := range []string{"trakt", "tvdb", "tmdb"} {
			if n := ids[key]; n > 0 {
				fields = append(fields, key, n)
			}
		}
	}
	s.playbackLog(ctx, "selected", fields...)
}

func (s *Server) diagnoseHTTP(ctx context.Context, stage, method, path string, status int, header http.Header, fault *pluginv1.WatchSyncFault) {
	if s.playback.Load() == nil {
		return
	}
	// Route classes are constants, not raw URLs containing IDs or IMDb text.
	route := "lookup"
	if method == http.MethodPost {
		switch path {
		case "/scrobble/start":
			route = "scrobble_start"
		case "/scrobble/pause":
			route = "scrobble_pause"
		case "/scrobble/stop":
			route = "scrobble_stop"
		default:
			return
		}
	} else if strings.HasPrefix(path, "/search/") {
		route = "id_lookup"
	} else if strings.Contains(path, "/episodes/") {
		route = "episode_lookup"
	} else if strings.HasPrefix(path, "/shows/") {
		route = "show_lookup"
	}
	fields := []any{"route", route, "http_status", status, "fault_code", fault.GetCode().String()}
	if status == http.StatusTooManyRequests {
		fields = append(fields, "rate_limit_source", "upstream")
	} else if status == 0 && fault.GetCode() == pluginv1.WatchSyncFaultCode_WATCH_SYNC_FAULT_CODE_RATE_LIMITED {
		fields = append(fields, "rate_limit_source", "local")
	}
	if wait, ok := parseRetryAfter(header.Get("Retry-After"), s.clock()); ok {
		fields = append(fields, "retry_after_seconds", wait.Seconds())
	}
	// Project only bounded numbers and documented bucket names. Raw header
	// text, reset strings and unknown fields never enter logs.
	var bucket struct {
		Name      string `json:"name"`
		Period    int    `json:"period"`
		Limit     int    `json:"limit"`
		Remaining int    `json:"remaining"`
	}
	raw := header.Get("X-Ratelimit")
	if len(raw) <= 1024 && json.Unmarshal([]byte(raw), &bucket) == nil && bucket.Period > 0 && bucket.Period <= 86400 && bucket.Limit > 0 && bucket.Limit <= 1000000000 && bucket.Remaining >= 0 && bucket.Remaining <= bucket.Limit {
		switch bucket.Name {
		case "AUTHED_API_POST_LIMIT", "AUTHED_API_GET_LIMIT", "UNAUTHED_API_GET_LIMIT":
			fields = append(fields, "rate_limit_bucket", bucket.Name, "rate_limit_period", bucket.Period, "rate_limit_total", bucket.Limit, "rate_limit_remaining", bucket.Remaining)
		}
	}
	for _, key := range []string{"X-Pagination-Page", "X-Pagination-Page-Count", "X-Pagination-Item-Count", "X-Pagination-Limit"} {
		n, valid := scrobbleHeaderInt(header, key)
		fields = append(fields, key, n, key+"_valid", valid)
	}
	s.playbackLog(ctx, stage, fields...)
}

func (s *Server) diagnoseScrobbleOutcome(ctx context.Context, response scrobbleResponse, decoded, validated, recorded bool) {
	if s.playback.Load() == nil {
		return
	}
	fields := []any{"decoded", decoded, "response_validated", validated, "completion_confirmed", validated && recorded}
	if decoded {
		action := "unknown"
		switch response.Action {
		case "start", "pause", "scrobble":
			action = response.Action
		}
		fields = append(fields, "action", action, "history_id_present", response.ID != nil, "history_id_positive", response.ID != nil && *response.ID > 0)
		if response.Progress != nil {
			fields = append(fields, "returned_progress", diagnosticNumber(*response.Progress))
		}
	}
	s.playbackLog(ctx, "scrobble_outcome", fields...)
}

func (s *Server) diagnoseReturned(ctx context.Context, status int, fault *pluginv1.WatchSyncFault, show *traktShow, episode *traktEpisode) {
	if s.playback.Load() == nil {
		return
	}
	fields := []any{"http_status", status, "decoded", fault == nil, "show_present", show != nil, "episode_present", episode != nil}
	if fault == nil { // A partial decode must never be presented as authoritative.
		if show != nil {
			fields = append(fields, "show_trakt", show.IDs.Trakt, "show_tvdb", show.IDs.TVDB, "show_tmdb", show.IDs.TMDB)
		}
		if episode != nil {
			fields = append(fields, "episode_trakt", episode.IDs.Trakt, "episode_tvdb", episode.IDs.TVDB, "episode_tmdb", episode.IDs.TMDB, "season", episode.Season, "episode", episode.Number)
		}
	}
	s.playbackLog(ctx, "returned_identity", fields...)
}

func (s *Server) diagnoseLookupIdentity(ctx context.Context, show *traktShow, episode *traktEpisode) {
	if s.playback.Load() == nil {
		return
	}
	if show != nil {
		s.playbackLog(ctx, "lookup_show", "trakt", show.IDs.Trakt, "tvdb", show.IDs.TVDB, "tmdb", show.IDs.TMDB)
	}
	if episode != nil {
		s.playbackLog(ctx, "lookup_episode", "trakt", episode.IDs.Trakt, "tvdb", episode.IDs.TVDB, "tmdb", episode.IDs.TMDB,
			"season", episode.Season, "episode", episode.Number)
	}
}

func (s *Server) diagnoseResults(ctx context.Context, events []*pluginv1.WatchSyncEvent, response *pluginv1.WatchSyncApplyEventsResponse) {
	if s.playback.Load() == nil {
		return
	}
	for i, event := range events {
		if !isPlayback(event) {
			continue
		}
		status, fault := "no_response", response.GetFault()
		if fault != nil {
			status = "batch_fault" // Host ignores all individual results in this case.
		} else if i < len(response.GetResults()) {
			status = response.Results[i].GetStatus().String()
			fault = response.Results[i].GetFault()
		}
		s.playbackLog(s.playbackContext(ctx, event), "result", "status", status, "fault_code", fault.GetCode().String())
	}
}

// SetPlaybackDiagnostics applies the optional installation setting.
func (s *Server) SetPlaybackDiagnostics(enabled bool) {
	if enabled {
		s.WithPlaybackDiagnostics(nil)
	} else {
		s.playback.Store(nil)
	}
}
