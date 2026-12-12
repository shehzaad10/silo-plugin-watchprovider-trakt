package provider

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

// Successful HTTP responses acknowledge delivery; validation separately records identity concerns.
// Unverifiable accepted responses are held, never acknowledged as completed.
func TestScrobbleReviewUnverifiedResponses(t *testing.T) {
	for _, body := range []string{"", `{}`, `null`, `{"episode":null}`, `{"episode":{"ids":{"trakt":999}}}`, `{"show":{"ids":{"tvdb":999}}}`, `{"episode":{}} garbage`} {
		t.Run(body, func(t *testing.T) {
			posts := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				posts++
				w.WriteHeader(201)
				_, _ = w.Write([]byte(body))
			}))
			defer upstream.Close()
			server, _ := newTestServer(t, upstream)
			event := reviewScrobbleEvent()
			primeVerifiedScrobble(t, server, event)
			for range 2 {
				requireViewingHeld(t, applyEvents(t, server, event))
			}
			if posts != 1 {
				t.Fatalf("posts=%d", posts)
			}
		})
	}
}
func TestScrobbleSuccessfulMalformedResponseDoesNotRedispatch(t *testing.T) {
	posts := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts++
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"episode":`))
	}))
	defer upstream.Close()
	server, _ := newTestServer(t, upstream)
	event := reviewScrobbleEvent()
	primeVerifiedScrobble(t, server, event)
	for range 2 {
		requireViewingHeld(t, applyEvents(t, server, event))
	}
	if posts != 1 {
		t.Fatalf("posts=%d", posts)
	}
}

func TestScrobbleReviewLookupCounts(t *testing.T) {
	for _, tc := range []struct {
		name  string
		own   map[string]string
		reads int
	}{
		{"single ID", map[string]string{"tvdb": "123"}, 3},
		{"two IDs", map[string]string{"trakt": "20", "tvdb": "123"}, 3},
		{"show fallback", nil, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads, posts := 0, 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				setScrobblePagination(w)
				if r.Method == http.MethodPost {
					posts++
					writePlaybackFixture(t, w, r, `{"episode":{"ids":{"trakt":20,"tvdb":123}}}`)
					return
				}
				reads++
				switch r.URL.Path {
				case "/search/trakt/20", "/search/tvdb/123":
					writePlaybackFixture(t, w, r, `[{"type":"episode","episode":{"ids":{"trakt":20,"tvdb":123}}}]`)
				case "/search/tvdb/10":
					writePlaybackFixture(t, w, r, `[{"type":"show","show":{"ids":{"trakt":1,"tvdb":10}}}]`)
				case "/shows/1/seasons/1/episodes/2":
					writePlaybackFixture(t, w, r, `{"season":1,"number":2,"ids":{"trakt":20,"tvdb":123}}`)
				default:
					t.Errorf("unexpected lookup %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer upstream.Close()
			server, _ := newTestServer(t, upstream)
			server.writes = newCredentialLimiter(time.Nanosecond, 100)
			for _, op := range []pluginv1.WatchSyncOperation{
				pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START,
				pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_PAUSE,
				pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP,
			} {
				event := reviewScrobbleEvent()
				event.Operation, event.Media.ExternalIds = op, tc.own
				if got := statuses(t, applyEvents(t, server, event), event)[event.EventId]; got != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
					t.Fatalf("status = %v", got)
				}
			}
			if reads != tc.reads || posts != 3 {
				t.Fatalf("GETs/POSTs = %d/%d, want %d/3", reads, posts, tc.reads)
			}
		})
	}
}

func TestScrobbleReviewPaginationHeaders(t *testing.T) {
	for _, tc := range []struct {
		name   string
		header http.Header
		want   bool
	}{
		{"complete", http.Header{"X-Pagination-Page": {"1"}, "X-Pagination-Page-Count": {"1"}, "X-Pagination-Item-Count": {"1"}, "X-Pagination-Limit": {"2"}}, true},
		{"missing", http.Header{}, true},
		{"one", http.Header{"X-Pagination-Page-Count": {"1"}}, false},
		{"multiple", http.Header{"X-Pagination-Page-Count": {"2"}}, false},
		{"malformed", http.Header{"X-Pagination-Page-Count": {"bad"}}, false},
		{"zero", http.Header{"X-Pagination-Page-Count": {"0"}}, false},
		{"negative", http.Header{"X-Pagination-Page-Count": {"-1"}}, false},
		{"contradictory item count", http.Header{"X-Pagination-Item-Count": {"3"}}, false},
		{"wrong page", http.Header{"X-Pagination-Page-Count": {"1"}, "X-Pagination-Page": {"2"}}, false},
		{"duplicate counts", http.Header{"X-Pagination-Page-Count": {"1", "2"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := singleScrobbleLookupPage(tc.header); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestScrobblePaginationRejectsEachInvalidField(t *testing.T) {
	for _, key := range []string{"X-Pagination-Page", "X-Pagination-Page-Count", "X-Pagination-Item-Count", "X-Pagination-Limit"} {
		for _, value := range []string{"", "bad", "-1", "0", "1, 2", "9999999999999999999999999999"} {
			header := http.Header{"X-Pagination-Page": {"1"}, "X-Pagination-Page-Count": {"1"}, "X-Pagination-Item-Count": {"1"}, "X-Pagination-Limit": {"2"}}
			header.Set(key, value)
			if singleScrobbleLookupPage(header) {
				t.Errorf("accepted %s=%q", key, value)
			}
		}
		header := http.Header{"X-Pagination-Page": {"1"}, "X-Pagination-Page-Count": {"1"}, "X-Pagination-Item-Count": {"1"}, "X-Pagination-Limit": {"2"}}
		header.Add(key, "2")
		if singleScrobbleLookupPage(header) {
			t.Errorf("accepted duplicate %s", key)
		}
	}
}

func reviewScrobbleEvent() *pluginv1.WatchSyncEvent {
	return &pluginv1.WatchSyncEvent{EventId: "review-stop", WatchHistoryId: "review-history", Operation: pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP,
		PositionSeconds: 1100, DurationSeconds: 1200, Completed: true,
		Media: &pluginv1.WatchSyncMedia{MediaType: pluginv1.WatchSyncMediaType_WATCH_SYNC_MEDIA_TYPE_EPISODE,
			ExternalIds: map[string]string{"tvdb": "123"}, SeriesExternalIds: map[string]string{"tvdb": "10"}, SeasonNumber: 1, EpisodeNumber: 2}}
}

func TestScrobbleIdentityOutcomes(t *testing.T) {
	payload := map[string]any{"episode": map[string]any{"ids": map[string]int{"tvdb": 123}}}
	for _, tc := range []struct {
		name    string
		show    *traktShow
		episode *traktEpisode
		want    scrobbleIdentityOutcome
	}{
		{"verified alternate numbering", nil, &traktEpisode{Season: 9, Number: 9, IDs: traktIDs{TVDB: 123}}, scrobbleVerified},
		{"missing identity", nil, &traktEpisode{}, scrobbleUnverifiable},
		{"wrong namespace", nil, &traktEpisode{IDs: traktIDs{Trakt: 999}}, scrobbleUnverifiable},
		{"episode mismatch", nil, &traktEpisode{IDs: traktIDs{TVDB: 456}}, scrobbleMismatch},
		{"show mismatch alone", &traktShow{IDs: traktIDs{TVDB: 999}}, nil, scrobbleMismatch},
		{"show mismatch with correct episode", &traktShow{IDs: traktIDs{TVDB: 999}}, &traktEpisode{IDs: traktIDs{TVDB: 123}}, scrobbleMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := validateScrobbleIdentity(reviewScrobbleEvent().Media, payload, tc.show, tc.episode); got != tc.want {
				t.Fatalf("outcome=%v want %v", got, tc.want)
			}
		})
	}
}

func setScrobblePagination(w http.ResponseWriter) {
	w.Header().Set("X-Pagination-Page", "1")
	w.Header().Set("X-Pagination-Page-Count", "1")
	w.Header().Set("X-Pagination-Item-Count", "1")
	w.Header().Set("X-Pagination-Limit", "2")
}
