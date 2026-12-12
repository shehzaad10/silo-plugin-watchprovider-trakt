package provider

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

// Exercise decoding and validation directly, then the same response through
// ApplyEvents against a mock upstream. Do not use writePlaybackFixture: it
// supplies a positive history ID even for responses that do not record a play.
func TestScrobbleHistoryIDByAction(t *testing.T) {
	const (
		start = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START
		pause = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_PAUSE
		stop  = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP
	)
	type responseCase struct {
		name             string
		op               pluginv1.WatchSyncOperation
		action           string
		completed        bool
		progress         float64
		returnedProgress string
		id               string // Complete JSON member, or empty to omit it.
		reason           string
		decodeError      bool
		recorded         bool
		identity         string
		suffix           string
	}
	var cases []responseCase
	for _, operation := range []struct {
		name   string
		op     pluginv1.WatchSyncOperation
		action string
	}{
		{"start", start, "start"}, {"pause", pause, "pause"}, {"incomplete stop", stop, "pause"},
	} {
		for _, id := range []struct{ name, member string }{{"zero", `,"id":0`}, {"omitted", ""}, {"null", `,"id":null`}} {
			cases = append(cases, responseCase{name: operation.name + "/" + id.name, op: operation.op, action: operation.action, progress: 40, returnedProgress: "40", id: id.member})
		}
	}
	for _, id := range []string{"", `,"id":0`, `,"id":null`, `,"id":123`} {
		cases = append(cases, responseCase{name: "completed stop paused/" + id, op: stop, action: "pause", completed: true, progress: 90, returnedProgress: "90", id: id, reason: "completed_stop_paused"})
	}
	for _, id := range []struct {
		name, member, reason string
		decodeError          bool
	}{
		{"positive", `,"id":123`, "", false},
		{"omitted", "", "completion_unverifiable", false},
		{"null", `,"id":null`, "completion_unverifiable", false},
		{"zero", `,"id":0`, "invalid_remote_id", false},
		{"negative", `,"id":-1`, "invalid_remote_id", false},
		{"fractional", `,"id":1.2`, "", true},
		{"overflow", `,"id":9223372036854775808`, "", true},
		{"string", `,"id":"123"`, "", true},
	} {
		cases = append(cases, responseCase{name: "completed stop scrobble/" + id.name, op: stop, action: "scrobble", completed: true, progress: 90, returnedProgress: "90", id: id.member, reason: id.reason, decodeError: id.decodeError, recorded: id.name == "positive"})
	}
	cases = append(cases,
		responseCase{name: "scrobble below threshold", op: stop, action: "scrobble", progress: 79, returnedProgress: "79", id: `,"id":123`, reason: "completion_unverifiable"},
		responseCase{name: "scrobble at threshold", op: stop, action: "scrobble", completed: true, progress: 80, returnedProgress: "80", id: `,"id":123`, recorded: true},
		responseCase{name: "unexpected completion", op: stop, action: "scrobble", completed: false, progress: 90, returnedProgress: "90", id: `,"id":123`, reason: "unexpected_completion"},
	)
	for _, op := range []pluginv1.WatchSyncOperation{start, pause, stop} {
		action := "start"
		if op != start {
			action = "pause"
		}
		for _, bad := range []struct {
			name, identity, returnedProgress, suffix, reason string
			decodeError                                      bool
		}{
			{name: "wrong item", identity: "wrong item", reason: "identity_mismatch"},
			{name: "wrong show", identity: "wrong show", reason: "identity_mismatch"},
			{name: "missing identity", identity: "missing", reason: "identity_unverifiable"},
			{name: "wrong progress", returnedProgress: "41", reason: "progress_unverifiable"},
			{name: "missing progress", returnedProgress: "null", reason: "progress_unverifiable"},
			{name: "negative progress", returnedProgress: "-1", reason: "progress_unverifiable"},
			{name: "excessive progress", returnedProgress: "101", reason: "progress_unverifiable"},
			{name: "duplicate key", suffix: `,"id":0`, decodeError: true},
			{name: "trailing object", suffix: "trailing", decodeError: true},
		} {
			progress := bad.returnedProgress
			if progress == "" {
				progress = "40"
			}
			cases = append(cases, responseCase{name: op.String() + "/" + bad.name, op: op, action: action, progress: 40, returnedProgress: progress, id: `,"id":0`, reason: bad.reason, decodeError: bad.decodeError, identity: bad.identity, suffix: bad.suffix})
		}
		cases = append(cases, responseCase{name: op.String() + "/wrong action", op: op, action: "stop", progress: 40, returnedProgress: "40", id: `,"id":0`, reason: "unexpected_action"})
	}
	for _, kind := range []string{"episode", "movie"} {
		t.Run(kind, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					event := canonicalFixtureEvent()
					event.Operation, event.Completed = tc.op, tc.completed
					event.PositionSeconds = tc.progress * 12
					identity := `"episode":{"ids":{"trakt":20}},"show":{"ids":{"tvdb":414093,"tmdb":154521}}`
					payload := map[string]any{"progress": tc.progress, "episode": map[string]any{"ids": map[string]int{"trakt": 20}}}
					if kind == "movie" {
						event.Media = &pluginv1.WatchSyncMedia{MediaType: pluginv1.WatchSyncMediaType_WATCH_SYNC_MEDIA_TYPE_MOVIE, ExternalIds: map[string]string{"tmdb": "20"}}
						identity = `"movie":{"ids":{"tmdb":20}}`
						payload = map[string]any{"progress": tc.progress, "movie": map[string]any{"ids": traktIDs{TMDB: 20}}}
					}
					switch tc.identity {
					case "wrong item":
						identity = strings.Replace(identity, `:20`, `:999`, 1)
					case "wrong show":
						if kind == "movie" {
							identity += `,"show":{"ids":{"tvdb":999}}`
						} else {
							identity = strings.Replace(identity, `"tvdb":414093`, `"tvdb":999`, 1)
						}
					case "missing":
						identity = fmt.Sprintf(`%q:{}`, kind)
					}
					suffix := tc.suffix
					if suffix == "trailing" {
						suffix = ""
					}
					body := fmt.Sprintf(`{"action":%q,"progress":%s%s,%s%s}`, tc.action, tc.returnedProgress, tc.id, identity, suffix)
					if tc.suffix == "trailing" {
						body += " {}"
					}
					t.Run("validator", func(t *testing.T) {
						var response scrobbleResponse
						err := decodeWriteResponse(strings.NewReader(body), &response)
						if tc.decodeError {
							if err == nil {
								t.Fatal("accepted malformed response")
							}
							return
						}
						if err != nil {
							t.Fatal(err)
						}
						recorded, reason := response.validate(event, payload)
						if recorded != tc.recorded || reason != tc.reason {
							t.Fatalf("recorded=%v reason=%q; want %v %q", recorded, reason, tc.recorded, tc.reason)
						}
					})
					t.Run("mock upstream", func(t *testing.T) {
						posts := 0
						server := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
							posts++
							path := "/scrobble/start"
							if tc.op == pause {
								path = "/scrobble/pause"
							} else if tc.op == stop {
								path = "/scrobble/stop"
								if !tc.completed && tc.progress >= 80 {
									path = "/scrobble/pause"
								}
							}
							if r.Method != http.MethodPost || r.URL.Path != path {
								t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
							}
							w.WriteHeader(http.StatusCreated)
							writeFixture(t, w, "%s", body)
						})
						if kind == "episode" {
							primeVerifiedScrobble(t, server, event)
						}
						response := applyEvents(t, server, event)
						if tc.reason != "" || tc.decodeError {
							requireViewingHeld(t, response)
							if tc.op == stop {
								requireViewingHeld(t, applyEvents(t, server, event))
							}
						} else {
							if response.GetFault() != nil || statuses(t, response, event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
								t.Fatal(response)
							}
							client := &apiClient{server: server, token: testAccessToken, app: appConfig{clientID: testClientID}}
							receipt := server.viewings.entries[client.viewingKey(event)]
							if tc.recorded {
								if receipt == nil || receipt.remoteHistoryID != 123 {
									t.Fatalf("missing positive history receipt: %+v", receipt)
								}
								if statuses(t, applyEvents(t, server, event), event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE {
									t.Fatal("completion retry was not suppressed")
								}
							} else if receipt != nil {
								t.Fatalf("non-recording action retained viewing receipt: %+v", receipt)
							}
						}
						if posts != 1 {
							t.Fatalf("posts=%d, want 1", posts)
						}
					})
				})
			}
		})
	}
}
