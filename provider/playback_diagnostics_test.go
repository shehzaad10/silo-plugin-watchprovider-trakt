package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"google.golang.org/protobuf/proto"
)

func playbackRecords(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	var records []map[string]any
	decoder := json.NewDecoder(bytes.NewReader(logs.Bytes()))
	for {
		var record map[string]any
		if err := decoder.Decode(&record); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if record["@level"] != "info" || record["plugin"] != capabilityID {
			t.Fatalf("not host-compatible JSON: %v", record)
		}
		if _, err := time.Parse("2006-01-02T15:04:05.000000Z07:00", record["@timestamp"].(string)); err != nil {
			t.Fatal(err)
		}
		records = append(records, record)
	}
	return records
}

func stageRecords(records []map[string]any, stage string) []map[string]any {
	var selected []map[string]any
	for _, r := range records {
		if r["stage"] == stage {
			selected = append(selected, r)
		}
	}
	return selected
}

func TestPlaybackDiagnosticsDoNotChangeRequestsOrResults(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"success", `{"episode":{"season":1,"number":2,"ids":{"tvdb":123,"tmdb":456}},"show":{"ids":{"tvdb":999}}}`, 201},
		{"missing", `{}`, 201},
		{"mismatch", `{"episode":{"ids":{"tvdb":987}}}`, 201},
		{"malformed", `{"episode":`, 201},
		{"not_found", `{"private":"secret-response"}`, 404},
		{"duplicate", `{}`, 409},
		{"invalid_progress", `{}`, 422},
		{"unavailable", `{}`, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, operation := range []pluginv1.WatchSyncOperation{
				pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START,
				pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_PAUSE,
				pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP,
			} {
				var baseline *pluginv1.WatchSyncApplyEventsResponse
				var baselineRequests []string
				for _, enabled := range []bool{false, true} {
					var logs, concerns bytes.Buffer
					var requests []string
					upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						body, _ := io.ReadAll(r.Body)
						requests = append(requests, r.Method+" "+r.URL.String()+" "+string(body))
						w.WriteHeader(tc.status)
						_, _ = io.WriteString(w, tc.body)
					}))
					server, _ := newTestServer(t, upstream)
					server.now = func() time.Time { return time.Date(2026, 10, 17, 0, 0, 0, 0, time.UTC) }
					server.WithLogger(playbackLogger(&concerns))
					if enabled {
						server.WithPlaybackDiagnostics(playbackLogger(&logs))
					}
					event := reviewScrobbleEvent()
					event.Operation = operation
					event.EventId, event.PlaybackSessionId = "secret-event", "secret-session"
					event.Media.Title = "secret-title"
					event.Media.ExternalIds["tmdb"] = "456"
					primeVerifiedScrobble(t, server, event)
					response := applyEvents(t, server, event)
					upstream.Close()
					if !enabled {
						baseline, baselineRequests = response, requests
						if logs.Len() != 0 || server.playback.Load() != nil {
							t.Fatal("diagnostics enabled by default")
						}
						continue
					}
					if !proto.Equal(baseline, response) || !reflect.DeepEqual(baselineRequests, requests) {
						t.Fatalf("diagnostics changed behavior: %v / %v; %v / %v", baseline, response, baselineRequests, requests)
					}
					records := playbackRecords(t, &logs)
					for _, stage := range []string{"enabled", "incoming", "selected", "http_attempt", "http_outcome", "returned_identity", "result"} {
						if len(stageRecords(records, stage)) != 1 {
							t.Fatalf("missing or duplicated %s: %s", stage, logs.String())
						}
					}
					selected := stageRecords(records, "selected")[0]
					if selected["trakt"] != float64(20) || selected["tmdb"] != nil {
						t.Fatalf("selected IDs do not describe actual request: %v", selected)
					}
					for _, secret := range []string{"secret-event", "secret-session", "secret-title", "secret-response", testClientID, testClientSecret, testAccessToken, testRefreshToken} {
						if strings.Contains(logs.String(), secret) {
							t.Fatalf("diagnostics leaked %q", secret)
						}
					}
				}
			}
		})
	}
}

func TestPlaybackDiagnosticsLookupRetryAndCache(t *testing.T) {
	var logs bytes.Buffer
	reads, posts := 0, 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			reads++
			if reads == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(429)
				return
			}
			setScrobblePagination(w)
			writeFixture(t, w, `[{"type":"episode","episode":{"ids":{"trakt":20,"tvdb":123},"title":"secret-response"}}]`)
			return
		}
		posts++
		writePlaybackFixture(t, w, r, `{"episode":{"ids":{"trakt":20,"tvdb":123}}}`)
	}))
	defer upstream.Close()
	server, _ := newTestServer(t, upstream)
	server.writes = newCredentialLimiter(time.Nanosecond, 100)
	server.WithPlaybackDiagnostics(playbackLogger(&logs))
	event := reviewScrobbleEvent()
	event.Media.ExternalIds["trakt"] = "20"
	event.Media.SeriesExternalIds = nil
	for range 2 {
		if got := applyEvents(t, server, event); got.GetFault() != nil {
			t.Fatal(got)
		}
	}
	records := playbackRecords(t, &logs)
	if reads != 2 || posts != 1 || len(stageRecords(records, "http_attempt")) != 3 || len(stageRecords(records, "http_outcome")) != 2 || len(stageRecords(records, "lookup_episode")) != 1 {
		t.Fatalf("reads=%d posts=%d logs=%s", reads, posts, logs.String())
	}
	incoming := stageRecords(records, "incoming")
	if incoming[0]["event_hash"] != incoming[1]["event_hash"] || len(incoming[0]["event_hash"].(string)) != 64 {
		t.Fatal("correlation not stable across retries")
	}
	other := NewServer(nil, "test").WithPlaybackDiagnostics(playbackLogger(io.Discard))
	if other.playback.Load().hash("event", event.EventId) == server.playback.Load().hash("event", event.EventId) || server.playback.Load().hash("session", event.EventId) == server.playback.Load().hash("event", event.EventId) {
		t.Fatal("correlations not isolated by process/domain")
	}
}

func TestPlaybackDiagnosticsEarlyFaultsAndTransport(t *testing.T) {
	for _, mode := range []string{"invalid_id", "missing_media", "missing_event", "auth", "transport", "rate_limit", "non_finite"} {
		t.Run(mode, func(t *testing.T) {
			var logs bytes.Buffer
			calls := 0
			server := NewServer(&http.Client{Transport: diagnosticTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if mode == "rate_limit" {
					return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"300"}}, Body: io.NopCloser(strings.NewReader("secret-body"))}, nil
				}
				return nil, errors.New("secret-error secret-url secret-token")
			})}, "test").WithLogger(playbackLogger(io.Discard)).WithPlaybackDiagnostics(playbackLogger(&logs))
			event := reviewScrobbleEvent()
			switch mode {
			case "invalid_id":
				event.Media.ExternalIds["tvdb"] = "secret-id"
			case "missing_media":
				event.Media = nil
			case "missing_event":
				event.EventId = ""
			case "non_finite":
				event.PositionSeconds = math.Inf(1)
			}
			req := &pluginv1.WatchSyncApplyEventsRequest{Context: authContext(testAccessToken), Events: []*pluginv1.WatchSyncEvent{event}}
			if mode == "auth" {
				req.Context.CapabilityId = "wrong"
			}
			response, err := server.ApplyEvents(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			records := playbackRecords(t, &logs)
			result := stageRecords(records, "result")
			if len(result) != 1 || len(stageRecords(records, "incoming")) != 1 {
				t.Fatalf("missing lifecycle records: %s", logs.String())
			}
			if mode == "auth" || mode == "rate_limit" {
				if response.GetFault() == nil || result[0]["status"] != "batch_fault" {
					t.Fatalf("batch fault hidden: %s", logs.String())
				}
			}
			if mode != "transport" && mode != "rate_limit" && calls != 0 {
				t.Fatal("early failure dispatched")
			}
			for _, secret := range []string{"secret-id", "secret-error", "secret-url", "secret-token", "secret-body", testAccessToken} {
				if strings.Contains(logs.String(), secret) {
					t.Fatalf("private value leaked: %q", secret)
				}
			}
		})
	}
}

func TestPlaybackDiagnosticFieldAllowlist(t *testing.T) {
	var logs bytes.Buffer
	server := NewServer(nil, "test").WithPlaybackDiagnostics(playbackLogger(&logs))
	event := reviewScrobbleEvent()
	event.EventId, event.PlaybackSessionId, event.WatchHistoryId = "private-event", "private-session", "private-history"
	event.Media.Title, event.Media.SeriesTitle = "private-title", "private-series"
	event.Media.ExternalIds = map[string]string{"tvdb": "123", "tmdb": "private-malformed", "imdb": "private-imdb", "unknown": "private-unknown"}
	server.diagnoseIncoming(context.Background(), []*pluginv1.WatchSyncEvent{event})
	ctx := server.playbackContext(context.Background(), event)
	server.diagnoseHTTP(ctx, "http_outcome", http.MethodGet, "/search/imdb/private-path", 404,
		http.Header{"X-Pagination-Page": {"private-header"}, "Authorization": {"private-token"}}, permanentFault("private-fault"))
	server.diagnoseReturned(ctx, 201, nil, &traktShow{Title: "private-show", IDs: traktIDs{TVDB: 999, IMDb: "private-imdb"}}, &traktEpisode{Title: "private-episode", IDs: traktIDs{TVDB: 123, Slug: "private-slug"}})
	server.diagnoseResults(context.Background(), []*pluginv1.WatchSyncEvent{event}, &pluginv1.WatchSyncApplyEventsResponse{Fault: permanentFault("private-fault")})
	allowed := strings.Fields("@timestamp @level @message plugin schema stage event_hash session_hash operation media_type media_present episode_ids series_ids season episode position_seconds duration_seconds completion_percent completed route http_status fault_code X-Pagination-Page X-Pagination-Page_valid X-Pagination-Page-Count X-Pagination-Page-Count_valid X-Pagination-Item-Count X-Pagination-Item-Count_valid X-Pagination-Limit X-Pagination-Limit_valid decoded show_present episode_present show_trakt show_tvdb show_tmdb episode_trakt episode_tvdb episode_tmdb status rate_limit_source retry_after_seconds rate_limit_bucket rate_limit_period rate_limit_total rate_limit_remaining response_validated completion_confirmed action history_id_present history_id_positive returned_progress")
	allow := make(map[string]bool)
	for _, key := range allowed {
		allow[key] = true
	}
	for _, record := range playbackRecords(t, &logs) {
		for key, value := range record {
			if !allow[key] {
				t.Fatalf("unapproved field: %s", key)
			}
			if key == "episode_ids" || key == "series_ids" {
				for nested := range value.(map[string]any) {
					switch nested {
					case "trakt", "tvdb", "tmdb", "trakt_state", "tvdb_state", "tmdb_state", "imdb_present":
					default:
						t.Fatalf("unapproved identifier field: %s", nested)
					}
				}
			}
		}
	}
	if strings.Contains(logs.String(), "private-") {
		t.Fatalf("untrusted string escaped projection: %s", logs.String())
	}
	logs.Reset()
	nonPlayback := movieEvent("private-event", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_MARK_WATCHED, nil)
	server.diagnoseIncoming(context.Background(), []*pluginv1.WatchSyncEvent{nonPlayback})
	server.diagnoseResults(context.Background(), []*pluginv1.WatchSyncEvent{nonPlayback}, nil)
	if logs.Len() != 0 {
		t.Fatal("non-playback event traced")
	}
}

func TestPlaybackDiagnosticsReportBatchOverrideAndBudget(t *testing.T) {
	for _, budget := range []bool{false, true} {
		t.Run(map[bool]string{false: "batch_override", true: "budget"}[budget], func(t *testing.T) {
			var logs bytes.Buffer
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if calls == 2 {
					w.Header().Set("Retry-After", "300")
					w.WriteHeader(429)
					return
				}
				writePlaybackFixture(t, w, r, `{"episode":{"ids":{"tvdb":123}}}`)
			}))
			defer upstream.Close()
			server, _ := newTestServer(t, upstream)
			server.WithPlaybackDiagnostics(playbackLogger(&logs))
			server.writes = newCredentialLimiter(time.Nanosecond, 100)
			start := time.Now()
			server.now = func() time.Time {
				if budget && calls > 0 {
					return start.Add(time.Hour)
				}
				return start
			}
			first, second := reviewScrobbleEvent(), reviewScrobbleEvent()
			first.EventId, second.EventId = "first", "second"
			first.WatchHistoryId, second.WatchHistoryId = "first-viewing", "second-viewing"
			primeVerifiedScrobble(t, server, first)
			primeVerifiedScrobble(t, server, second)
			response := applyEvents(t, server, first, second)
			results := stageRecords(playbackRecords(t, &logs), "result")
			if len(results) != 2 {
				t.Fatal("missing per-event result")
			}
			if budget {
				if calls != 1 || results[0]["status"] != "WATCH_SYNC_APPLY_STATUS_APPLIED" || results[1]["status"] != "WATCH_SYNC_APPLY_STATUS_RETRY" || response.Fault != nil {
					t.Fatalf("budget reporting incorrect: %v", results)
				}
			} else if calls != 2 || response.Fault == nil || results[0]["status"] != "batch_fault" || results[1]["status"] != "batch_fault" {
				t.Fatalf("earlier success incorrectly reported as committed: %v", results)
			}
		})
	}
}

func TestPlaybackDiagnosticsConfigurationLifecycle(t *testing.T) {
	server := NewServer(nil, "test")
	if server.playback.Load() != nil {
		t.Fatal("enabled by default")
	}
	var logs bytes.Buffer
	server.WithPlaybackDiagnostics(playbackLogger(&logs))
	first := server.playback.Load()
	server.SetPlaybackDiagnostics(true)
	if server.playback.Load() != first {
		t.Fatal("reconfiguration replaced correlation key")
	}
	server.SetPlaybackDiagnostics(false)
	if server.playback.Load() != nil {
		t.Fatal("disable did not clear diagnostics")
	}
	event := &pluginv1.WatchSyncEvent{Operation: pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START}
	before := logs.Len()
	server.diagnoseIncoming(context.Background(), []*pluginv1.WatchSyncEvent{event})
	if logs.Len() != before {
		t.Fatal("disabled diagnostics emitted records")
	}
	server.WithPlaybackDiagnostics(playbackLogger(&logs))
	if server.playback.Load() == first {
		t.Fatal("re-enable retained old correlation key")
	}
}

func TestPlaybackDiagnosticsConcurrentConfiguration(t *testing.T) {
	server := NewServer(nil, "test")
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				server.WithPlaybackDiagnostics(playbackLogger(io.Discard))
				event := &pluginv1.WatchSyncEvent{Operation: pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START}
				server.diagnoseIncoming(context.Background(), []*pluginv1.WatchSyncEvent{event})
				server.SetPlaybackDiagnostics(false)
			}
		}()
	}
	wg.Wait()
}
