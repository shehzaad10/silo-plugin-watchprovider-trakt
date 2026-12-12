package provider

import (
	"fmt"
	"net/http"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"google.golang.org/protobuf/proto"
)

func TestLightweightDistinctRewatchesAndUsers(t *testing.T) {
	for _, episode := range []bool{false, true} {
		for _, delay := range []time.Duration{time.Minute, 23 * time.Hour, 25 * time.Hour} {
			t.Run(fmt.Sprintf("episode=%v/delay=%v", episode, delay), func(t *testing.T) {
				var posts atomic.Int64
				s := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
					if r.Method != "POST" {
						t.Errorf("unexpected GET: %s", r.URL)
						return
					}
					posts.Add(1)
					writePlaybackFixture(t, w, r, `{}`)
				})
				base := time.Now()
				set := receiptClock(s, base)
				for user := 0; user < 2; user++ {
					for viewing := 0; viewing < 2; viewing++ {
						e := watchedMovie(fmt.Sprintf("v%d", viewing), "603", base)
						if episode {
							e = phase1bEpisode(fmt.Sprintf("v%d", viewing), base)
						}
						e.Operation = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP
						e.Completed = true
						e.DurationSeconds = 100
						e.PositionSeconds = 90
						set(base.Add(time.Duration(viewing) * delay))
						credentials := authContext(fmt.Sprintf("account-%d", user)).Credentials
						r := applyCredentialViewing(t, s, credentials, e)
						if statuses(t, r, e)[e.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
							t.Fatal(r)
						}
						if statuses(t, applyCredentialViewing(t, s, credentials, e), e)[e.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE {
							t.Fatal("same viewing repeated")
						}
					}
				}
				if posts.Load() != 4 {
					t.Fatal(posts.Load())
				}
			})
		}
	}
}

func TestLightweightConcurrentStopExport(t *testing.T) {
	for _, historyFirst := range []bool{false, true} {
		t.Run(fmt.Sprint(historyFirst), func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var posts atomic.Int64
			s := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
				posts.Add(1)
				close(entered)
				<-release
				if r.URL.Path == historyPath {
					writeFixture(t, w, "%s", acceptedMovieHistory)
				} else {
					writePlaybackFixture(t, w, r, `{}`)
				}
			})
			stop := watchedMovie("shared", "603", time.Now())
			stop.Operation = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP
			stop.Completed = true
			stop.PositionSeconds = 90
			stop.DurationSeconds = 100
			export := proto.Clone(stop).(*pluginv1.WatchSyncEvent)
			export.Operation = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_MARK_WATCHED
			export.EventId = "export-delivery"
			first, second := stop, export
			if historyFirst {
				first, second = export, stop
			}
			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				r := applyEvents(t, s, first)
				if statuses(t, r, first)[first.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
					t.Error(r)
				}
			}()
			<-entered
			requireViewingHeld(t, applyEvents(t, s, second))
			close(release)
			wg.Wait()
			if statuses(t, applyEvents(t, s, second), second)[second.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE || posts.Load() != 1 {
				t.Fatal("overlap duplicated")
			}
		})
	}
}

func TestLightweightPartialBatchAcceptedThenUnknownThenAccepted(t *testing.T) {
	n := 0
	s := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
		n++
		if n == 2 {
			w.WriteHeader(503)
			return
		}
		writeFixture(t, w, "%s", acceptedMovieHistory)
	})
	events := []*pluginv1.WatchSyncEvent{watchedMovie("a", "603", time.Now()), watchedMovie("b", "603", time.Now()), watchedMovie("c", "603", time.Now())}
	for i := 0; i < 2; i++ {
		r := applyEvents(t, s, events...)
		if r.Fault != nil || len(r.Results) != 3 {
			t.Fatal(r)
		}
		want := pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED
		if i == 1 {
			want = pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE
		}
		if r.Results[0].Status != want || r.Results[1].Status != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_RETRY || r.Results[2].Status != want {
			t.Fatal(r)
		}
	}
	if n != 3 {
		t.Fatal("unknown resent or unrelated result lost", n)
	}
}

func TestDestructiveRemovalRejectsUnverifiedIdentity(t *testing.T) {
	for _, scenario := range []string{"ambiguous movie", "wrong movie", "invalid movie ID", "wrong episode", "missing series", "multipart"} {
		t.Run(scenario, func(t *testing.T) {
			posts := 0
			s := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					posts++
					t.Error("unsafe deletion dispatched")
					return
				}
				setScrobblePagination(w)
				if scenario == "ambiguous movie" {
					writeFixture(t, w, `[{"type":"movie","movie":{"ids":{"trakt":1,"tmdb":603}}},{"type":"movie","movie":{"ids":{"trakt":2,"tmdb":603}}}]`)
				} else if scenario == "wrong episode" {
					writeFixture(t, w, `[{"type":"episode","episode":{"season":8,"number":1,"ids":{"trakt":999,"tmdb":999}}}]`)
				} else {
					writeFixture(t, w, `[{"type":"movie","movie":{"ids":{"trakt":1,"tmdb":999}}}]`)
				}
			})
			e := watchedMovie("remove", "603", time.Now())
			if scenario == "invalid movie ID" {
				e.Media.ExternalIds["tmdb"] = "-1"
			}
			if scenario == "wrong episode" || scenario == "missing series" || scenario == "multipart" {
				e = phase1bEpisode("remove", time.Now())
				if scenario == "missing series" {
					e.Media.SeriesExternalIds = nil
				}
				if scenario == "multipart" {
					e.Media.ExternalIds["tvdb"] = "304014"
				}
			}
			e.Operation = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_MARK_UNWATCHED
			r := applyEvents(t, s, e)
			if posts != 0 || len(r.Results) != 1 || r.Results[0].Status == pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
				t.Fatal(r, posts)
			}
		})
	}
}

func TestLightweightUpstream409DoesNotAcknowledgeRewatch(t *testing.T) {
	posts := 0
	s := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
		posts++
		if posts == 2 {
			w.WriteHeader(409)
			return
		}
		writePlaybackFixture(t, w, r, `{}`)
	})
	for i := 0; i < 2; i++ {
		e := movieEvent(fmt.Sprint(i), pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP, map[string]string{"tmdb": "603"})
		e.Completed = true
		e.DurationSeconds = 100
		e.PositionSeconds = 90
		r := applyEvents(t, s, e)
		if i == 0 {
			if statuses(t, r, e)[e.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
				t.Fatal(r)
			}
		} else {
			requireViewingHeld(t, r)
			requireViewingHeld(t, applyEvents(t, s, e))
		}
	}
	if posts != 2 {
		t.Fatal(posts)
	}
}

func BenchmarkLightweightReceiptCache(b *testing.B) {
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	s := NewServer(nil, "bench")
	c := receiptClient(s)
	event := watchedMovie("", "603", time.Now())
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		event.WatchHistoryId = fmt.Sprint(i)
		k, _, f := c.beginViewing(event, traktIDs{TMDB: 603})
		if f != nil {
			b.Fatal(f)
		}
		c.finishViewing(k, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED, nil, 1)
	}
	b.StopTimer()
	runtime.GC()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	b.ReportMetric(float64(s.viewings.recent.Len()), "cached")
	if after.HeapAlloc >= before.HeapAlloc {
		b.ReportMetric(float64(after.HeapAlloc-before.HeapAlloc), "retained-B")
	}
	runtime.KeepAlive(s)

}

// The plugin returns the SDK projection to an empty-host fixture. It cannot
// create rows for individual historical rewatches that the host does not expose.
func TestLightweightRestorationProjection(t *testing.T) {
	rows, err := watchedMovieStates([]byte(`{"plays":7,"last_watched_at":"2026-10-18T10:00:00Z","movie":{"ids":{"tmdb":603}}}`))
	if err != nil || len(rows) != 1 || rows[0].Watched.PlayCount != 7 || rows[0].Watched.LastWatchedAt.AsTime().Hour() != 10 {
		t.Fatal(rows, err)
	}
	s := NewServer(nil, "test")
	if len(s.viewings.entries) != 0 {
		t.Fatal("restore created plugin history")
	}
}

func TestLightweightRewatchAtCapacityAfterRotation(t *testing.T) {
	for _, episode := range []bool{false, true} {
		t.Run(fmt.Sprint(episode), func(t *testing.T) {
			posts, refreshes := 0, 0
			s := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth/token" {
					refreshes++
					writeFixture(t, w, `{"access_token":"new","refresh_token":"new-refresh","expires_in":86400}`)
					return
				}
				posts++
				writePlaybackFixture(t, w, r, `{}`)
			})
			c := receiptClient(s)
			for i := 0; i < viewingReceiptLimit; i++ {
				k, _, f := c.beginViewing(watchedMovie(fmt.Sprintf("seed-%d", i), "603", time.Now()), traktIDs{TMDB: 603})
				if f != nil {
					t.Fatal(f)
				}
				c.finishViewing(k, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED, nil, 1)
			}
			creds := authContext(testAccessToken).Credentials
			for i := 0; i < 2; i++ {
				e := watchedMovie(fmt.Sprintf("rewatch-%d", i), "603", time.Now())
				if episode {
					e = phase1bEpisode(fmt.Sprintf("rewatch-%d", i), time.Now())
				}
				e.Operation = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP
				e.Completed = true
				e.PositionSeconds = 90
				e.DurationSeconds = 100
				if i == 1 {
					creds = rotateViewingCredentials(t, s, creds)
				}
				if statuses(t, applyCredentialViewing(t, s, creds, e), e)[e.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
					t.Fatal("rewatch suppressed")
				}
			}
			if posts != 2 || refreshes != 1 || s.viewings.recent.Len() != viewingReceiptLimit {
				t.Fatal(posts, refreshes, s.viewings.recent.Len())
			}
		})
	}
}

func TestUnresolvedHoldDoesNotExpireWithConfirmedCache(t *testing.T) {
	s := NewServer(nil, "test")
	base := time.Now()
	set := receiptClock(s, base)
	c := receiptClient(s)
	e := watchedMovie("uncertain", "603", base)
	if _, _, f := c.beginViewing(e, traktIDs{TMDB: 603}); f != nil {
		t.Fatal(f)
	}
	set(base.Add(10 * 365 * 24 * time.Hour))
	if _, _, f := c.beginViewing(e, traktIDs{TMDB: 603}); f == nil || len(s.viewings.entries) != 1 {
		t.Fatal("uncertainty expired")
	}
}

func TestDestructiveEpisodeMembershipRejectsCops(t *testing.T) {
	posts := 0
	s := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts++
			t.Error("wrong series removal")
			return
		}
		setScrobblePagination(w)
		switch r.URL.Path {
		case "/search/tvdb/12016209", "/search/tmdb/7818338":
			writeFixture(t, w, `[{"type":"episode","episode":{"season":8,"number":1,"ids":{"trakt":20,"tvdb":12016209,"tmdb":7818338}}}]`)
		case "/search/tmdb/154521":
			writeFixture(t, w, `[{"type":"show","show":{"ids":{"trakt":10,"tvdb":74975,"tmdb":154521}}}]`)
		default:
			t.Errorf("unexpected lookup %s", r.URL)
			w.WriteHeader(404)
		}
	})
	e := phase1bEpisode("remove", time.Now())
	e.Operation = pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_MARK_UNWATCHED
	r := applyEvents(t, s, e)
	if posts != 0 || len(r.Results) != 1 || r.Results[0].Status != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_REJECTED {
		t.Fatal(r, posts)
	}
}
