package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"google.golang.org/protobuf/proto"
)

func applyCredentialViewing(t *testing.T, server *Server, credentials *pluginv1.WatchSyncCredentials, event *pluginv1.WatchSyncEvent) *pluginv1.WatchSyncApplyEventsResponse {
	t.Helper()
	auth := authContext(credentials.GetAccessToken())
	auth.Credentials = credentials
	if mediaKind(event.Media) == kindEpisode {
		client, fault := server.authenticatedClient(auth)
		if fault != nil {
			t.Fatal(fault)
		}
		_, fault = client.cachedScrobbleIDs(context.Background(), event.Media, func() (map[string]int, *pluginv1.WatchSyncFault) { return map[string]int{"trakt": 20}, nil })
		if fault != nil {
			t.Fatal(fault)
		}
	}
	response, err := server.ApplyEvents(context.Background(), &pluginv1.WatchSyncApplyEventsRequest{Context: auth, Events: []*pluginv1.WatchSyncEvent{event}})
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func rotateViewingCredentials(t *testing.T, server *Server, credentials *pluginv1.WatchSyncCredentials) *pluginv1.WatchSyncCredentials {
	t.Helper()
	auth := authContext(credentials.GetAccessToken())
	auth.Credentials = credentials
	response, err := server.RefreshCredentials(context.Background(), &pluginv1.WatchSyncRefreshCredentialsRequest{Context: auth})
	if err != nil || response.GetFault() != nil || response.GetCredentials() == nil {
		t.Fatal(response, err)
	}
	// Simulate the SDK host returning the complete persisted replacement on
	// subsequent RPCs, without changing any real connection.
	return proto.Clone(response.Credentials).(*pluginv1.WatchSyncCredentials)
}

func TestViewingReceiptsSurviveOAuthRotation(t *testing.T) {
	for _, episode := range []bool{false, true} {
		for _, history := range []bool{false, true} {
			for _, uncertain := range []bool{false, true} {
				t.Run(fmt.Sprintf("episode=%v/history=%v/uncertain=%v", episode, history, uncertain), func(t *testing.T) {
					writes, refreshes := 0, 0
					server := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
						if r.URL.Path == "/oauth/token" {
							refreshes++
							writeFixture(t, w, `{"access_token":"rotated-%d","refresh_token":"refresh-%d","expires_in":86400}`, refreshes, refreshes)
							return
						}
						writes++
						if uncertain {
							w.WriteHeader(503)
							return
						}
						if r.URL.Path == historyPath {
							body := acceptedMovieHistory
							if episode {
								body = acceptedEpisodeHistory
							}
							writeFixture(t, w, "%s", body)
						} else {
							if r.URL.Path != "/scrobble/stop" {
								t.Errorf("unexpected %s", r.URL.Path)
							}
							writePlaybackFixture(t, w, r, `{}`)
						}
					})
					event := watchedMovie("one-viewing", "603", time.Now())
					if episode {
						event = phase1bEpisode("one-viewing", time.Now())
					}
					if !history {
						event.Operation = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP
						event.Completed = true
						event.DurationSeconds = 100
						event.PositionSeconds = 90
					}
					credentials := authContext(testAccessToken).Credentials
					first := applyCredentialViewing(t, server, credentials, event)
					if uncertain {
						requireViewingHeld(t, first)
					} else if statuses(t, first, event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
						t.Fatal(first)
					}
					for range 2 {
						credentials = rotateViewingCredentials(t, server, credentials)
						if credentials.SecretAttributes[viewingScopeAttribute] != tokenViewingScope(testAccessToken) {
							t.Fatal("receipt namespace changed")
						}
						response := applyCredentialViewing(t, server, credentials, event)
						if uncertain {
							requireViewingHeld(t, response)
						} else if statuses(t, response, event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE {
							t.Fatal(response)
						}
					}
					if !history {
						// A later history-export delivery of the same viewing is not
						// permission to add another history row after rotation.
						event.Operation = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_MARK_WATCHED
						response := applyCredentialViewing(t, server, credentials, event)
						if uncertain {
							requireViewingHeld(t, response)
						} else if statuses(t, response, event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE {
							t.Fatal(response)
						}
					}
					if writes != 1 || refreshes != 2 {
						t.Fatalf("viewing writes=%d refreshes=%d", writes, refreshes)
					}
				})
			}
		}
	}
}

func TestViewingScopeIsolationAndMalformedAttributes(t *testing.T) {
	server := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("malformed scope dispatched a request")
		w.WriteHeader(http.StatusBadRequest)
	})
	event := watchedMovie("same-id", "603", time.Now())
	first, _ := server.authenticatedClient(authContext("one"))
	second, _ := server.authenticatedClient(authContext("two"))
	if first.viewingKey(event) == second.viewingKey(event) {
		t.Fatal("separate accounts share receipts")
	}
	for _, value := range []string{"", "bad", strings.Repeat("z", 64), strings.Repeat("a", 66)} {
		auth := authContext("one")
		auth.Credentials.SecretAttributes = map[string]string{viewingScopeAttribute: value}
		if _, fault := server.authenticatedClient(auth); fault == nil {
			t.Fatal("malformed scope silently changed namespace")
		}
		response, err := server.RefreshCredentials(context.Background(), &pluginv1.WatchSyncRefreshCredentialsRequest{Context: auth})
		if err != nil || response.GetFault() == nil {
			t.Fatal("malformed scope reached refresh")
		}
	}
}

func TestRefreshScopePreservesAttributesAndHandlesMissingOldToken(t *testing.T) {
	server := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeFixture(t, w, `{"access_token":"new-access","refresh_token":"new-refresh","expires_in":86400}`)
	})
	old := authContext(testAccessToken).Credentials
	old.SecretAttributes = map[string]string{viewingScopeAttribute: strings.Repeat("a", 64), "future_attribute": "opaque"}
	rotated := rotateViewingCredentials(t, server, old)
	if rotated.SecretAttributes[viewingScopeAttribute] != strings.Repeat("a", 64) || rotated.SecretAttributes["future_attribute"] != "opaque" {
		t.Fatal("opaque attributes dropped")
	}
	missing := authContext("").Credentials
	rotated = rotateViewingCredentials(t, server, missing)
	if rotated.SecretAttributes[viewingScopeAttribute] != tokenViewingScope("new-access") {
		t.Fatal("empty old token created a shared account scope")
	}
}

func TestRestartStillLosesCompletedViewingReceipts(t *testing.T) {
	writes := 0
	server := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/token" {
			writeFixture(t, w, `{"access_token":"rotated","refresh_token":"refresh","expires_in":86400}`)
			return
		}
		writes++
		writePlaybackFixture(t, w, r, `{}`)
	})
	event := movieEvent("restart", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, map[string]string{"tmdb": "603"})
	event.Completed = true
	event.DurationSeconds = 100
	event.PositionSeconds = 90
	credentials := authContext(testAccessToken).Credentials
	if statuses(t, applyCredentialViewing(t, server, credentials, event), event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
		t.Fatal("first completion failed")
	}
	credentials = rotateViewingCredentials(t, server, credentials)
	// The same scope persists, but the new process has no outcome evidence.
	// This intentionally characterizes the remaining production blocker.
	restarted := NewServer(server.http, "test")
	restarted.baseURL = server.baseURL
	if statuses(t, applyCredentialViewing(t, restarted, credentials, event), event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED || writes != 2 {
		t.Fatal("restart characterization changed")
	}
}

func TestInFlightViewingStaysHeldDuringRotation(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	var writes atomic.Int32
	server := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/token" {
			writeFixture(t, w, `{"access_token":"rotated","refresh_token":"refresh","expires_in":86400}`)
			return
		}
		if writes.Add(1) == 1 {
			close(entered)
		}
		<-release
		writePlaybackFixture(t, w, r, `{}`)
	})
	event := movieEvent("in-flight", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, map[string]string{"tmdb": "603"})
	event.Completed, event.DurationSeconds, event.PositionSeconds = true, 100, 90
	auth := authContext(testAccessToken)
	type outcome struct {
		response *pluginv1.WatchSyncApplyEventsResponse
		err      error
	}
	finished := make(chan outcome, 1)
	go func() {
		response, err := server.ApplyEvents(context.Background(), &pluginv1.WatchSyncApplyEventsRequest{Context: auth, Events: []*pluginv1.WatchSyncEvent{event}})
		finished <- outcome{response, err}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first write did not start")
	}
	rotated := rotateViewingCredentials(t, server, auth.Credentials)
	requireViewingHeld(t, applyCredentialViewing(t, server, rotated, event))
	once.Do(func() { close(release) })
	first := <-finished
	if first.err != nil || statuses(t, first.response, event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
		t.Fatal(first)
	}
	if got := statuses(t, applyCredentialViewing(t, server, rotated, event), event)[event.EventId]; got != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE || writes.Load() != 1 {
		t.Fatal("rotation bypassed in-flight receipt")
	}
}
