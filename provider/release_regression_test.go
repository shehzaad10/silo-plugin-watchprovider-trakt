package provider

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

func TestHistoryRejectionTimestampNormalization(t *testing.T) {
	for _, tc := range []struct {
		time     string
		id       int
		rejected bool
	}{
		{"2026-10-19T12:34:00Z", 603, true},
		{"2026-10-19T13:34:00+01:00", 603, true},
		{"2026-10-19T12:34:56Z", 603, true},
		{"2026-10-19T12:34:01Z", 603, false},
		{"2026-10-19T12:35:00Z", 603, false},
		{"2026-10-19T12:34:00Z", 999, false},
		{"invalid", 603, false},
	} {
		t.Run(fmt.Sprintf("%s/%d", tc.time, tc.id), func(t *testing.T) {
			body := fmt.Sprintf(`{"added":{"movies":0,"episodes":0},"updated":{"movies":0,"episodes":0},"not_found":{"movies":[{"ids":{"tmdb":%d},"watched_at":%q}]}}`, tc.id, tc.time)
			var response historyWriteResponse
			if err := decodeWriteResponse(strings.NewReader(body), &response); err != nil {
				t.Fatal(err)
			}
			status, fault := response.outcome(localPlay{kind: kindMovie, own: traktIDs{TMDB: 603}, watchedAt: time.Date(2026, 10, 19, 12, 34, 56, 123, time.UTC)})
			if tc.rejected {
				if status != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_REJECTED || fault.GetCode() != pluginv1.WatchSyncFaultCode_WATCH_SYNC_FAULT_CODE_INVALID_REQUEST {
					t.Fatalf("%v %v", status, fault)
				}
			} else if status != 0 {
				t.Fatalf("unverified rejection accepted: %v", status)
			}
		})
	}
}

func TestIncompleteHighProgressStopPreservesProgress(t *testing.T) {
	for _, episode := range []bool{false, true} {
		t.Run(fmt.Sprint(episode), func(t *testing.T) {
			posts := 0
			server := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
				posts++
				if r.URL.Path != "/scrobble/pause" {
					t.Errorf("unfinished viewing used %s", r.URL.Path)
				}
				var body map[string]any
				decodeBody(t, r, &body)
				if body["progress"] != float64(95) {
					t.Errorf("changed progress: %v", body)
				}
				writePlaybackFixture(t, w, r, `{}`)
			})
			event := canonicalFixtureEvent()
			if !episode {
				event = movieEvent("incomplete", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, map[string]string{"tmdb": "603"})
			} else {
				primeVerifiedScrobble(t, server, event)
			}
			event.Completed = false
			event.DurationSeconds = 100
			event.PositionSeconds = 95
			event.WatchHistoryId = ""
			if got := statuses(t, applyEvents(t, server, event), event)[event.EventId]; got != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
				t.Fatal(got)
			}
			if posts != 1 {
				t.Fatalf("posts=%d", posts)
			}
		})
	}
}

func TestLowProgressStop422IsNonRetryableOnlyForDocumentedCase(t *testing.T) {
	for _, tc := range []struct {
		op       pluginv1.WatchSyncOperation
		progress float64
		rejected bool
	}{
		{pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, 0, true},
		{pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, 0.99, true},
		{pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, 1, false},
		{pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START, 0, false},
	} {
		t.Run(fmt.Sprintf("%v/%g", tc.op, tc.progress), func(t *testing.T) {
			server := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(422) })
			event := movieEvent("low", tc.op, map[string]string{"tmdb": "603"})
			event.PositionSeconds = tc.progress
			event.DurationSeconds = 100
			response := applyEvents(t, server, event)
			if tc.rejected {
				if response.GetFault() != nil || len(response.Results) != 1 || response.Results[0].GetStatus() != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_REJECTED || response.Results[0].GetFault().GetCode() != pluginv1.WatchSyncFaultCode_WATCH_SYNC_FAULT_CODE_INVALID_REQUEST {
					t.Fatal(response)
				}
			} else if response.GetFault() == nil && response.Results[0].GetStatus() != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_RETRY {
				t.Fatal(response)
			}
		})
	}
}

func TestScrobbleOutcomeDiagnosticsAreBoundedAndPrivate(t *testing.T) {
	var logs bytes.Buffer
	server := NewServer(nil, "test").WithPlaybackDiagnostics(playbackLogger(&logs))
	event := canonicalFixtureEvent()
	ctx := server.playbackContext(context.Background(), event)
	id := int64(987654321)
	progress := 90.0
	server.diagnoseScrobbleOutcome(ctx, scrobbleResponse{Action: "scrobble", ID: &id, Progress: &progress}, true, true, true)
	server.diagnoseScrobbleOutcome(ctx, scrobbleResponse{Action: "private-action", ID: &id, Progress: &progress}, false, false, false)
	server.diagnoseScrobbleOutcome(ctx, scrobbleResponse{Action: "private-action"}, true, false, false)
	server.diagnoseHTTP(ctx, "http_attempt", "POST", "/scrobble/stop", 429, http.Header{"Retry-After": {"2"}, "X-Ratelimit": {`{"name":"AUTHED_API_POST_LIMIT","period":1,"limit":1,"remaining":0,"until":"private-reset","token":"private-token"}`}}, nil)
	server.diagnoseHTTP(ctx, "http_outcome", "POST", "/scrobble/stop", 0, nil, rateLimitedFault(time.Second))
	if strings.Contains(logs.String(), "private-") || strings.Contains(logs.String(), "987654321") {
		t.Fatal(logs.String())
	}
	records := playbackRecords(t, &logs)
	outcomes := stageRecords(records, "scrobble_outcome")
	if outcomes[0]["completion_confirmed"] != true || outcomes[0]["history_id_positive"] != true || outcomes[0]["returned_progress"] != float64(90) || outcomes[1]["action"] != nil || outcomes[2]["action"] != "unknown" {
		t.Fatal(outcomes)
	}
	attempt := stageRecords(records, "http_attempt")[0]
	if attempt["rate_limit_source"] != "upstream" || attempt["retry_after_seconds"] != float64(2) || attempt["rate_limit_remaining"] != float64(0) {
		t.Fatal(attempt)
	}
	if stageRecords(records, "http_outcome")[0]["rate_limit_source"] != "local" {
		t.Fatal(records)
	}
}

func TestHistoryMissingShowIdentityRemainsProtected(t *testing.T) {
	var concerns bytes.Buffer
	server := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unverified history dispatched") })
	server.WithLogger(playbackLogger(&concerns))
	event := canonicalFixtureEvent()
	event.Operation = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_MARK_WATCHED
	event.Media.SeriesExternalIds = nil
	event.OccurredAt = watchedMovie("time", "603", time.Date(2026, 10, 19, 12, 0, 0, 0, time.UTC)).OccurredAt
	response := applyEvents(t, server, event)
	if response.GetFault() != nil || response.Results[0].GetStatus() != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_REJECTED || !strings.Contains(concerns.String(), "missing_show_identity") {
		t.Fatalf("%v %s", response, concerns.String())
	}
}
