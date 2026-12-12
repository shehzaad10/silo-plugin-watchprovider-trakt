package provider

import (
	"net/http"
	"net/http/httptest"
	"testing"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

// ID lookups can return a short result without any pagination headers.
// Still require independent show membership and reject unsafe identities.
func TestPeppaScrobbleWithoutPaginationHeaders(t *testing.T) {
	for _, variant := range []string{"valid", "ambiguous", "conflicting episode", "wrong show", "scoped mismatch", "partial pagination"} {
		t.Run(variant, func(t *testing.T) {
			var routes []string
			posts := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				routes = append(routes, r.Method+" "+r.URL.Path)
				switch r.URL.Path {
				case "/search/tvdb/332222":
					if r.URL.Query().Get("type") != "episode" || r.URL.Query().Get("page") != "1" || r.URL.Query().Get("limit") != "2" {
						t.Errorf("lookup query = %s", r.URL.RawQuery)
					}
					body := `[{"type":"episode","episode":{"season":1,"number":29,"ids":{"trakt":483799,"tvdb":332222,"tmdb":475788}}}]`
					if variant == "ambiguous" {
						body = `[{"type":"episode"},{"type":"episode"}]`
					}
					if variant == "conflicting episode" {
						body = `[{"type":"episode","episode":{"season":1,"number":29,"ids":{"trakt":483799,"tvdb":332222,"tmdb":999}}}]`
					}
					if variant == "partial pagination" {
						w.Header().Set("X-Pagination-Page", "1")
					}
					writePlaybackFixture(t, w, r, "%s", body)
				case "/search/tmdb/12225":
					tvdb := 79222
					if variant == "wrong show" {
						tvdb = 74975
					}
					writePlaybackFixture(t, w, r, `[{"type":"show","show":{"ids":{"trakt":10,"tvdb":%d,"tmdb":12225}}}]`, tvdb)
				case "/shows/10/seasons/1/episodes/29":
					id := 483799
					if variant == "scoped mismatch" {
						id = 999
					}
					writePlaybackFixture(t, w, r, `{"season":1,"number":29,"ids":{"trakt":%d,"tvdb":332222,"tmdb":475788}}`, id)
				case "/scrobble/start", "/scrobble/stop":
					posts++
					if r.Method != http.MethodPost {
						t.Errorf("method = %s", r.Method)
					}
					var body map[string]any
					decodeBody(t, r, &body)
					if jsonString(body["episode"]) != `{"ids":{"trakt":483799}}` || body["show"] != nil {
						t.Errorf("payload = %s", jsonString(body))
					}
					if r.URL.Path == "/scrobble/start" {
						w.WriteHeader(http.StatusCreated)
						writeFixture(t, w, `{"action":"start","progress":90,"id":0,"show":{"ids":{"tvdb":79222,"tmdb":12225}},"episode":{"season":1,"number":29,"ids":{"trakt":483799,"tvdb":332222,"tmdb":475788}}}`)
					} else {
						writePlaybackFixture(t, w, r, `{"episode":{"ids":{"trakt":483799}}}`)
					}
				default:
					t.Errorf("unexpected request %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer upstream.Close()
			server, _ := newTestServer(t, upstream)
			event := canonicalFixtureEvent()
			event.Operation = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START
			event.Media.ExternalIds = map[string]string{"tvdb": "332222", "tmdb": "475788"}
			event.Media.SeriesExternalIds = map[string]string{"tvdb": "79222", "tmdb": "12225"}
			event.Media.SeasonNumber, event.Media.EpisodeNumber = 1, 29
			response := applyEvents(t, server, event)
			got := statuses(t, response, event)[event.EventId]
			if variant == "valid" {
				event.Operation = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP
				stopResponse := applyEvents(t, server, event)
				if statuses(t, stopResponse, event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
					t.Fatalf("stop=%v", stopResponse)
				}
				if got != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED || posts != 2 || len(routes) != 5 {
					t.Fatalf("status=%v posts=%d routes=%v fault=%v", got, posts, routes, response.Results[0].GetFault())
				}
			} else if posts != 0 || got == pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
				t.Fatalf("unsafe status=%v posts=%d", got, posts)
			}
		})
	}
}
