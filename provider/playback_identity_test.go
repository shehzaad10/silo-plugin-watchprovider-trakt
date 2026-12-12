package provider

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Playback and history share canonical preflight; mocks do not test live matching.
func TestPlaybackAndHistoryEpisodeIdentificationPaths(t *testing.T) {
	var paths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/search/tvdb/123":
			setScrobblePagination(w)
			writePlaybackFixture(t, w, r, `[{"type":"episode","episode":{"ids":{"trakt":20,"tvdb":123}}}]`)
		case "/search/tvdb/999":
			setScrobblePagination(w)
			writePlaybackFixture(t, w, r, `[{"type":"show","show":{"ids":{"trakt":10,"tvdb":999}}}]`)
		case "/shows/10/seasons/2/episodes/5":
			writePlaybackFixture(t, w, r, `{"season":2,"number":5,"ids":{"trakt":20,"tvdb":123}}`)
		case "/scrobble/start", "/scrobble/pause", "/scrobble/stop":
			var payload struct {
				Show struct {
					IDs traktIDs `json:"ids"`
				} `json:"show"`
				Episode struct {
					Season, Number int
					IDs            *traktIDs `json:"ids"`
				} `json:"episode"`
			}
			decodeBody(t, r, &payload)
			if payload.Episode.IDs == nil || payload.Episode.IDs.Trakt != 20 {
				t.Errorf("scrobble identity = %+v", payload)
			}
			writePlaybackFixture(t, w, r, `{"show":{"ids":{"tvdb":999}},"episode":{"season":2,"number":5,"ids":{"tvdb":123}}}`)
		case historyPath:
			if r.Method == http.MethodGet {
				writePlaybackFixture(t, w, r, `[]`)
				return
			}
			var payload traktHistoryPayload
			decodeBody(t, r, &payload)
			if len(payload.Episodes) != 1 || payload.Episodes[0].IDs.Trakt != 20 || len(payload.Shows) != 0 {
				t.Errorf("history identity = %+v", payload)
			}
			writePlaybackFixture(t, w, r, `{"added":{"movies":0,"episodes":1},"updated":{"movies":0,"episodes":0},"not_found":{}}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	server, _ := newTestServer(t, upstream)
	server.writes = newCredentialLimiter(time.Nanosecond, 100)
	base := &pluginv1.WatchSyncEvent{WatchHistoryId: "shared-play", Media: &pluginv1.WatchSyncMedia{
		MediaType:   pluginv1.WatchSyncMediaType_WATCH_SYNC_MEDIA_TYPE_EPISODE,
		ExternalIds: map[string]string{"tvdb": "123"}, SeriesExternalIds: map[string]string{"tvdb": "999"}, SeasonNumber: 2, EpisodeNumber: 5,
	}, DurationSeconds: 1200, OccurredAt: timestamppb.New(time.Now())}
	for i, op := range []pluginv1.WatchSyncOperation{
		pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START,
		pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_PAUSE,
		pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP,
		pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_MARK_WATCHED,
	} {
		event := proto.Clone(base).(*pluginv1.WatchSyncEvent)
		event.EventId = op.String()
		event.Operation = op
		event.PositionSeconds = []float64{0, 600, 1200, 1200}[i]
		event.Completed = i >= 2
		want := pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED
		if i == 3 {
			want = pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE
		}
		if got := statuses(t, applyEvents(t, server, event), event)[event.EventId]; got != want {
			t.Fatalf("%v status = %v", op, got)
		}
		if i == 2 && len(paths) != 6 {
			t.Fatalf("stop invoked extra requests: %v", paths)
		}
	}
	want := []string{"GET /search/tvdb/123", "GET /search/tvdb/999", "GET /shows/10/seasons/2/episodes/5", "POST /scrobble/start", "POST /scrobble/pause", "POST /scrobble/stop"}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
}
