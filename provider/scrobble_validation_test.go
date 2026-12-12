package provider

import (
	"net/http"
	"net/http/httptest"
	"testing"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

func TestScrobbleValidatesTheIdentitySent(t *testing.T) {
	for _, tc := range []struct {
		name           string
		own, series    map[string]string
		season, number int32
		response       string
		want           pluginv1.WatchSyncApplyStatus
	}{
		{"matching episode conflicting show", map[string]string{"tvdb": "123"}, map[string]string{"tvdb": "999"}, 1, 2,
			`{"episode":{"ids":{"tvdb":123}},"show":{"ids":{"tvdb":456}}}`, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED},
		{"conflicting show without episode", map[string]string{"tvdb": "123"}, map[string]string{"tvdb": "999"}, 1, 2,
			`{"show":{"ids":{"tvdb":456}}}`, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED},
		{"matching episode incomplete show", map[string]string{"tvdb": "123"}, map[string]string{"tvdb": "999"}, 1, 2,
			`{"episode":{"ids":{"tvdb":123}},"show":{"ids":{}}}`, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED},
		{"episode IDs without numbers", map[string]string{"tvdb": "123"}, nil, 0, 0,
			`{"episode":{"season":2,"number":5,"ids":{"tvdb":123}}}`, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED},
		{"episode IDs with different provider numbering", map[string]string{"tvdb": "123"}, nil, 1, 2,
			`{"episode":{"season":2,"number":5,"ids":{"tvdb":123}}}`, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED},
		{"wrong episode ID without numbers", map[string]string{"tvdb": "123"}, nil, 0, 0,
			`{"episode":{"ids":{"tvdb":456}}}`, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED},
		{"special", nil, map[string]string{"tvdb": "999"}, 0, 5,
			`{"show":{"ids":{"tvdb":999}},"episode":{"season":0,"number":5,"ids":{"trakt":20}}}`, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED},
		{"wrong series same numbers", nil, map[string]string{"tvdb": "999"}, 1, 1,
			`{"show":{"ids":{"tvdb":74975}},"episode":{"season":1,"number":1}}`, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED},
		{"episode ID wins over series addressing", map[string]string{"tvdb": "123"}, map[string]string{"tvdb": "999"}, 2, 5,
			`{"show":{"ids":{"tvdb":999}},"episode":{"season":2,"number":5,"ids":{"tvdb":456}}}`, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				setScrobblePagination(w)
				if r.Method == http.MethodGet {
					if r.URL.Path == "/search/tvdb/999" {
						writeFixture(t, w, `[{"type":"show","show":{"ids":{"trakt":10,"tvdb":999}}}]`)
						return
					}
					if r.URL.Path == "/shows/10/seasons/0/episodes/5" {
						writeFixture(t, w, `{"season":0,"number":5,"ids":{"trakt":20}}`)
						return
					}
					if r.URL.Path == "/shows/10/seasons/1/episodes/1" {
						writeFixture(t, w, `{"season":1,"number":1,"ids":{"trakt":20}}`)
						return
					}
					t.Errorf("unexpected lookup %s", r.URL.Path)
				}
				switch tc.name {
				case "matching episode incomplete show", "episode IDs without numbers", "episode IDs with different provider numbering", "special":
					writePlaybackFixture(t, w, r, "%s", tc.response)
				default:
					writeFixture(t, w, "%s", tc.response)
				}
			}))
			defer upstream.Close()
			server, _ := newTestServer(t, upstream)
			event := &pluginv1.WatchSyncEvent{EventId: "stop", Operation: pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP,
				Media: &pluginv1.WatchSyncMedia{MediaType: pluginv1.WatchSyncMediaType_WATCH_SYNC_MEDIA_TYPE_EPISODE,
					ExternalIds: tc.own, SeriesExternalIds: tc.series, SeasonNumber: tc.season, EpisodeNumber: tc.number}}
			event.DurationSeconds = 1200
			primeVerifiedScrobble(t, server, event)
			response := applyEvents(t, server, event)
			switch tc.name {
			case "matching episode incomplete show", "episode IDs without numbers", "episode IDs with different provider numbering", "special":
				if statuses(t, response, event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
					t.Fatal(response)
				}
			default:
				requireViewingHeld(t, response)
			}
		})
	}
}

func TestScrobbleResponseBodies(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		want       pluginv1.WatchSyncApplyStatus
	}{
		{"empty success", "", http.StatusCreated, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED},
		{"whitespace success", " \n", http.StatusCreated, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED},
		{"no content", "", http.StatusNoContent, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED},
		{"malformed JSON", `{"episode":`, http.StatusCreated, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED},
		{"duplicate", `{"watched_at":"2026-05-04T12:00:00Z"}`, http.StatusConflict, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				setScrobblePagination(w)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer upstream.Close()
			server, _ := newTestServer(t, upstream)
			event := movieEvent("stop", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, map[string]string{"imdb": "tt1"})
			event.DurationSeconds = 1200
			primeVerifiedScrobble(t, server, event)
			requireViewingHeld(t, applyEvents(t, server, event))
		})
	}
}
