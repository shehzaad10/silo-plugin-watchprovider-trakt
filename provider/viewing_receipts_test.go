package provider

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

func receiptClock(server *Server, initial time.Time) func(time.Time) {
	var clock atomic.Int64
	clock.Store(initial.UnixNano())
	server.now = func() time.Time { return time.Unix(0, clock.Load()).UTC() }
	return func(at time.Time) { clock.Store(at.UnixNano()) }
}

func receiptClient(server *Server) *apiClient {
	return &apiClient{server: server, token: testAccessToken, app: appConfig{clientID: testClientID}}
}

func TestViewingCacheBoundedLongRunning(t *testing.T) {
	posts := 0
	server := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) { posts++; writeFixture(t, w, "%s", acceptedMovieHistory) })
	base := time.Now().UTC()
	setClock := receiptClock(server, base)
	for i := 0; i < 10000; i++ {
		event := watchedMovie(fmt.Sprint(i), "603", base)
		response := applyEvents(t, server, event)
		if statuses(t, response, event)[event.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
			t.Fatal(response)
		}
	}
	if posts != 10000 || server.viewings.recent.Len() != viewingReceiptLimit || len(server.viewings.entries) != viewingReceiptLimit {
		t.Fatal(posts, len(server.viewings.entries))
	}
	last := watchedMovie("9999", "603", base)
	if statuses(t, applyEvents(t, server, last), last)[last.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE {
		t.Fatal("recent replay")
	}
	// LRU eviction permits an old replay; this is deliberately best effort.
	first := watchedMovie("0", "603", base)
	if statuses(t, applyEvents(t, server, first), first)[first.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
		t.Fatal("eviction blocked")
	}
	setClock(base.Add(viewingReceiptTTL))
	if statuses(t, applyEvents(t, server, last), last)[last.EventId] != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED || len(server.viewings.entries) != 1 {
		t.Fatal("expiry failed")
	}
}

func TestViewingCacheLRUAndFixedExpiry(t *testing.T) {
	server := NewServer(nil, "test")
	base := time.Now()
	set := receiptClock(server, base)
	c := receiptClient(server)
	for i := 0; i < viewingReceiptLimit; i++ {
		k, _, f := c.beginViewing(watchedMovie(fmt.Sprint(i), "603", base), traktIDs{TMDB: 603})
		if f != nil {
			t.Fatal(f)
		}
		c.finishViewing(k, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED, nil, 1)
	}
	first := watchedMovie("0", "603", base)
	c.beginViewing(first, traktIDs{TMDB: 603})
	k, _, f := c.beginViewing(watchedMovie("extra", "603", base), traktIDs{TMDB: 603})
	if f != nil {
		t.Fatal(f)
	}
	c.finishViewing(k, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED, nil, 1)
	if server.viewings.entries[c.viewingKey(first)] == nil || server.viewings.entries[c.viewingKey(watchedMovie("1", "603", base))] != nil {
		t.Fatal("not LRU")
	}
	set(base.Add(viewingReceiptTTL))
	_, r, f := c.beginViewing(first, traktIDs{TMDB: 603})
	if r != nil || f != nil {
		t.Fatal("touch extended lifetime")
	}
}

func TestUnresolvedCapacityAndPartialBatch(t *testing.T) {
	posts := 0
	server := phase1bServer(t, func(w http.ResponseWriter, r *http.Request) {
		posts++
		if posts <= unresolvedViewingLimit {
			w.WriteHeader(503)
			return
		}
		writeFixture(t, w, "%s", acceptedMovieHistory)
	})
	for i := 0; i < unresolvedViewingLimit; i++ {
		requireViewingHeld(t, applyEvents(t, server, watchedMovie(fmt.Sprint(i), "603", time.Now())))
	}
	requireViewingHeld(t, applyEvents(t, server, watchedMovie("new", "603", time.Now())))
	if posts != unresolvedViewingLimit || server.viewings.recent.Len() != 0 {
		t.Fatal("unresolved evicted")
	}
	// Confirmation can free an in-flight slot; unrelated known results survive.
	c := receiptClient(server)
	key := c.viewingKey(watchedMovie("0", "603", time.Now()))
	c.finishViewing(key, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED, nil, 1)
	good := watchedMovie("good", "603", time.Now())
	held := watchedMovie("1", "603", time.Now())
	response, err := server.ApplyEvents(context.Background(), &pluginv1.WatchSyncApplyEventsRequest{Context: authContext(testAccessToken), Events: []*pluginv1.WatchSyncEvent{held, good}})
	if err != nil || response.Fault != nil || len(response.Results) != 2 || response.Results[0].Status != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_RETRY || response.Results[1].Status != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
		t.Fatal(response, err)
	}
}
