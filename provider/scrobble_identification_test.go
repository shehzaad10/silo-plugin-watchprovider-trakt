package provider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

func TestEpisodeScrobbleRejectsUnusableIdentifiersBeforeHTTP(t *testing.T) {
	for _, own := range []map[string]string{
		nil, {}, {"trakt": "0", "tvdb": "0"}, {"tvdb": "-1"}, {"tvdb": "abc"}, {"tvdb": " 123"}, {"tvdb": "1.2"},
		{"tvdb": "9999999999999999999999999999999999"}, {"trakt": "bad", "tvdb": "12016209"}, {"tmdb": "bad"}, {"imdb": "tt123"},
	} {
		t.Run(jsonString(own), func(t *testing.T) {
			for _, op := range []pluginv1.WatchSyncOperation{pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START, pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_PAUSE, pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP} {
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					setScrobblePagination(w)
					t.Errorf("unexpected HTTP %s %s", r.Method, r.URL.Path)
					http.Error(w, "unexpected", 500)
				}))
				defer upstream.Close()
				server, _ := newTestServer(t, upstream)
				event := &pluginv1.WatchSyncEvent{EventId: "invalid", DurationSeconds: 1200, Operation: op, Media: &pluginv1.WatchSyncMedia{MediaType: pluginv1.WatchSyncMediaType_WATCH_SYNC_MEDIA_TYPE_EPISODE, ExternalIds: own}}
				if got := statuses(t, applyEvents(t, server, event), event)[event.EventId]; got != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_REJECTED {
					t.Fatalf("status = %v", got)
				}
			}
		})
	}
}

func jsonString(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestEpisodeScrobbleSupportedIDsMustAgree(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{"agree", `[{"type":"episode","episode":{"ids":{"trakt":50,"tvdb":12016209}}}]`, true},
		{"conflict", `[{"type":"episode","episode":{"ids":{"trakt":50,"tvdb":11961083}}}]`, false},
		{"missing TVDB", `[{"type":"episode","episode":{"ids":{"trakt":50}}}]`, false},
		{"wrong type", `[{"type":"show","episode":{"ids":{"trakt":50,"tvdb":12016209}}}]`, false},
		{"multiple", `[{"type":"episode"},{"type":"episode"}]`, false},
		{"no match", `[]`, false},
		{"additional page", `[{"type":"episode","episode":{"ids":{"trakt":50,"tvdb":12016209}}}]`, false},
		{"missing pagination", `[{"type":"episode","episode":{"ids":{"trakt":50,"tvdb":12016209}}}]`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writes := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				setScrobblePagination(w)
				if r.Method == http.MethodPost {
					writes++
					var got map[string]any
					decodeBody(t, r, &got)
					if jsonString(got["episode"]) != `{"ids":{"trakt":50}}` {
						t.Errorf("wire JSON = %s", jsonString(got))
					}
					writePlaybackFixture(t, w, r, `{"episode":{"ids":{"trakt":50}}}`)
					return
				}
				if r.Method != http.MethodGet || r.URL.Path != "/search/trakt/50" || r.URL.Query().Get("type") != "episode" {
					t.Errorf("lookup = %s %s", r.Method, r.URL)
				}
				if tc.name == "missing pagination" {
					for _, key := range []string{"X-Pagination-Page", "X-Pagination-Page-Count", "X-Pagination-Item-Count", "X-Pagination-Limit"} {
						w.Header().Del(key)
					}
				}
				if tc.name == "additional page" {
					w.Header().Set("X-Pagination-Page-Count", "2")
				}
				writePlaybackFixture(t, w, r, "%s", tc.body)
			}))
			defer upstream.Close()
			server, _ := newTestServer(t, upstream)
			event := &pluginv1.WatchSyncEvent{EventId: "supported", DurationSeconds: 1200, Operation: pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP,
				Media: &pluginv1.WatchSyncMedia{MediaType: pluginv1.WatchSyncMediaType_WATCH_SYNC_MEDIA_TYPE_EPISODE, ExternalIds: map[string]string{"trakt": "50", "tvdb": "12016209"}}}
			got := statuses(t, applyEvents(t, server, event), event)[event.EventId]
			want := pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_REJECTED
			if tc.name == "missing TVDB" || tc.name == "additional page" || tc.name == "no match" || tc.name == "multiple" || tc.name == "wrong type" {
				want = pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_RETRY
			}
			wantWrites := 0
			if tc.ok {
				want = pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED
				wantWrites = 1
			}
			if got != want || writes != wantWrites {
				t.Fatalf("status=%v writes=%d; want %v/%d", got, writes, want, wantWrites)
			}
		})
	}
}

func TestEpisodeScrobbleVerifiedShowFallback(t *testing.T) {
	for _, tc := range []struct {
		name, show, episode string
		season              int32
		ok                  bool
	}{
		{"verified", `[{"type":"show","show":{"ids":{"trakt":10,"tmdb":154521,"tvdb":414093}}}]`, `{"season":8,"number":1,"ids":{"trakt":20,"tmdb":7818338}}`, 8, true},
		{"conflicting series", `[{"type":"show","show":{"ids":{"trakt":10,"tmdb":154521,"tvdb":999}}}]`, `{}`, 8, false},
		{"missing series identifier", `[{"type":"show","show":{"ids":{"trakt":10,"tmdb":154521}}}]`, `{}`, 8, false},
		{"multiple shows", `[{"type":"show"},{"type":"show"}]`, `{}`, 8, false},
		{"wrong episode", `[{"type":"show","show":{"ids":{"trakt":10,"tmdb":154521,"tvdb":414093}}}]`, `{"season":8,"number":2,"ids":{"trakt":20,"tmdb":7818338}}`, 8, false},
		{"conflicting episode TMDB", `[{"type":"show","show":{"ids":{"trakt":10,"tmdb":154521,"tvdb":414093}}}]`, `{"season":8,"number":1,"ids":{"trakt":20,"tmdb":6886436}}`, 8, false},
		{"missing episode numbers", `[{"type":"show","show":{"ids":{"trakt":10,"tmdb":154521,"tvdb":414093}}}]`, `{"ids":{"trakt":20,"tmdb":7818338}}`, 8, false},
		{"missing episode identity", `[{"type":"show","show":{"ids":{"trakt":10,"tmdb":154521,"tvdb":414093}}}]`, `{"season":8,"number":1}`, 8, false},
		{"negative season", `[]`, `{}`, -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writes := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				setScrobblePagination(w)
				switch {
				case r.Method == http.MethodPost:
					writes++
					var got map[string]any
					decodeBody(t, r, &got)
					if jsonString(got["episode"]) != `{"ids":{"trakt":20}}` || got["show"] != nil {
						t.Errorf("wire JSON = %s", jsonString(got))
					}
					writePlaybackFixture(t, w, r, `{"episode":{"ids":{"trakt":20}}}`)
				case r.URL.Path == "/search/tmdb/7818338":
					w.Header().Set("X-Pagination-Item-Count", "0")
					writePlaybackFixture(t, w, r, `[]`)
				case r.URL.Path == "/search/tmdb/154521":
					if r.URL.Query().Get("type") != "show" {
						t.Error("missing show filter")
					}
					writePlaybackFixture(t, w, r, "%s", tc.show)
				case r.URL.Path == "/shows/10/seasons/8/episodes/1":
					writePlaybackFixture(t, w, r, "%s", tc.episode)
				default:
					t.Errorf("unexpected lookup %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer upstream.Close()
			server, _ := newTestServer(t, upstream)
			event := &pluginv1.WatchSyncEvent{EventId: "fallback", WatchHistoryId: "fallback-viewing", Operation: pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, PositionSeconds: 1100, DurationSeconds: 1200,
				Media: &pluginv1.WatchSyncMedia{MediaType: pluginv1.WatchSyncMediaType_WATCH_SYNC_MEDIA_TYPE_EPISODE, ExternalIds: map[string]string{"tmdb": "7818338"}, SeriesExternalIds: map[string]string{"tmdb": "154521", "tvdb": "414093"}, SeasonNumber: tc.season, EpisodeNumber: 1}}
			got := statuses(t, applyEvents(t, server, event), event)[event.EventId]
			want := pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_REJECTED
			wantWrites := 0
			if tc.ok {
				want = pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED
				wantWrites = 1
			}
			if tc.name == "missing episode numbers" || tc.name == "missing series identifier" || tc.name == "missing episode identity" || tc.name == "multiple shows" {
				want = pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_RETRY
			}
			if got != want || writes != wantWrites {
				t.Fatalf("status=%v writes=%d; want %v/%d", got, writes, want, wantWrites)
			}
		})
	}
}

func TestEpisodeScrobbleLookupFailureDoesNotWrite(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		want       pluginv1.WatchSyncApplyStatus
	}{
		{"unavailable", `{}`, http.StatusServiceUnavailable, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_RETRY},
		{"missing", `{}`, http.StatusNotFound, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_REJECTED},
		{"malformed", `[{`, http.StatusOK, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_RETRY},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				setScrobblePagination(w)
				if r.Method != http.MethodGet {
					t.Errorf("lookup failure issued %s", r.Method)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer upstream.Close()
			server, _ := newTestServer(t, upstream)
			event := &pluginv1.WatchSyncEvent{EventId: "lookup", DurationSeconds: 1200, Operation: pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP,
				Media: &pluginv1.WatchSyncMedia{MediaType: pluginv1.WatchSyncMediaType_WATCH_SYNC_MEDIA_TYPE_EPISODE, ExternalIds: map[string]string{"trakt": "50", "tvdb": "12016209"}}}
			if got := statuses(t, applyEvents(t, server, event), event)[event.EventId]; got != tc.want {
				t.Fatalf("status = %v; want %v", got, tc.want)
			}
		})
	}
}
