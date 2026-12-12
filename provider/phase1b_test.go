package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const acceptedMovieHistory = `{"added":{"movies":1,"episodes":0},"updated":{"movies":0,"episodes":0},"not_found":{}}`
const acceptedEpisodeHistory = `{"added":{"movies":0,"episodes":1},"updated":{"movies":0,"episodes":0},"not_found":{}}`

func phase1bServer(t *testing.T, handler http.HandlerFunc) *Server {
	t.Helper()
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	server, _ := newTestServer(t, upstream)
	server.writes = newCredentialLimiter(time.Nanosecond, 1000)
	server.pages = newCredentialLimiter(time.Nanosecond, 1000)
	return server
}
func phase1bEpisode(id string, at time.Time) *pluginv1.WatchSyncEvent {
	event := canonicalFixtureEvent()
	event.EventId = id
	event.WatchHistoryId = id
	event.Operation = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_MARK_WATCHED
	event.OccurredAt = timestamppb.New(at)
	return event
}
func phase1bApply(t *testing.T, server *Server, token string, events ...*pluginv1.WatchSyncEvent) *pluginv1.WatchSyncApplyEventsResponse {
	t.Helper()
	response, err := server.ApplyEvents(context.Background(), &pluginv1.WatchSyncApplyEventsRequest{Context: authContext(token), Events: events})
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func TestPhase1BHistoryAccounting(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     pluginv1.WatchSyncApplyStatus
	}{
		{"accepted", acceptedMovieHistory, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED},
		{"not_found", `{"added":{"movies":0,"episodes":0},"updated":{"movies":0,"episodes":0},"not_found":{"movies":[{"ids":{"tmdb":603}}]}}`, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_REJECTED},
		{"malformed", `{"added":`, 0}, {"missing counts", `{"not_found":{}}`, 0},
		{"null count", `{"added":{"movies":null,"episodes":0},"updated":{"movies":0,"episodes":0},"not_found":{}}`, 0},
		{"missing updated", `{"added":{"movies":1,"episodes":0},"not_found":{}}`, 0},
		{"missing not_found", `{"added":{"movies":1,"episodes":0},"updated":{"movies":0,"episodes":0}}`, 0},
		{"contradictory", `{"added":{"movies":1,"episodes":0},"updated":{"movies":0,"episodes":0},"not_found":{"movies":[{"ids":{"tmdb":603}}]}}`, 0},
		{"wrong type count", acceptedEpisodeHistory, 0},
		{"updated is not a rewatch", `{"added":{"movies":0,"episodes":0},"updated":{"movies":1,"episodes":0},"not_found":{}}`, 0},
		{"negative count", `{"added":{"movies":-1,"episodes":0},"updated":{"movies":0,"episodes":0},"not_found":{}}`, 0},
		{"fractional count", `{"added":{"movies":1.5,"episodes":0},"updated":{"movies":0,"episodes":0},"not_found":{}}`, 0},
		{"too many accepted", `{"added":{"movies":2,"episodes":0},"updated":{"movies":0,"episodes":0},"not_found":{}}`, 0},
		{"wrong rejection", `{"added":{"movies":0,"episodes":0},"updated":{"movies":0,"episodes":0},"not_found":{"movies":[{"ids":{"tmdb":999}}]}}`, 0},
		{"unidentified rejection", `{"added":{"movies":0,"episodes":0},"updated":{"movies":0,"episodes":0},"not_found":{"movies":[{}]}}`, 0},
		{"wrong rejection time", `{"added":{"movies":0,"episodes":0},"updated":{"movies":0,"episodes":0},"not_found":{"movies":[{"ids":{"tmdb":603},"watched_at":"2000-01-01T00:00:00Z"}]}}`, 0},
		{"trailing", acceptedMovieHistory + ` {}`, 0},
		{"duplicate key", `{"added":{"movies":1,"movies":0,"episodes":0},"updated":{"movies":0,"episodes":0},"not_found":{}}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			posts := 0
			server := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != historyPath {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				var body traktHistoryPayload
				decodeBody(t, r, &body)
				if len(body.Movies) != 1 || body.Movies[0].IDs.TMDB != 603 || len(body.Episodes) != 0 {
					t.Errorf("payload=%+v", body)
				}
				posts++
				writeFixture(t, w, "%s", tc.body)
			})
			event := watchedMovie("logical-viewing", "603", time.Date(2026, 10, 18, 10, 0, 0, 0, time.UTC))
			first := applyEvents(t, server, event)
			if tc.status == 0 {
				requireViewingHeld(t, first)
				requireViewingHeld(t, applyEvents(t, server, event))
			} else {
				if statuses(t, first, event)[event.EventId] != tc.status {
					t.Fatal(first)
				}
				again := statuses(t, applyEvents(t, server, event), event)[event.EventId]
				want := tc.status
				if want == pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
					want = pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE
				}
				if again != want {
					t.Fatalf("again=%v", again)
				}
			}
			if posts != 1 {
				t.Fatalf("posts=%d", posts)
			}
		})
	}
}

func TestPhase1BPartialAcceptanceAndKnownOutcomePreservation(t *testing.T) {
	for _, uncertain := range []bool{false, true} {
		t.Run(fmt.Sprint(uncertain), func(t *testing.T) {
			posts := 0
			server := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != historyPath || r.Method != http.MethodPost {
					t.Errorf("unexpected request")
				}
				var body traktHistoryPayload
				decodeBody(t, r, &body)
				if len(body.Movies) != 1 {
					t.Fatalf("one play per POST required: %+v", body)
				}
				posts++
				if body.Movies[0].IDs.TMDB == 603 {
					writeFixture(t, w, "%s", acceptedMovieHistory)
					return
				}
				if uncertain {
					writeFixture(t, w, `{"added":`)
					return
				}
				writeFixture(t, w, `{"added":{"movies":0,"episodes":0},"updated":{"movies":0,"episodes":0},"not_found":{"movies":[{"ids":{"tmdb":604}}]}}`)
			})
			first, second := watchedMovie("first", "603", time.Now()), watchedMovie("second", "604", time.Now())
			response := applyEvents(t, server, first, second)
			if uncertain {
				if response.Fault != nil || len(response.Results) != 2 || response.Results[0].Status != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED || response.Results[1].Status != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_RETRY {
					t.Fatal(response)
				}
			} else {
				got := statuses(t, response, first, second)
				if got[first.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED || got[second.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_REJECTED {
					t.Fatal(response)
				}
			}
			// The host can commit the successful prefix despite the per-event retry.
			if statuses(t, applyEvents(t, server, first), first)[first.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE {
				t.Fatal("known acceptance lost")
			}
			if uncertain {
				requireViewingHeld(t, applyEvents(t, server, second))
			}
			if posts != 2 {
				t.Fatalf("posts=%d", posts)
			}
		})
	}
}

func TestPhase1BGenuineEpisodeRewatches(t *testing.T) {
	for _, gap := range []time.Duration{24 * time.Hour, 6 * time.Hour, 20 * time.Minute, time.Second, 0} {
		t.Run(gap.String(), func(t *testing.T) {
			// An existing play and watched state must not stand in for these new views.
			posts := 0
			gets := 0
			var timestamps []string
			server := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					gets++
					t.Errorf("time-window history matching must not run")
					writeFixture(t, w, `[{"id":1,"type":"episode","episode":{"ids":{"trakt":20}},"watched_at":"2026-10-18T10:00:00Z"}]`)
					return
				}
				var body traktHistoryPayload
				decodeBody(t, r, &body)
				if len(body.Episodes) != 1 || body.Episodes[0].IDs.Trakt != 20 {
					t.Errorf("payload=%+v", body)
				}
				timestamps = append(timestamps, body.Episodes[0].WatchedAt)
				posts++
				writeFixture(t, w, "%s", acceptedEpisodeHistory)
			})
			at := time.Date(2026, 10, 18, 10, 0, 0, 0, time.UTC)
			first, second := phase1bEpisode("view-one", at), phase1bEpisode("view-two", at.Add(gap))
			primeVerifiedScrobble(t, server, first)
			response := applyEvents(t, server, first, second, first)
			got := statuses(t, response, first, second, first)
			if got[first.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED || got[second.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
				t.Fatal(response)
			}
			for _, event := range []*pluginv1.WatchSyncEvent{first, second} {
				if statuses(t, applyEvents(t, server, event), event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE {
					t.Fatal("receipt not reused")
				}
			}
			if posts != 2 || gets != 0 || len(timestamps) != 2 {
				t.Fatalf("posts/gets=%d/%d", posts, gets)
			}
		})
	}
}

func TestPhase1BSeparateConnectionsAndNoTimeWindowSuppression(t *testing.T) {
	posts := 0
	server := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
		posts++
		writeFixture(t, w, "%s", acceptedEpisodeHistory)
	})
	event := phase1bEpisode("same-local-ID", time.Now())
	for _, token := range []string{"user-one", "user-two"} {
		c := &apiClient{server: server, token: token, app: appConfig{clientID: testClientID}}
		_, fault := c.cachedScrobbleIDs(context.Background(), event.Media, func() (map[string]int, *pluginv1.WatchSyncFault) { return map[string]int{"trakt": 20}, nil })
		if fault != nil {
			t.Fatal(fault)
		}
		response := phase1bApply(t, server, token, event)
		if statuses(t, response, event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
			t.Fatal(response)
		}
	}
	if posts != 2 {
		t.Fatalf("posts=%d", posts)
	}
}

func TestPhase1BLiveScrobbleResponses(t *testing.T) {
	for _, tc := range []struct {
		name, action, id, progress string
		op                         pluginv1.WatchSyncOperation
		completed                  bool
		held                       bool
	}{
		{"start", "start", "123", "90", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START, false, false},
		{"pause", "pause", "123", "90", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_PAUSE, false, false},
		{"recorded stop", "scrobble", "123", "90", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, true, false},
		{"completed stop paused", "pause", "123", "90", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, true, true},
		{"missing history id", "scrobble", "null", "90", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, true, true},
		{"zero history id", "scrobble", "0", "90", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, true, true},
		{"negative history id", "scrobble", "-1", "90", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, true, true},
		{"fractional history id", "scrobble", "1.2", "90", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, true, true},
		{"overflow history id", "scrobble", "9223372036854775808", "90", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, true, true},
		{"string history id", "scrobble", `"123"`, "90", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, true, true},
		{"missing progress", "scrobble", "123", "null", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, true, true},
		{"wrong progress", "scrobble", "123", "99", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, true, true},
		{"out of range progress", "scrobble", "123", "101", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, true, true},
		{"wrong action", "stop", "123", "90", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			posts := 0
			server := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
				posts++
				var body map[string]any
				decodeBody(t, r, &body)
				if jsonString(body["episode"]) != `{"ids":{"trakt":20}}` || body["progress"] != float64(90) {
					t.Errorf("request=%v", body)
				}
				writeFixture(t, w, `{"action":%q,"progress":%s,"id":%s,"episode":{"ids":{"trakt":20}}}`, tc.action, tc.progress, tc.id)
			})
			event := canonicalFixtureEvent()
			event.Operation = tc.op
			event.Completed = tc.completed
			primeVerifiedScrobble(t, server, event)
			response := applyEvents(t, server, event)
			if tc.held {
				requireViewingHeld(t, response)
				requireViewingHeld(t, applyEvents(t, server, event))
				if posts != 1 {
					t.Fatalf("posts=%d", posts)
				}
			} else {
				if statuses(t, response, event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
					t.Fatal(response)
				}
				if tc.op == pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP {
					c := &apiClient{server: server, token: testAccessToken, app: appConfig{clientID: testClientID}}
					entry := server.viewings.entries[c.viewingKey(event)]
					if entry.remoteHistoryID != 123 {
						t.Fatal("remote receipt not associated with logical view")
					}
					if statuses(t, applyEvents(t, server, event), event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE || posts != 1 {
						t.Fatal("completed stop reposted")
					}
				}
			}
		})
	}
}

func TestPhase1BResumeAndDistinctViewing(t *testing.T) {
	posts, completed := 0, 0
	server := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
		posts++
		var body map[string]any
		decodeBody(t, r, &body)
		if body["progress"].(float64) >= 80 {
			completed++
		}
		writePlaybackFixture(t, w, r, `{}`)
	})
	event := canonicalFixtureEvent()
	event.Completed = false
	event.PositionSeconds = 480
	event.PlaybackSessionId = "initial-session"
	primeVerifiedScrobble(t, server, event)
	if statuses(t, applyEvents(t, server, event), event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
		t.Fatal("interruption failed")
	}
	event.Completed = true
	event.PositionSeconds = 1080
	event.PlaybackSessionId = "resumed-session"
	event.EventId = "resumed-stop"
	if statuses(t, applyEvents(t, server, event), event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
		t.Fatal("resume failed")
	}
	// Changed session/timestamp on recovery still identifies the same viewing.
	event.EventId = "recovered-stop"
	event.PlaybackSessionId = "third-session"
	event.OccurredAt = timestamppb.Now()
	if statuses(t, applyEvents(t, server, event), event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE {
		t.Fatal("resume duplicated completion")
	}
	event.EventId = "genuine-rewatch"
	event.WatchHistoryId = "another-history-row"
	if statuses(t, applyEvents(t, server, event), event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
		t.Fatal("rewatch suppressed")
	}
	if posts != 3 || completed != 2 {
		t.Fatalf("posts/completed=%d/%d", posts, completed)
	}
	// A stable session is a supported fallback, never a media/time identity.
	event.WatchHistoryId = ""
	event.EventId = "session-stop"
	event.PlaybackSessionId = "new-session"
	if statuses(t, applyEvents(t, server, event), event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
		t.Fatal("session fallback rejected")
	}
	if statuses(t, applyEvents(t, server, event), event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE || posts != 4 {
		t.Fatal("session replay duplicated")
	}

}

func TestPhase1BLiveStopAndHistoryShareReceipt(t *testing.T) {
	for _, historyFirst := range []bool{false, true} {
		t.Run(fmt.Sprint(historyFirst), func(t *testing.T) {
			posts := 0
			server := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
				posts++
				if r.URL.Path == historyPath {
					writeFixture(t, w, "%s", acceptedEpisodeHistory)
				} else {
					writePlaybackFixture(t, w, r, `{}`)
				}
			})
			stop := canonicalFixtureEvent()
			stop.Completed = true
			primeVerifiedScrobble(t, server, stop)
			history := proto.Clone(stop).(*pluginv1.WatchSyncEvent)
			history.EventId = "different-export-operation"
			history.Operation = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_MARK_WATCHED
			history.OccurredAt = timestamppb.Now()
			events := []*pluginv1.WatchSyncEvent{stop, history}
			if historyFirst {
				events[0], events[1] = events[1], events[0]
			}
			for i, event := range events {
				want := pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED
				if i == 1 {
					want = pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE
				}
				if got := statuses(t, applyEvents(t, server, event), event)[event.EventId]; got != want {
					t.Fatalf("status=%v want=%v", got, want)
				}
			}
			if posts != 1 {
				t.Fatalf("posts=%d", posts)
			}
		})
	}
}

func TestPhase1BUnknownDeliveryFenceAndRestartLimitation(t *testing.T) {
	for _, scrobble := range []bool{false, true} {
		t.Run(fmt.Sprint(scrobble), func(t *testing.T) {
			var posts atomic.Int32
			transport := diagnosticTransport(func(r *http.Request) (*http.Response, error) {
				posts.Add(1)
				return nil, errors.New("accepted remotely then response lost")
			})
			event := canonicalFixtureEvent()
			event.Completed = true
			if !scrobble {
				event.Operation = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_MARK_WATCHED
				event.OccurredAt = timestamppb.Now()
			}
			makeServer := func() *Server {
				s := NewServer(&http.Client{Transport: transport}, "test")
				s.writes = newCredentialLimiter(time.Nanosecond, 100)
				primeVerifiedScrobble(t, s, event)
				return s
			}
			first := makeServer()
			for range 3 {
				requireViewingHeld(t, applyEvents(t, first, event))
			}
			if posts.Load() != 1 {
				t.Fatalf("blind retry in same process: %d", posts.Load())
			}
			// Characterizes the unresolved restart gap, NOT a passing exactly-once
			// guarantee: a fresh process has no receipt and attempts another write.
			restarted := makeServer()
			requireViewingHeld(t, applyEvents(t, restarted, event))
			if posts.Load() != 2 {
				t.Fatalf("restart characterization changed: %d", posts.Load())
			}
		})
	}
}

func TestPhase1BConcurrentViewingDispatchAndCapacity(t *testing.T) {
	var posts atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	server := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		close(entered)
		<-release
		writeFixture(t, w, "%s", acceptedMovieHistory)
	})
	event := watchedMovie("concurrent", "603", time.Now())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		response := phase1bApply(t, server, testAccessToken, event)
		if response.GetFault() != nil {
			t.Errorf("first=%v", response)
		}
	}()
	<-entered
	requireViewingHeld(t, applyEvents(t, server, event))
	close(release)
	wg.Wait()
	if posts.Load() != 1 {
		t.Fatal("concurrent duplicate")
	}
	server.viewings.mu.Lock()
	for i := 0; i < unresolvedViewingLimit; i++ {
		server.viewings.entries[[32]byte{byte(i), byte(i >> 8), 1}] = &viewingReceipt{}
	}
	server.viewings.mu.Unlock()
	other := watchedMovie("capacity", "603", time.Now())
	requireViewingHeld(t, applyEvents(t, server, other))
	if posts.Load() != 1 {
		t.Fatal("capacity bypassed")
	}
}

func TestPhase1BStrictResponseReaderRejectsTruncatedStream(t *testing.T) {
	// The entire body must be read; valid JSON followed by an I/O failure does
	// not establish a complete response.
	reader := io.MultiReader(strings.NewReader(acceptedMovieHistory), failingRead{})
	var response historyWriteResponse
	if decodeWriteResponse(reader, &response) == nil {
		t.Fatal("truncated response accepted")
	}
}

type failingRead struct{}

func (failingRead) Read([]byte) (int, error) { return 0, errors.New("lost body") }

func TestPhase1BReceiptPrivacy(t *testing.T) {
	server := NewServer(nil, "test")
	event := watchedMovie("private-history", "603", time.Now())
	c := &apiClient{server: server, token: "private-token", app: appConfig{clientID: "private-app"}}
	_, _, fault := c.beginViewing(event, traktIDs{TMDB: 603})
	if fault != nil {
		t.Fatal(fault)
	}
	var inspected []string
	for key, entry := range server.viewings.entries {
		inspected = append(inspected, fmt.Sprintf("%x %x %v %v %d", key, entry.fingerprint, entry.status, entry.fault, entry.remoteHistoryID))
	}
	raw := strings.Join(inspected, " ")
	for _, secret := range []string{"private-history", "private-token", "private-app"} {
		if strings.Contains(raw, secret) {
			t.Fatal("raw value retained")
		}
	}
}

func TestPhase1BUnconfirmedHTTPStatusAndMixedMedia(t *testing.T) {
	for _, history := range []bool{false, true} {
		for _, status := range []int{http.StatusAccepted, http.StatusNonAuthoritativeInfo} {
			t.Run(fmt.Sprintf("history=%v/status=%d", history, status), func(t *testing.T) {
				posts := 0
				s := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
					posts++
					w.WriteHeader(status)
					if history {
						writeFixture(t, w, "%s", acceptedEpisodeHistory)
					} else {
						writeFixture(t, w, `{"action":"scrobble","id":123,"progress":90,"episode":{"ids":{"trakt":20}}}`)
					}
				})
				event := canonicalFixtureEvent()
				event.Completed = true
				if history {
					event.OccurredAt = timestamppb.Now()
					event.Operation = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_MARK_WATCHED
				}
				primeVerifiedScrobble(t, s, event)
				requireViewingHeld(t, applyEvents(t, s, event))
				requireViewingHeld(t, applyEvents(t, s, event))
				if posts != 1 {
					t.Fatalf("posts=%d", posts)
				}
			})
		}
	}
	t.Run("mixed media", func(t *testing.T) {
		posts := 0
		s := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
			posts++
			writeFixture(t, w, `{"action":"scrobble","id":123,"progress":90,"movie":{"ids":{"trakt":20}},"episode":{"ids":{"trakt":20}}}`)
		})
		event := canonicalFixtureEvent()
		event.Completed = true
		primeVerifiedScrobble(t, s, event)
		requireViewingHeld(t, applyEvents(t, s, event))
		requireViewingHeld(t, applyEvents(t, s, event))
		if posts != 1 {
			t.Fatalf("posts=%d", posts)
		}
	})
}
