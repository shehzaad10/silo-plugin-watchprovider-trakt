package provider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

func TestScrobbleResolutionCacheScopeAndExpiry(t *testing.T) {
	s := NewServer(nil, "test")
	now := time.Now()
	s.now = func() time.Time { return now }
	c := &apiClient{server: s, token: "fixture", app: appConfig{clientID: "fixture-app"}}
	media := reviewScrobbleEvent().Media
	calls := 0
	resolve := func() (map[string]int, *pluginv1.WatchSyncFault) { calls++; return map[string]int{"trakt": calls}, nil }
	get := func() map[string]int {
		t.Helper()
		ids, fault := c.cachedScrobbleIDs(context.Background(), media, resolve)
		if fault != nil {
			t.Fatal(fault)
		}
		return ids
	}
	get()["trakt"] = 999 // Callers cannot mutate cached IDs.
	if get()["trakt"] != 1 || calls != 1 {
		t.Fatal("cache reuse or ownership failed")
	}
	now = now.Add(scrobbleResolutionTTL)
	get()
	media.EpisodeNumber++
	get()
	media.SeriesExternalIds["tvdb"] = "11"
	get()
	media.ExternalIds["tvdb"] = "124"
	get()
	c.token = "other-fixture"
	get()
	c.app.clientID = "other-app"
	get()
	s.baseURL = "http://other.invalid"
	get()
	if calls != 8 {
		t.Fatalf("resolutions=%d, want 8", calls)
	}
	c.invalidateScrobbleIDs(media)
	get()
	if calls != 9 {
		t.Fatal("explicit mismatch did not invalidate cached resolution")
	}
}

func TestScrobbleResolutionCacheDoesNotCacheFailures(t *testing.T) {
	c := &apiClient{server: NewServer(nil, "test")}
	calls := 0
	resolve := func() (map[string]int, *pluginv1.WatchSyncFault) { calls++; return nil, temporaryFault("fixture") }
	for range 2 {
		c.cachedScrobbleIDs(context.Background(), reviewScrobbleEvent().Media, resolve)
	}
	if calls != 2 {
		t.Fatalf("calls=%d", calls)
	}
}

func TestScrobbleResolutionConcurrentRequests(t *testing.T) {
	c := &apiClient{server: NewServer(nil, "test")}
	var calls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	resolve := func() (map[string]int, *pluginv1.WatchSyncFault) {
		if calls.Add(1) == 1 {
			close(entered)
		}
		<-release
		return map[string]int{"trakt": 20}, nil
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ids, fault := c.cachedScrobbleIDs(context.Background(), reviewScrobbleEvent().Media, resolve)
			if fault != nil || ids["trakt"] != 20 {
				t.Errorf("ids=%v fault=%v", ids, fault)
			}
		}()
	}
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, fault := c.cachedScrobbleIDs(ctx, reviewScrobbleEvent().Media, resolve); fault == nil {
		t.Error("canceled waiter succeeded")
	}
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("resolutions=%d", calls.Load())
	}
}

func TestScrobbleLookupRespectsSharedLimiterDeadline(t *testing.T) {
	s := NewServer(nil, "test")
	s.pages = newCredentialLimiter(time.Hour, 1)
	if err := s.pages.Wait(context.Background(), "fixture"); err != nil {
		t.Fatal(err)
	}
	c := &apiClient{server: s, token: "fixture"}
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	_, _, fault := c.scrobbleLookup(ctx, "/unused", nil, nil)
	if fault.GetCode() != pluginv1.WatchSyncFaultCode_WATCH_SYNC_FAULT_CODE_RATE_LIMITED {
		t.Fatalf("fault=%v", fault)
	}
}

func TestScrobbleDecodeFailurePreservesSuccess(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Fixture", "preserved")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"episode":`))
	}))
	defer upstream.Close()
	s, _ := newTestServer(t, upstream)
	c := &apiClient{server: s}
	var out struct{ Episode *traktEpisode }
	status, header, fault := c.do(context.Background(), http.MethodPost, "/scrobble/stop", nil, nil, &out)
	if status != http.StatusCreated || header.Get("X-Fixture") != "preserved" || fault == nil {
		t.Fatalf("status=%d header=%v fault=%v", status, header, fault)
	}
}

type scrobbleFailingTransport struct{}

func (scrobbleFailingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("fixture transport failure")
}

func TestScrobbleTransportUncertaintyIsTemporary(t *testing.T) {
	s := NewServer(&http.Client{Transport: scrobbleFailingTransport{}}, "test")
	c := &apiClient{server: s}
	_, _, fault := c.do(context.Background(), http.MethodPost, "/scrobble/stop", nil, nil, nil)
	if fault.GetCode() != pluginv1.WatchSyncFaultCode_WATCH_SYNC_FAULT_CODE_TEMPORARY {
		t.Fatalf("fault=%v", fault)
	}
}
