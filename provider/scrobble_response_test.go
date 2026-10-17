package provider

import (
	"net/http"
	"net/http/httptest"
	"testing"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

func TestScrobbleAcknowledgesIncorrectEpisodeResponse(t *testing.T) {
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

	got := statuses(t, applyEvents(t, server, event), event)
	if got[event.GetEventId()] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
		t.Fatalf("incorrect episode response was not acknowledged: status = %v", got[event.GetEventId()])
	}
}
