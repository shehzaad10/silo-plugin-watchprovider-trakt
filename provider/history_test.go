package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

// fakeHistory is a Trakt history: GET /sync/history lists the plays inside
// start_at..end_at one per page, and POST /sync/history stores every play it
// is sent, a repeat included, without provider-side duplicate suppression.
type fakeHistory struct {
	mu      sync.Mutex
	t       *testing.T
	plays   []fakePlay
	gets    []string
	posts   []traktHistoryPayload
	removes []traktHistoryRemovePayload
	nextID  int64
}

type fakePlay struct {
	id        int64
	kind      string
	ids       traktIDs
	show      traktIDs
	season    int
	number    int
	watchedAt time.Time
}

func (f *fakeHistory) add(play fakePlay) {
	f.nextID++
	play.id = f.nextID
	play.watchedAt = play.watchedAt.UTC()
	f.plays = append(f.plays, play)
}

func (f *fakeHistory) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.t
	setScrobblePagination(w)
	switch {
	case r.Method == "GET" && (r.URL.Path == "/search/imdb/tt123" || r.URL.Path == "/search/tmdb/456"):
		writeFixture(t, w, `[{"type":"movie","movie":{"ids":{"trakt":7,"imdb":"tt123","tmdb":456}}}]`)
	case r.Method == http.MethodGet && r.URL.Path == "/search/tvdb/349232":
		writeFixture(t, w, `[{"type":"episode","episode":{"season":1,"number":2,"ids":{"trakt":9,"tvdb":349232}}}]`)
	case r.Method == http.MethodGet && (r.URL.Path == "/search/tvdb/79126" || r.URL.Path == "/search/tmdb/1438"):
		writeFixture(t, w, `[{"type":"show","show":{"ids":{"trakt":2,"tvdb":79126,"tmdb":1438}}}]`)
	case r.Method == http.MethodGet && r.URL.Path == "/shows/2/seasons/1/episodes/2":
		writeFixture(t, w, `{"season":1,"number":2,"ids":{"trakt":9,"tvdb":349232}}`)
	case r.Method == http.MethodGet && r.URL.Path == historyPath:
		query := r.URL.Query()
		f.gets = append(f.gets, query.Get("start_at")+".."+query.Get("end_at")+"#"+query.Get("page"))
		from, errFrom := time.Parse(traktTimeFormat, query.Get("start_at"))
		to, errTo := time.Parse(traktTimeFormat, query.Get("end_at"))
		if errFrom != nil || errTo != nil || query.Get("limit") != "250" {
			t.Errorf("history query = %s", r.URL.RawQuery)
		}
		var rows []map[string]any
		for _, play := range f.plays {
			if play.watchedAt.Before(from) || play.watchedAt.After(to) {
				continue
			}
			row := map[string]any{"id": play.id, "type": play.kind, "watched_at": play.watchedAt.Format(traktTimeFormat)}
			if play.kind == "movie" {
				row["movie"] = map[string]any{"ids": play.ids}
			} else {
				row["show"] = map[string]any{"ids": play.show}
				row["episode"] = map[string]any{"season": play.season, "number": play.number, "ids": play.ids}
			}
			rows = append(rows, row)
		}
		w.Header().Set("X-Pagination-Page-Count", "1")
		w.Header().Set("X-Pagination-Item-Count", fmt.Sprint(len(rows)))
		if rows == nil {
			rows = []map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(rows)
	case r.Method == http.MethodPost && r.URL.Path == historyPath:
		var payload traktHistoryPayload
		decodeBody(t, r, &payload)
		f.posts = append(f.posts, payload)
		for _, movie := range payload.Movies {
			at, _ := time.Parse(time.RFC3339, movie.WatchedAt)
			f.add(fakePlay{kind: "movie", ids: movie.IDs, watchedAt: at})
		}
		for _, episode := range payload.Episodes {
			at, _ := time.Parse(time.RFC3339, episode.WatchedAt)
			f.add(fakePlay{kind: "episode", ids: episode.IDs, show: traktIDs{TVDB: 79126}, season: 1, number: 2, watchedAt: at})
		}
		w.WriteHeader(http.StatusCreated)
		writeFixture(t, w, `{"added":{"movies":%d,"episodes":%d},"updated":{"movies":0,"episodes":0},"not_found":{}}`, len(payload.Movies), len(payload.Episodes))
	case r.Method == http.MethodPost && r.URL.Path == historyPath+"/remove":
		var payload traktHistoryRemovePayload
		decodeBody(t, r, &payload)
		f.removes = append(f.removes, payload)
		_, _ = w.Write([]byte(`{"deleted":{}}`))
	default:
		t.Errorf("unexpected request %s %s", r.Method, r.URL)
		http.NotFound(w, r)
	}
}

func newFakeHistory(t *testing.T) (*fakeHistory, *Server) {
	t.Helper()
	fake := &fakeHistory{t: t}
	upstream := httptest.NewServer(fake)
	t.Cleanup(upstream.Close)
	server, _ := newTestServer(t, upstream)
	server.writes = newCredentialLimiter(time.Nanosecond, 100)
	return fake, server
}

func TestApplyUnwatchedSendsTraktRemovePayload(t *testing.T) {
	t.Parallel()
	fake, server := newFakeHistory(t)
	movie := movieEvent("unwatched:history-1", pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_MARK_UNWATCHED, map[string]string{"imdb": "tt123", "tmdb": "456"})
	episode := &pluginv1.WatchSyncEvent{
		EventId:         "unwatched:history-2",
		Operation:       pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_MARK_UNWATCHED,
		ProviderItemKey: "show:tvdb:79126:s1:e2",
		Media: &pluginv1.WatchSyncMedia{
			MediaType:         pluginv1.WatchSyncMediaType_WATCH_SYNC_MEDIA_TYPE_EPISODE,
			SeriesExternalIds: map[string]string{"tvdb": "79126"},
			SeasonNumber:      1, EpisodeNumber: 2,
		},
	}
	got := statuses(t, applyEvents(t, server, movie, episode), movie, episode)
	for id, status := range got {
		if status != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
			t.Errorf("%s = %v", id, status)
		}
	}
	if len(fake.removes) != 1 {
		t.Fatalf("removes = %+v", fake.removes)
	}
	payload := fake.removes[0]
	if len(payload.Movies) != 1 || payload.Movies[0].IDs.Trakt != 7 || len(payload.Episodes) != 1 || payload.Episodes[0].IDs.Trakt != 9 || len(payload.Shows) != 0 {
		t.Fatalf("unsafe remove scope: %+v", payload)
	}

}

func episodePlay(own, series traktIDs, season, number int, at time.Time) localPlay {
	return localPlay{kind: kindEpisode, own: own, series: series, season: season, episode: number, watchedAt: at}
}

func TestHistoryPayloadsIncludeTVDBOnlyMovieIDs(t *testing.T) {
	t.Parallel()
	play := localPlay{kind: kindMovie, own: traktIDs{TVDB: 12345}, watchedAt: time.Date(2026, 5, 4, 12, 0, 0, 0, time.UTC)}
	if payload := historyPayload([]localPlay{play}); len(payload.Movies) != 1 || payload.Movies[0].IDs.TVDB != 12345 {
		t.Fatalf("add payload movies = %#v", payload.Movies)
	}
	if payload := historyRemovePayload([]localPlay{play}); len(payload.Movies) != 1 || payload.Movies[0].IDs.TVDB != 12345 {
		t.Fatalf("remove payload movies = %#v", payload.Movies)
	}
}

func TestHistoryEpisodeWithoutOwnIDsUsesNestedShowFallback(t *testing.T) {
	t.Parallel()
	play := episodePlay(traktIDs{}, traktIDs{TMDB: 999}, 2, 5, time.Date(2026, 5, 4, 12, 0, 0, 0, time.UTC))

	add, _ := json.Marshal(historyPayload([]localPlay{play}))
	if want := `{"shows":[{"ids":{"trakt":0,"slug":"","imdb":"","tmdb":999,"tvdb":0},"seasons":[{"number":2,"episodes":[{"number":5,"watched_at":"2026-05-04T12:00:00Z"}]}]}]}`; string(add) != want {
		t.Fatalf("add payload = %s\nwant %s", add, want)
	}
	remove, _ := json.Marshal(historyRemovePayload([]localPlay{play}))
	if want := `{"shows":[{"ids":{"trakt":0,"slug":"","imdb":"","tmdb":999,"tvdb":0},"seasons":[{"number":2,"episodes":[{"number":5}]}]}]}`; string(remove) != want {
		t.Fatalf("remove payload = %s\nwant %s", remove, want)
	}
}

func TestHistoryNestedFallbackMergesEpisodesBySeason(t *testing.T) {
	t.Parallel()
	plays := []localPlay{
		episodePlay(traktIDs{}, traktIDs{TMDB: 999}, 1, 3, time.Date(2026, 5, 4, 12, 0, 0, 0, time.UTC)),
		episodePlay(traktIDs{}, traktIDs{TMDB: 999}, 1, 4, time.Date(2026, 5, 5, 12, 0, 0, 0, time.UTC)),
		episodePlay(traktIDs{}, traktIDs{TMDB: 999}, 2, 1, time.Date(2026, 5, 6, 12, 0, 0, 0, time.UTC)),
	}
	add := historyPayload(plays)
	if len(add.Shows) != 1 || len(add.Shows[0].Seasons) != 2 || len(add.Shows[0].Seasons[0].Episodes) != 2 ||
		add.Shows[0].Seasons[0].Episodes[0].Number != 3 || add.Shows[0].Seasons[0].Episodes[1].Number != 4 {
		t.Fatalf("add payload = %+v", add.Shows)
	}
	remove := historyRemovePayload(plays)
	if len(remove.Shows) != 1 || len(remove.Shows[0].Seasons) != 2 || len(remove.Shows[0].Seasons[0].Episodes) != 2 {
		t.Fatalf("remove payload = %+v", remove.Shows)
	}
}

func TestHistoryEpisodeWithRealIDsKeepsEpisodeIDs(t *testing.T) {
	t.Parallel()
	play := episodePlay(traktIDs{TVDB: 54321}, traktIDs{TMDB: 999}, 2, 5, time.Date(2026, 5, 4, 12, 0, 0, 0, time.UTC))
	add, _ := json.Marshal(historyPayload([]localPlay{play}))
	if want := `{"episodes":[{"watched_at":"2026-05-04T12:00:00Z","ids":{"trakt":0,"slug":"","imdb":"","tmdb":0,"tvdb":54321}}]}`; string(add) != want {
		t.Fatalf("add payload = %s\nwant %s", add, want)
	}
	remove, _ := json.Marshal(historyRemovePayload([]localPlay{play}))
	if !bytes.Contains(remove, []byte(`"episodes":[{"ids":{"trakt":0,"slug":"","imdb":"","tmdb":0,"tvdb":54321}}]`)) || bytes.Contains(remove, []byte("shows")) {
		t.Fatalf("remove payload = %s", remove)
	}
}
