package provider

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestPhase1PlaybackValidation(t *testing.T) {
	for _, tc := range []struct {
		name                           string
		position, duration, completion float64
	}{
		{"missing duration", 0, 0, 0}, {"negative duration", 0, -1, 0}, {"negative position", -1, 100, 0},
		{"past end", 101, 100, 100}, {"nan position", math.NaN(), 100, 0}, {"infinite duration", 0, math.Inf(1), 0},
		{"nan duration", 0, math.NaN(), 0}, {"infinite position", math.Inf(1), 100, 0},
		{"negative completion", 0, 100, -1}, {"completion past end", 0, 100, 101},
		{"nan completion", 0, 100, math.NaN()}, {"infinite completion", 0, 100, math.Inf(1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests++ }))
			defer upstream.Close()
			server, _ := newTestServer(t, upstream)
			for _, op := range []pluginv1.WatchSyncOperation{pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START, pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_PAUSE, pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP} {
				event := canonicalFixtureEvent()
				event.Operation = op
				event.PositionSeconds, event.DurationSeconds, event.CompletionPercent = tc.position, tc.duration, tc.completion
				response := applyEvents(t, server, event)
				if got := statuses(t, response, event)[event.EventId]; got != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_REJECTED {
					t.Fatalf("status=%v", got)
				}
			}
			if requests != 0 {
				t.Fatalf("invalid playback made %d requests", requests)
			}
		})
	}
}

func TestPhase1ProgressBoundariesAndRedelivery(t *testing.T) {
	// Valid events retain their actual percentage, including delayed/redelivered
	// events. This verifies construction, not upstream history idempotency.
	for _, progress := range []float64{0, 1, 79.999, 80, 80.001, 100} {
		t.Run(fmt.Sprint(progress), func(t *testing.T) {
			writes := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || !strings.HasPrefix(r.URL.Path, "/scrobble/") {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				var body map[string]any
				decodeBody(t, r, &body)
				if got := body["progress"].(float64); math.Abs(got-progress) > 0.000001 {
					t.Errorf("progress=%v want=%v", got, progress)
				}
				writes++
				writePlaybackFixture(t, w, r, `{}`)
			}))
			defer upstream.Close()
			server, _ := newTestServer(t, upstream)
			server.writes = newCredentialLimiter(time.Nanosecond, 100)
			for _, op := range []pluginv1.WatchSyncOperation{pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START, pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_PAUSE, pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP} {
				event := movieEvent("boundary", op, map[string]string{"tmdb": "603"})
				event.DurationSeconds = 100
				event.PositionSeconds = progress
				event.Completed = progress >= 80
				for i := 0; i < 2; i++ {
					want := pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED
					if op == pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP && progress >= 80 && i == 1 {
						want = pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE
					}
					if got := statuses(t, applyEvents(t, server, event), event)[event.EventId]; got != want {
						t.Fatalf("status=%v", got)
					}
				}
			}
			expected := 6
			if progress >= 80 {
				expected = 5
			}
			if writes != expected {
				t.Fatalf("writes=%d", writes)
			}
		})
	}
}

func friendsPart(tvdb string, number int32) *pluginv1.WatchSyncEvent {
	event := canonicalFixtureEvent()
	event.Media.ExternalIds = map[string]string{"tvdb": tvdb}
	event.Media.SeriesExternalIds = map[string]string{"tvdb": "79168", "tmdb": "1668"}
	event.Media.SeasonNumber, event.Media.EpisodeNumber = 8, number
	event.DurationSeconds, event.PositionSeconds = 1320, 1320
	event.OccurredAt = timestamppb.New(time.Date(2026, 10, 18, 10, 0, 0, 0, time.UTC))
	return event
}

func TestPhase1FriendsPartsNeverWrite(t *testing.T) {
	for _, part := range []struct {
		id     string
		number int32
	}{{"304014", 23}, {"304015", 24}} {
		t.Run(part.id, func(t *testing.T) {
			requests := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests++; t.Errorf("unexpected request %s", r.URL) }))
			defer upstream.Close()
			server, _ := newTestServer(t, upstream)
			for _, op := range []pluginv1.WatchSyncOperation{pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START, pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_PAUSE, pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_MARK_WATCHED} {
				event := friendsPart(part.id, part.number)
				event.Operation = op
				// Even a cached or supplied canonical identity cannot bypass extent denial.
				event.Media.ExternalIds["trakt"] = "999"
				primeVerifiedScrobble(t, server, event)
				response := applyEvents(t, server, event)
				if got := statuses(t, response, event)[event.EventId]; got != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_REJECTED || !strings.Contains(response.Results[0].GetFault().GetSafeMessage(), "extent") {
					t.Fatalf("response=%v", response)
				}
			}
			if requests != 0 {
				t.Fatalf("requests=%d", requests)
			}
		})
	}
}

func TestPhase1FriendsMissingScopedEpisode(t *testing.T) {
	var routes []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		routes = append(routes, r.Method+" "+r.URL.Path)
		if r.Method != http.MethodGet {
			t.Errorf("unsafe write %s", r.URL)
			return
		}
		switch r.URL.Path {
		case "/search/tvdb/304015":
			writeFixture(t, w, `[]`)
		case "/search/tmdb/1668":
			writeFixture(t, w, `[{"type":"show","show":{"ids":{"trakt":1657,"tvdb":79168,"tmdb":1668}}}]`)
		case "/shows/1657/seasons/8/episodes/24":
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("unexpected route %s", r.URL)
		}
	}))
	defer upstream.Close()
	server, _ := newTestServer(t, upstream)
	client, fault := server.authenticatedClient(authContext(testAccessToken))
	if fault != nil {
		t.Fatal(fault)
	}
	_, fault = canonicalScrobbleEpisode(context.Background(), client, friendsPart("304015", 24).Media)
	if fault.GetCode() != pluginv1.WatchSyncFaultCode_WATCH_SYNC_FAULT_CODE_INVALID_REQUEST || len(routes) != 3 {
		t.Fatalf("fault=%v routes=%v", fault, routes)
	}
}

func TestPhase1EpisodeHistoryPreflight(t *testing.T) {
	for _, variant := range []string{"valid canonical", "conflict", "wrong show", "ambiguous", "missing scoped", "transient", "no show"} {
		t.Run(variant, func(t *testing.T) {
			writes := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					writes++
					if variant != "valid canonical" || r.URL.Path != historyPath {
						t.Errorf("unsafe write %s", r.URL)
						return
					}
					var payload map[string]any
					decodeBody(t, r, &payload)
					episodes, _ := payload["episodes"].([]any)
					if len(episodes) != 1 || jsonString(episodes[0].(map[string]any)["ids"]) != `{"trakt":20}` || payload["shows"] != nil {
						t.Errorf("noncanonical payload: %+v", payload)
					}
					writeFixture(t, w, `{"added":{"movies":0,"episodes":1},"updated":{"movies":0,"episodes":0},"not_found":{}}`)
					return
				}
				switch r.URL.Path {
				case "/search/tvdb/123":
					switch variant {
					case "transient":
						w.WriteHeader(503)
					case "ambiguous":
						writeFixture(t, w, `[{"type":"episode"},{"type":"episode"}]`)
					case "conflict":
						writeFixture(t, w, `[{"type":"episode","episode":{"season":1,"number":2,"ids":{"trakt":20,"tvdb":456}}}]`)
					default:
						writeFixture(t, w, `[{"type":"episode","episode":{"season":1,"number":2,"ids":{"trakt":20,"tvdb":123}}}]`)
					}
				case "/search/tvdb/999":
					id := 999
					if variant == "wrong show" {
						id = 74975
					}
					writeFixture(t, w, `[{"type":"show","show":{"ids":{"trakt":10,"tvdb":%d}}}]`, id)
				case "/shows/10/seasons/1/episodes/2":
					if variant == "missing scoped" {
						w.WriteHeader(404)
						return
					}
					writeFixture(t, w, `{"season":1,"number":2,"ids":{"trakt":20,"tvdb":123}}`)
				case historyPath:
					w.Header().Set("X-Pagination-Page-Count", "1")
					if variant == "missing remote canonical" {
						writeFixture(t, w, `[{"id":1,"type":"episode","watched_at":"2026-10-18T10:00:00Z","episode":{"ids":{"tvdb":123}}}]`)
					} else if variant == "already present" || writes > 0 {
						writeFixture(t, w, `[{"id":1,"type":"episode","watched_at":"2026-10-18T10:00:00Z","episode":{"season":1,"number":2,"ids":{"trakt":20}}}]`)
					} else {
						writeFixture(t, w, `[]`)
					}
				default:
					t.Errorf("unexpected request %s", r.URL)
				}
			}))
			defer upstream.Close()
			server, _ := newTestServer(t, upstream)
			event := canonicalFixtureEvent()
			event.Operation = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_MARK_WATCHED
			event.Media.ExternalIds = map[string]string{"tvdb": "123"}
			event.Media.SeriesExternalIds = map[string]string{"tvdb": "999"}
			event.Media.SeasonNumber, event.Media.EpisodeNumber = 1, 2
			event.OccurredAt = timestamppb.New(time.Date(2026, 10, 18, 10, 0, 30, 0, time.UTC))
			if variant == "no show" {
				event.Media.SeriesExternalIds = nil
			}
			want := pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_REJECTED
			switch variant {
			case "transient", "ambiguous", "missing remote canonical":
				want = pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_RETRY
			case "valid canonical":
				want = pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED
			case "already present":
				want = pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE
			}
			for i := 0; i < 2; i++ {
				response := applyEvents(t, server, event)
				if variant == "valid canonical" && i == 1 {
					want = pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE
				}
				if got := statuses(t, response, event)[event.EventId]; got != want {
					t.Fatalf("response=%v want=%v", response, want)
				}
			}
			expectedWrites := 0
			if variant == "valid canonical" {
				expectedWrites = 1
			}
			if writes != expectedWrites {
				t.Fatalf("writes=%d want=%d", writes, expectedWrites)
			}
		})
	}
}

func TestPhase1OAuthOptionalSecret(t *testing.T) {
	for _, secret := range []string{"", testClientSecret} {
		t.Run(strconv.FormatBool(secret != ""), func(t *testing.T) {
			var paths []string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				var body map[string]string
				decodeBody(t, r, &body)
				if body["client_id"] != testClientID {
					t.Errorf("missing client ID")
				}
				got, present := body["client_secret"]
				if r.URL.Path == deviceCodePath {
					if present {
						t.Error("secret in device-code request")
					}
				} else if present != (secret != "") || got != secret {
					t.Error("incorrect secret presence")
				}
				switch r.URL.Path {
				case deviceCodePath:
					writeFixture(t, w, `{"device_code":"device","user_code":"user","verification_url":"https://trakt.tv/activate","expires_in":600,"interval":5}`)
				case deviceTokenPath:
					writeFixture(t, w, `{"access_token":"access-new","refresh_token":"refresh-new","expires_in":86400}`)
				case "/oauth/token":
					if body["refresh_token"] != testRefreshToken || body["grant_type"] != "refresh_token" {
						t.Error("bad refresh request")
					}
					writeFixture(t, w, `{"access_token":"rotated-access","refresh_token":"rotated-refresh","expires_in":86400}`)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			}))
			defer upstream.Close()
			server, _ := newTestServer(t, upstream)
			config := providerConfig()
			config.SecretValues = map[string]string{configClientSecret: secret}
			start, _ := server.DeviceAuthorization().Start(context.Background(), &pluginv1.WatchSyncDeviceAuthorizationServiceStartRequest{CapabilityId: capabilityID, ProviderConfig: config})
			if start.GetFault() != nil {
				t.Fatal(start.GetFault())
			}
			poll, _ := server.DeviceAuthorization().Poll(context.Background(), &pluginv1.WatchSyncDeviceAuthorizationServicePollRequest{CapabilityId: capabilityID, ProviderConfig: config, ProviderState: start.ProviderState})
			if poll.GetCredentials().GetRefreshToken() != "refresh-new" {
				t.Fatalf("poll failed")
			}
			auth := authContext(testAccessToken)
			auth.ProviderConfig = config
			refreshed, _ := server.RefreshCredentials(context.Background(), &pluginv1.WatchSyncRefreshCredentialsRequest{Context: auth})
			if refreshed.GetFault() != nil || refreshed.GetCredentials().GetRefreshToken() != "rotated-refresh" {
				t.Fatal("refresh failed")
			}
			if auth.Credentials.RefreshToken != testRefreshToken {
				t.Fatal("input credentials mutated")
			}
			if len(paths) != 3 {
				t.Fatalf("requests=%v", paths)
			}
		})
	}
}

func TestPhase1MixedHistoryBatchKeepsMovieAndRejectsUnsafeEpisode(t *testing.T) {
	fake, server := newFakeHistory(t)
	at := time.Date(2026, 10, 18, 10, 0, 0, 0, time.UTC)
	movie := watchedMovie("safe-movie", "603", at)
	episode := friendsPart("304015", 24)
	episode.EventId = "unsafe-episode"
	episode.Operation = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_MARK_WATCHED
	response := applyEvents(t, server, movie, episode, episode)
	got := statuses(t, response, movie, episode, episode)
	if got[movie.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED || got[episode.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_REJECTED {
		t.Fatalf("response=%v", response)
	}
	if len(fake.posts) != 1 || len(fake.posts[0].Movies) != 1 || len(fake.posts[0].Episodes) != 0 || len(fake.posts[0].Shows) != 0 {
		t.Fatalf("unsafe batch=%+v", fake.posts)
	}
	for _, result := range response.Results[1:] {
		if result.GetStatus() != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_REJECTED {
			t.Fatalf("duplicate result=%v", result)
		}
	}
}

func TestPhase1UnknownShowKeysCannotEstablishMembership(t *testing.T) {
	for _, ids := range []map[string]string{nil, {}, {"unknown": "123"}, {"trakt": "0"}, {"tvdb": "0", "tmdb": "0"}} {
		if hasScrobbleShowIdentity(ids) {
			t.Fatalf("unverified show=%v", ids)
		}
	}
}

func TestPhase1HistoryDiagnosticPrivacy(t *testing.T) {
	var logs bytes.Buffer
	server := NewServer(nil, "test").WithLogger(slog.New(slog.NewJSONHandler(&logs, nil)))
	server.historyPreflightDiagnostic(context.Background(), permanentFault("conflicting IDs secret-title secret-token /shows/1234"))
	if !strings.Contains(logs.String(), "conflicting_ids") {
		t.Fatal("missing fixed reason")
	}
	for _, secret := range []string{"secret-title", "secret-token", "1234", "/shows/"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("diagnostic leaked %s", secret)
		}
	}
}
