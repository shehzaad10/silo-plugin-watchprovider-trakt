package provider

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

// Catalogue IDs supplied by the user; responses remain offline fixtures.
func TestKardashiansEmptyEpisodeLookup(t *testing.T) {
	for _, variant := range []string{"tmdb match", "both empty", "conflicting direct", "conflicting scoped", "wrong show", "wrong numbers", "no episode corroboration", "ambiguous", "partial pagination", "all empty no show"} {
		t.Run(variant, func(t *testing.T) {
			var routes []string
			posts := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				routes = append(routes, r.URL.Path)
				switch r.URL.Path {
				case "/search/tvdb/12016209":
					if variant == "partial pagination" {
						w.Header().Set("X-Pagination-Page", "1")
					}
					writePlaybackFixture(t, w, r, `[]`)
				case "/search/tmdb/7818338":
					switch variant {
					case "both empty", "all empty no show":
						writePlaybackFixture(t, w, r, `[]`)
					case "ambiguous":
						writePlaybackFixture(t, w, r, `[{"type":"episode"},{"type":"episode"}]`)
					case "conflicting direct":
						writePlaybackFixture(t, w, r, `[{"type":"episode","episode":{"season":8,"number":1,"ids":{"trakt":14505835,"tvdb":999,"tmdb":7818338}}}]`)
					default:
						writePlaybackFixture(t, w, r, `[{"type":"episode","episode":{"season":8,"number":1,"ids":{"trakt":14505835,"tmdb":7818338}}}]`)
					}
				case "/search/tmdb/154521":
					tvdb := 414093
					if variant == "wrong show" {
						tvdb = 999
					}
					writePlaybackFixture(t, w, r, `[{"type":"show","show":{"ids":{"trakt":10,"tvdb":%d,"tmdb":154521}}}]`, tvdb)
				case "/shows/10/seasons/8/episodes/1":
					tvdb, tmdb, number := 0, 7818338, 1
					if variant == "conflicting scoped" {
						tvdb = 999
					}
					if variant == "no episode corroboration" {
						tmdb = 0
					}
					if variant == "wrong numbers" {
						number = 2
					}
					writePlaybackFixture(t, w, r, `{"season":8,"number":%d,"ids":{"trakt":14505835,"tvdb":%d,"tmdb":%d}}`, number, tvdb, tmdb)
				case "/scrobble/start", "/scrobble/stop":
					posts++
					var body map[string]any
					decodeBody(t, r, &body)
					if jsonString(body["episode"]) != `{"ids":{"trakt":14505835}}` || body["show"] != nil {
						t.Errorf("payload = %s", jsonString(body))
					}
					writePlaybackFixture(t, w, r, `{"episode":{"ids":{"trakt":14505835}}}`)
				default:
					t.Errorf("unexpected route %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer upstream.Close()
			server, _ := newTestServer(t, upstream)
			event := canonicalFixtureEvent()
			event.Operation = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START
			event.Media.ExternalIds = map[string]string{"tvdb": "12016209", "tmdb": "7818338"}
			event.Media.SeriesExternalIds = map[string]string{"tvdb": "414093", "tmdb": "154521"}
			event.Media.SeasonNumber, event.Media.EpisodeNumber = 8, 1
			if variant == "all empty no show" {
				event.Media.SeriesExternalIds = nil
			}
			response := applyEvents(t, server, event)
			got := statuses(t, response, event)[event.EventId]
			wantRoutes := []string{"/search/tvdb/12016209", "/search/tmdb/7818338"}
			switch variant {
			case "partial pagination":
				wantRoutes = wantRoutes[:1]
			case "conflicting direct", "ambiguous", "all empty no show":
			default:
				wantRoutes = append(wantRoutes, "/search/tmdb/154521")
				if variant != "wrong show" {
					wantRoutes = append(wantRoutes, "/shows/10/seasons/8/episodes/1")
				}
			}
			if variant == "tmdb match" || variant == "both empty" {
				wantRoutes = append(wantRoutes, "/scrobble/start")
				event.Operation = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP
				stopResponse := applyEvents(t, server, event)
				if statuses(t, stopResponse, event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
					t.Fatalf("stop=%v", stopResponse)
				}
				wantRoutes = append(wantRoutes, "/scrobble/stop")
				if got != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED || posts != 2 {
					t.Fatalf("status=%v posts=%d fault=%v", got, posts, response.Results[0].GetFault())
				}
			} else if got == pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED || posts != 0 {
				t.Fatalf("unsafe status=%v posts=%d", got, posts)
			}
			if variant == "all empty no show" && response.Results[0].GetFault().GetCode() == pluginv1.WatchSyncFaultCode_WATCH_SYNC_FAULT_CODE_TEMPORARY {
				t.Fatal("definitive no-match classified temporary")
			}
			if !reflect.DeepEqual(routes, wantRoutes) {
				t.Fatalf("routes=%v want=%v", routes, wantRoutes)
			}
		})
	}
}
