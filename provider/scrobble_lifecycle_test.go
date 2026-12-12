package provider

import (
	"fmt"
	"net/http"
	"reflect"
	"testing"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

func TestMinimalCandidatePlaybackLifecycle(t *testing.T) {
	for _, episode := range []bool{false, true} {
		t.Run(fmt.Sprintf("episode=%v", episode), func(t *testing.T) {
			var paths []string
			var progress []float64
			server := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				var body map[string]any
				decodeBody(t, r, &body)
				if episode {
					if jsonString(body["episode"]) != `{"ids":{"trakt":20}}` || body["movie"] != nil || body["show"] != nil {
						t.Errorf("unexpected episode identity: %v", body)
					}
				} else {
					movie, _ := body["movie"].(map[string]any)
					ids, _ := movie["ids"].(map[string]any)
					if ids["tmdb"] != float64(603) || body["episode"] != nil || body["show"] != nil {
						t.Errorf("unexpected movie identity: %v", body)
					}
				}
				paths = append(paths, r.URL.Path)
				progress = append(progress, body["progress"].(float64))
				writePlaybackFixture(t, w, r, `{}`)
			})
			event := canonicalFixtureEvent()
			if !episode {
				event = movieEvent("lifecycle", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START, map[string]string{"tmdb": "603"})
			} else {
				primeVerifiedScrobble(t, server, event)
			}
			event.DurationSeconds = 100
			steps := []struct {
				op       pluginv1.WatchSyncOperation
				position float64
			}{
				{pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START, 0},
				{pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_PAUSE, 40},
				{pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START, 40}, // Resume.
				{pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, 90},
			}
			for viewing := range 2 {
				event.WatchHistoryId = fmt.Sprintf("viewing-%d", viewing)
				event.PlaybackSessionId = fmt.Sprintf("session-%d", viewing)
				for i, step := range steps {
					event.EventId = fmt.Sprintf("%s-step-%d", event.PlaybackSessionId, i)
					event.Operation = step.op
					event.PositionSeconds = step.position
					event.CompletionPercent = step.position
					event.Completed = i == len(steps)-1
					if got := statuses(t, applyEvents(t, server, event), event)[event.EventId]; got != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
						t.Fatalf("viewing=%d step=%d status=%v", viewing, i, got)
					}
				}
				if got := statuses(t, applyEvents(t, server, event), event)[event.EventId]; got != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE {
					t.Fatalf("repeated stop status=%v", got)
				}
			}
			wantPaths := []string{"/scrobble/start", "/scrobble/pause", "/scrobble/start", "/scrobble/stop", "/scrobble/start", "/scrobble/pause", "/scrobble/start", "/scrobble/stop"}
			if !reflect.DeepEqual(paths, wantPaths) || !reflect.DeepEqual(progress, []float64{0, 40, 40, 90, 0, 40, 40, 90}) {
				t.Fatalf("paths=%v progress=%v", paths, progress)
			}
		})
	}
}
