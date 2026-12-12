package provider

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

// All Trakt IDs below are synthetic fixtures, not verified live mappings.
func TestCanonicalCatalogueLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name, tvdb, tmdb, showTVDB, showTMDB string
		season, number                       int32
		missingTVDB                          bool
	}{
		{"Peppa Pig", "332222", "475788", "fixture-show-tvdb", "fixture-show-tmdb", 1, 29, false},
		{"The Kardashians", "12016209", "7818338", "414093", "154521", 8, 1, true},
		{"Friends", "fixture-episode-tvdb", "fixture-episode-tmdb", "79168", "1668", 1, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Unknown catalogue IDs remain synthetic rather than asserting live facts.
			if strings.HasPrefix(tc.tvdb, "fixture") {
				tc.tvdb, tc.tmdb = "123", "456"
			}
			if strings.HasPrefix(tc.showTVDB, "fixture") {
				tc.showTVDB, tc.showTMDB = "999", "888"
			}
			for _, enabled := range []bool{false, true} {
				reads, posts := 0, 0
				var routes []string
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					routes = append(routes, r.Method+" "+r.URL.Path)
					if r.Method == http.MethodPost {
						posts++
						var body map[string]any
						decodeBody(t, r, &body)
						if jsonString(body["episode"]) != `{"ids":{"trakt":20}}` || body["show"] != nil || body["progress"] != float64(90) {
							t.Errorf("unsafe payload: %s", jsonString(body))
						}
						writePlaybackFixture(t, w, r, `{"episode":{"ids":{"trakt":20}}}`)
						return
					}
					reads++
					setScrobblePagination(w)
					switch r.URL.Path {
					case "/search/tvdb/" + tc.tvdb:
						if r.URL.Query().Get("type") != "episode" {
							t.Error("missing episode filter")
						}
						if tc.missingTVDB {
							w.Header().Set("X-Pagination-Item-Count", "0")
							writePlaybackFixture(t, w, r, `[]`)
							return
						}
						writePlaybackFixture(t, w, r, `[{"type":"episode","episode":{"season":%d,"number":%d,"ids":{"trakt":20,"tvdb":%s,"tmdb":%s}}}]`, tc.season, tc.number, tc.tvdb, tc.tmdb)
					case "/search/tmdb/" + tc.tmdb:
						if r.URL.Query().Get("type") != "episode" {
							t.Error("missing episode filter")
						}
						writePlaybackFixture(t, w, r, `[{"type":"episode","episode":{"season":%d,"number":%d,"ids":{"trakt":20,"tmdb":%s}}}]`, tc.season, tc.number, tc.tmdb)
					case "/search/tmdb/" + tc.showTMDB:
						if r.URL.Query().Get("type") != "show" {
							t.Error("missing show filter")
						}
						writePlaybackFixture(t, w, r, `[{"type":"show","show":{"ids":{"trakt":10,"tvdb":%s,"tmdb":%s}}}]`, tc.showTVDB, tc.showTMDB)
					case fmt.Sprintf("/shows/10/seasons/%d/episodes/%d", tc.season, tc.number):
						tvdb := tc.tvdb
						if tc.missingTVDB {
							tvdb = "0"
						}
						writePlaybackFixture(t, w, r, `{"season":%d,"number":%d,"ids":{"trakt":20,"tvdb":%s,"tmdb":%s}}`, tc.season, tc.number, tvdb, tc.tmdb)
					default:
						t.Errorf("unexpected lookup %s", r.URL)
						http.NotFound(w, r)
					}
				}))
				server, _ := newTestServer(t, upstream)
				server.writes = newCredentialLimiter(time.Nanosecond, 100)
				server.pages = newCredentialLimiter(time.Nanosecond, 100)
				var logs bytes.Buffer
				if enabled {
					server.WithPlaybackDiagnostics(playbackLogger(&logs))
				}
				for _, op := range []pluginv1.WatchSyncOperation{pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START, pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_PAUSE, pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP} {
					event := canonicalFixtureEvent()
					event.EventId = op.String()
					event.Operation = op
					event.Media.ExternalIds = map[string]string{"tvdb": tc.tvdb, "tmdb": tc.tmdb}
					event.Media.SeriesExternalIds = map[string]string{"tvdb": tc.showTVDB, "tmdb": tc.showTMDB}
					event.Media.SeasonNumber, event.Media.EpisodeNumber = tc.season, tc.number
					if got := statuses(t, applyEvents(t, server, event), event)[event.EventId]; got != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
						t.Fatalf("status=%v", got)
					}
				}
				upstream.Close()
				wantReads := 3
				if tc.missingTVDB {
					wantReads = 4
				}
				if reads != wantReads || posts != 3 {
					t.Fatalf("reads/posts=%d/%d routes=%v", reads, posts, routes)
				}
				if enabled {
					records := playbackRecords(t, &logs)
					if len(stageRecords(records, "selected")) != 3 || len(stageRecords(records, "returned_identity")) != 3 {
						t.Fatal("missing diagnostics")
					}
				}
			}
		})
	}
}

func canonicalFixtureEvent() *pluginv1.WatchSyncEvent {
	return &pluginv1.WatchSyncEvent{EventId: "canonical", WatchHistoryId: "canonical-history", Completed: true, Operation: pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, PositionSeconds: 1080, DurationSeconds: 1200,
		Media: &pluginv1.WatchSyncMedia{MediaType: pluginv1.WatchSyncMediaType_WATCH_SYNC_MEDIA_TYPE_EPISODE, ExternalIds: map[string]string{"tvdb": "12016209", "tmdb": "7818338"}, SeriesExternalIds: map[string]string{"tvdb": "414093", "tmdb": "154521"}, SeasonNumber: 8, EpisodeNumber: 1}}
}

func TestCanonicalResolutionSafety(t *testing.T) {
	validCandidate := `[{"type":"episode","episode":{"season":8,"number":1,"ids":{"trakt":20,"tmdb":7818338}}}]`
	validShow := `[{"type":"show","show":{"ids":{"trakt":10,"tvdb":414093,"tmdb":154521}}}]`
	validEpisode := `{"season":8,"number":1,"ids":{"trakt":20,"tmdb":7818338}}`
	for _, tc := range []struct {
		name, candidate, show, episode string
		lookupStatus                   int
		pagination                     string
		own                            map[string]string
		want                           bool
	}{
		{name: "missing TVDB corroborated", want: true},
		{name: "TVDB HTTP 404 fallback", lookupStatus: 404, want: true},
		{name: "both searches empty show corroborates TMDB", candidate: `[]`, want: true},
		{name: "no episode IDs show and numbers", own: map[string]string{}, want: true},
		{name: "provider numbering differs", candidate: `[{"type":"episode","episode":{"season":9,"number":2,"ids":{"trakt":20,"tmdb":7818338}}}]`, episode: `{"season":9,"number":2,"ids":{"trakt":20,"tmdb":7818338}}`, want: true},
		{name: "Cops S01E01 wrong show", show: `[{"type":"show","show":{"ids":{"trakt":10,"tvdb":74975,"tmdb":154521}}}]`},
		{name: "Cops same numbers wrong canonical episode", episode: `{"season":8,"number":1,"ids":{"trakt":999,"tmdb":7818338}}`},
		{name: "conflicting TVDB", candidate: `[{"type":"episode","episode":{"ids":{"trakt":20,"tvdb":999,"tmdb":7818338}}}]`},
		{name: "conflicting TMDB", candidate: `[{"type":"episode","episode":{"ids":{"trakt":20,"tmdb":456}}}]`},
		{name: "conflicting show Trakt", own: map[string]string{"trakt": "21", "tmdb": "7818338"}},
		{name: "missing queried ID", candidate: `[{"type":"episode","episode":{"ids":{"trakt":20}}}]`},
		{name: "missing canonical ID", candidate: `[{"type":"episode","episode":{"ids":{"tmdb":7818338}}}]`},
		{name: "ambiguous episodes", candidate: `[{"type":"episode"},{"type":"episode"}]`},
		{name: "wrong type", candidate: `[{"type":"show","episode":{"ids":{"trakt":20,"tmdb":7818338}}}]`},
		{name: "missing pagination", pagination: "missing"},
		{name: "additional page", pagination: "multiple"},
		{name: "malformed pagination", pagination: "malformed"},
		{name: "malformed JSON", candidate: `[{`},
		{name: "null JSON", candidate: `null`},
		{name: "ambiguous shows", show: `[{"type":"show"},{"type":"show"}]`},
		{name: "missing show corroboration", show: `[{"type":"show","show":{"ids":{"trakt":10,"tmdb":154521}}}]`},
		{name: "missing episode numbers", episode: `{"ids":{"trakt":20,"tmdb":7818338}}`},
		{name: "wrong episode number", episode: `{"season":8,"number":2,"ids":{"trakt":20,"tmdb":7818338}}`},
		{name: "wrong season", episode: `{"season":1,"number":1,"ids":{"trakt":20,"tmdb":7818338}}`},
		{name: "missing episode corroboration", candidate: `[]`, episode: `{"season":8,"number":1,"ids":{"trakt":20}}`},
		{name: "conflicting scoped TVDB", episode: `{"season":8,"number":1,"ids":{"trakt":20,"tvdb":999,"tmdb":7818338}}`},
		{name: "API unauthorized", lookupStatus: 401},
		{name: "API forbidden", lookupStatus: 403},
		{name: "API unavailable", lookupStatus: 503},
		{name: "API rate limited", lookupStatus: 429},
		{name: "invalid TMDB", own: map[string]string{"tvdb": "12016209", "tmdb": "bad"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			posts := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					posts++
					writePlaybackFixture(t, w, r, `{"episode":{"ids":{"trakt":20}}}`)
					return
				}
				setScrobblePagination(w)
				if tc.lookupStatus != 0 && r.URL.Path == "/search/tvdb/12016209" {
					w.Header().Set("Retry-After", "300")
					w.WriteHeader(tc.lookupStatus)
					return
				}
				switch {
				case strings.HasPrefix(r.URL.Path, "/search/tvdb/12016209"):
					w.Header().Set("X-Pagination-Item-Count", "0")
					writePlaybackFixture(t, w, r, `[]`)
				case strings.HasPrefix(r.URL.Path, "/search/tmdb/7818338"), strings.HasPrefix(r.URL.Path, "/search/trakt/"):
					body := tc.candidate
					if body == "" {
						body = validCandidate
					}
					if body == `[]` {
						w.Header().Set("X-Pagination-Item-Count", "0")
					}
					switch tc.pagination {
					case "missing":
						w.Header().Del("X-Pagination-Page")
					case "multiple":
						w.Header().Set("X-Pagination-Page-Count", "2")
					case "malformed":
						w.Header().Set("X-Pagination-Page-Count", "bad")
					}
					writePlaybackFixture(t, w, r, "%s", body)
				case r.URL.Path == "/search/tmdb/154521":
					body := tc.show
					if body == "" {
						body = validShow
					}
					writePlaybackFixture(t, w, r, "%s", body)
				case strings.HasPrefix(r.URL.Path, "/shows/10/seasons/"):
					body := tc.episode
					if body == "" {
						body = validEpisode
					}
					writePlaybackFixture(t, w, r, "%s", body)
				default:
					t.Errorf("unexpected GET %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer upstream.Close()
			server, _ := newTestServer(t, upstream)
			server.pages = newCredentialLimiter(time.Nanosecond, 100)
			event := canonicalFixtureEvent()
			if tc.own != nil {
				event.Media.ExternalIds = tc.own
			}
			response := applyEvents(t, server, event)
			if tc.want {
				if posts != 1 || response.GetResults()[0].GetStatus() != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
					t.Fatalf("posts=%d response=%v", posts, response)
				}
			} else if posts != 0 {
				t.Fatalf("unsafe POST: %v", response)
			}
		})
	}
}

func TestCanonicalPostDoesNotTryAlternativeIdentity(t *testing.T) {
	for _, status := range []int{201, 404, 409, 503, 0} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			posts := 0
			server := NewServer(&http.Client{Transport: diagnosticTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodPost {
					t.Errorf("unexpected lookup %s", r.URL)
				}
				posts++
				if status == 0 {
					return nil, fmt.Errorf("fixture transport failure")
				}
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"episode":`)), Request: r}, nil
			})}, "test")
			event := canonicalFixtureEvent()
			primeVerifiedScrobble(t, server, event)
			response := applyEvents(t, server, event)
			if posts != 1 {
				t.Fatalf("posts=%d response=%v", posts, response)
			}
			if status == 404 {
				c := &apiClient{server: server, token: testAccessToken, app: appConfig{clientID: testClientID, clientSecret: testClientSecret}}
				calls := 0
				c.cachedScrobbleIDs(context.Background(), event.Media, func() (map[string]int, *pluginv1.WatchSyncFault) { calls++; return map[string]int{"trakt": 21}, nil })
				if calls != 1 {
					t.Fatal("404 retained stale resolution")
				}
			}
		})
	}
}

func TestCanonicalDirectIdentityWithoutShow(t *testing.T) {
	for _, own := range []map[string]string{{"tvdb": "123"}, {"tmdb": "456"}, {"trakt": "20"}} {
		t.Run(jsonString(own), func(t *testing.T) {
			requests := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				setScrobblePagination(w)
				writePlaybackFixture(t, w, r, `[{"type":"episode","episode":{"ids":{"trakt":20,"tvdb":123,"tmdb":456}}}]`)
			}))
			defer upstream.Close()
			server, _ := newTestServer(t, upstream)
			event := canonicalFixtureEvent()
			event.Media.ExternalIds = own
			event.Media.SeriesExternalIds = nil
			event.Media.SeasonNumber = 0
			event.Media.EpisodeNumber = 0
			c := &apiClient{server: server}
			payload, fault := scrobblePayload(context.Background(), c, event, time.Now())
			if fault != nil || !reflect.DeepEqual(payload["episode"], map[string]any{"ids": map[string]int{"trakt": 20}}) || requests != 1 {
				t.Fatalf("payload=%v fault=%v requests=%d", payload, fault, requests)
			}
		})
	}
}

func TestCanonicalShowScopedAPIFailuresDoNotWrite(t *testing.T) {
	for _, stage := range []string{"show", "episode"} {
		for _, status := range []int{401, 403, 404, 429, 503, 200} {
			t.Run(fmt.Sprintf("%s/%d", stage, status), func(t *testing.T) {
				posts, failures := 0, 0
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodPost {
						posts++
						t.Error("unexpected POST")
						return
					}
					setScrobblePagination(w)
					isShow := r.URL.Path == "/search/tmdb/154521"
					isEpisode := strings.HasPrefix(r.URL.Path, "/shows/")
					if (stage == "show" && isShow) || (stage == "episode" && isEpisode) {
						failures++
						w.Header().Set("Retry-After", "300")
						w.WriteHeader(status)
						if status == 200 {
							_, _ = io.WriteString(w, `{`)
						}
						return
					}
					switch {
					case r.URL.Path == "/search/tvdb/12016209":
						writePlaybackFixture(t, w, r, `[{"type":"episode","episode":{"ids":{"trakt":20,"tvdb":12016209,"tmdb":7818338}}}]`)
					case isShow:
						writePlaybackFixture(t, w, r, `[{"type":"show","show":{"ids":{"trakt":10,"tvdb":414093,"tmdb":154521}}}]`)
					default:
						t.Errorf("unexpected GET %s", r.URL)
					}
				}))
				defer upstream.Close()
				server, _ := newTestServer(t, upstream)
				server.pages = newCredentialLimiter(time.Nanosecond, 100)
				applyEvents(t, server, canonicalFixtureEvent())
				if posts != 0 || failures != 1 {
					t.Fatalf("posts=%d failures=%d", posts, failures)
				}
			})
		}
	}
}

func TestCanonicalLookupTransportFailureDoesNotWrite(t *testing.T) {
	calls := 0
	server := NewServer(&http.Client{Transport: diagnosticTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != http.MethodGet {
			t.Error("unexpected POST")
		}
		return nil, fmt.Errorf("mock network failure")
	})}, "test")
	event := canonicalFixtureEvent()
	for range 2 {
		if got := statuses(t, applyEvents(t, server, event), event)[event.EventId]; got != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_RETRY {
			t.Fatalf("status=%v", got)
		}
	}
	if calls != 2 {
		t.Fatalf("failed lookup cached or retried internally: %d", calls)
	}
}
