package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

func TestEpisodeScrobbleWireIdentifiers(t *testing.T) {
	for _, tc := range []struct {
		name, tvdb, tmdb, seriesTVDB, seriesTMDB string
		season                                   int32
	}{
		{"Kardashians", "12016209", "7818338", "414093", "154521", 8},
		{"Beerus", "11961083", "6886436", "473154", "312359", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var paths []string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				setScrobblePagination(w)
				paths = append(paths, r.URL.Path)
				if r.Method != http.MethodPost {
					t.Errorf("unexpected method %s", r.Method)
				}
				// Decode the actual wire JSON, preserving keys to detect placeholders and
				// unsupported episode fields that a typed response struct would ignore.
				var got map[string]any
				decodeBody(t, r, &got)
				want := map[string]any{"ids": map[string]any{"tvdb": float64(parseInt(tc.tvdb))}}
				if !reflect.DeepEqual(got["episode"], want) {
					t.Errorf("episode JSON = %#v, want %#v", got["episode"], want)
				}
				if _, exists := got["show"]; exists {
					t.Error("unexpected show fallback")
				}
				writeFixture(t, w, `{"episode":{"ids":{"tvdb":%s}}}`, tc.tvdb)
			}))
			defer upstream.Close()
			server, _ := newTestServer(t, upstream)
			server.writes = newCredentialLimiter(time.Nanosecond, 100)
			for _, op := range []pluginv1.WatchSyncOperation{
				pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START,
				pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_PAUSE,
				pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP,
			} {
				event := &pluginv1.WatchSyncEvent{EventId: op.String(), Operation: op, PositionSeconds: 1100, DurationSeconds: 1200,
					Media: &pluginv1.WatchSyncMedia{MediaType: pluginv1.WatchSyncMediaType_WATCH_SYNC_MEDIA_TYPE_EPISODE, ExternalIds: map[string]string{"tvdb": tc.tvdb, "tmdb": tc.tmdb, "trakt": "0", "imdb": "", "slug": ""},
						SeriesExternalIds: map[string]string{"tvdb": tc.seriesTVDB, "tmdb": tc.seriesTMDB}, SeasonNumber: tc.season, EpisodeNumber: 1}}
				if got := statuses(t, applyEvents(t, server, event), event)[event.EventId]; got != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
					t.Fatalf("status = %v", got)
				}
			}
			if !reflect.DeepEqual(paths, []string{"/scrobble/start", "/scrobble/pause", "/scrobble/stop"}) {
				t.Fatalf("paths = %v", paths)
			}
		})
	}
}

func TestEpisodeScrobbleRejectsUnusableIdentifiersBeforeHTTP(t *testing.T) {
	for _, own := range []map[string]string{
		nil, {}, {"trakt": "0", "tvdb": "0"}, {"tvdb": "-1"}, {"tvdb": "abc"}, {"tvdb": " 123"}, {"tvdb": "1.2"},
		{"tvdb": "9999999999999999999999999999999999"}, {"trakt": "bad", "tvdb": "12016209"}, {"tmdb": "7818338"}, {"imdb": "tt123"},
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
				event := &pluginv1.WatchSyncEvent{EventId: "invalid", Operation: op, Media: &pluginv1.WatchSyncMedia{MediaType: pluginv1.WatchSyncMediaType_WATCH_SYNC_MEDIA_TYPE_EPISODE, ExternalIds: own}}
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
		{"missing pagination", `[{"type":"episode","episode":{"ids":{"trakt":50,"tvdb":12016209}}}]`, false},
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
					writeFixture(t, w, `{"episode":{"ids":{"trakt":50}}}`)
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
				writeFixture(t, w, "%s", tc.body)
			}))
			defer upstream.Close()
			server, _ := newTestServer(t, upstream)
			event := &pluginv1.WatchSyncEvent{EventId: "supported", Operation: pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP,
				Media: &pluginv1.WatchSyncMedia{MediaType: pluginv1.WatchSyncMediaType_WATCH_SYNC_MEDIA_TYPE_EPISODE, ExternalIds: map[string]string{"trakt": "50", "tvdb": "12016209"}}}
			got := statuses(t, applyEvents(t, server, event), event)[event.EventId]
			want := pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_REJECTED
			if tc.name == "missing pagination" || tc.name == "missing TVDB" || tc.name == "additional page" || tc.name == "no match" || tc.name == "multiple" || tc.name == "wrong type" {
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
					writeFixture(t, w, `{"episode":{"ids":{"trakt":20}}}`)
				case r.URL.Path == "/search/tmdb/154521":
					if r.URL.Query().Get("type") != "show" {
						t.Error("missing show filter")
					}
					writeFixture(t, w, "%s", tc.show)
				case r.URL.Path == "/shows/10/seasons/8/episodes/1":
					writeFixture(t, w, "%s", tc.episode)
				default:
					t.Errorf("unexpected lookup %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer upstream.Close()
			server, _ := newTestServer(t, upstream)
			event := &pluginv1.WatchSyncEvent{EventId: "fallback", Operation: pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, PositionSeconds: 1100, DurationSeconds: 1200,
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

func TestEpisodeScrobblePositiveTraktID(t *testing.T) {
	event := &pluginv1.WatchSyncEvent{Media: &pluginv1.WatchSyncMedia{MediaType: pluginv1.WatchSyncMediaType_WATCH_SYNC_MEDIA_TYPE_EPISODE, ExternalIds: map[string]string{"trakt": "50", "tvdb": "0", "tmdb": "7818338", "slug": "", "imdb": ""}}}
	payload, fault := scrobblePayload(context.Background(), nil, event, time.Now())
	if fault != nil {
		t.Fatal(fault)
	}
	if got := jsonString(payload["episode"]); got != `{"ids":{"trakt":50}}` {
		t.Fatalf("JSON = %s", got)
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
			event := &pluginv1.WatchSyncEvent{EventId: "lookup", Operation: pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP,
				Media: &pluginv1.WatchSyncMedia{MediaType: pluginv1.WatchSyncMediaType_WATCH_SYNC_MEDIA_TYPE_EPISODE, ExternalIds: map[string]string{"trakt": "50", "tvdb": "12016209"}}}
			if got := statuses(t, applyEvents(t, server, event), event)[event.EventId]; got != tc.want {
				t.Fatalf("status = %v; want %v", got, tc.want)
			}
		})
	}
}
