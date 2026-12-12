package provider

import (
	"net/http"
	"net/http/httptest"
	"testing"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

func TestScrobbleHoldsIncorrectEpisodeResponse(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{
			"action": "scrobble",
			"show": {"title": "Cops", "ids": {"tvdb": 74975}},
			"episode": {"season": 1, "number": 1}
		}`))
	}))
	defer upstream.Close()

	server, _ := newTestServer(t, upstream)

	event := &pluginv1.WatchSyncEvent{
		EventId:         "scrobble:stop:test-episode",
		WatchHistoryId:  "cops-regression-viewing",
		Operation:       pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP,
		PositionSeconds: 1100,
		DurationSeconds: 1200,
		Completed:       true,
		Media: &pluginv1.WatchSyncMedia{
			MediaType:         pluginv1.WatchSyncMediaType_WATCH_SYNC_MEDIA_TYPE_EPISODE,
			ExternalIds:       map[string]string{"tvdb": "11965722"},
			SeriesExternalIds: map[string]string{"tvdb": "453660"},
			SeasonNumber:      2,
			EpisodeNumber:     5,
		},
	}

	primeVerifiedScrobble(t, server, event)
	for range 2 {
		requireViewingHeld(t, applyEvents(t, server, event))
	}
}
