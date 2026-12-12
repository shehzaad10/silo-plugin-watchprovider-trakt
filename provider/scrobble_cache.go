package provider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/url"
	"sync"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

const scrobbleResolutionTTL = 2 * time.Minute
const scrobbleResolutionLimit = 256

type scrobbleResolution struct {
	ids     map[string]int
	expires time.Time
	done    chan struct{}
}

// Owned by one Server. Keys are digests; credentials and media are not retained.
// Only successful resolutions are cached. A waiter retains its own deadline.
type scrobbleResolutionCache struct {
	mu      sync.Mutex
	entries map[[32]byte]*scrobbleResolution
}

func (c *apiClient) cachedScrobbleIDs(ctx context.Context, media *pluginv1.WatchSyncMedia, resolve func() (map[string]int, *pluginv1.WatchSyncFault)) (map[string]int, *pluginv1.WatchSyncFault) {
	encoded, _ := json.Marshal([]any{c.server.baseURL, c.app.clientID, c.token, media})
	key := sha256.Sum256(encoded)
	cache := &c.server.scrobbles
	for {
		if ctx.Err() != nil {
			return nil, deadlineFault()
		}
		cache.mu.Lock()
		if entry := cache.entries[key]; entry != nil {
			if entry.done != nil {
				done := entry.done
				cache.mu.Unlock()
				c.server.playbackLog(ctx, "resolution_cache", "state", "wait")
				select {
				case <-ctx.Done():
					return nil, deadlineFault()
				case <-done:
					continue
				}
			}
			if c.server.clock().Before(entry.expires) {
				ids := copyScrobbleIDs(entry.ids)
				cache.mu.Unlock()
				c.server.playbackLog(ctx, "resolution_cache", "state", "hit")
				return ids, nil
			}
			delete(cache.entries, key)
		}
		if cache.entries == nil {
			cache.entries = make(map[[32]byte]*scrobbleResolution)
		}
		for k, entry := range cache.entries {
			if entry.done == nil && !c.server.clock().Before(entry.expires) {
				delete(cache.entries, k)
			}
		}
		if len(cache.entries) >= scrobbleResolutionLimit {
			// Prefer fresh evidence over evicting an in-flight resolution.
			cache.mu.Unlock()
			c.server.playbackLog(ctx, "resolution_cache", "state", "bypass")
			return resolve()
		}
		entry := &scrobbleResolution{done: make(chan struct{})}
		cache.entries[key] = entry
		cache.mu.Unlock()
		c.server.playbackLog(ctx, "resolution_cache", "state", "miss")
		ids, fault := resolve()
		cache.mu.Lock()
		done := entry.done
		if fault != nil {
			delete(cache.entries, key)
		} else {
			entry.ids = copyScrobbleIDs(ids)
			entry.expires = c.server.clock().Add(scrobbleResolutionTTL)
			entry.done = nil
		}
		close(done)
		cache.mu.Unlock()
		return ids, fault
	}
}

func copyScrobbleIDs(ids map[string]int) map[string]int {
	copy := make(map[string]int, len(ids))
	for k, v := range ids {
		copy[k] = v
	}
	return copy
}

func (c *apiClient) invalidateScrobbleIDs(media *pluginv1.WatchSyncMedia) {
	encoded, _ := json.Marshal([]any{c.server.baseURL, c.app.clientID, c.token, media})
	cache := &c.server.scrobbles
	cache.mu.Lock()
	defer cache.mu.Unlock()
	key := sha256.Sum256(encoded)
	if entry := cache.entries[key]; entry != nil && entry.done == nil {
		delete(cache.entries, key)
	}
}

// Metadata lookups share the paged-read budget and the normal 429 handling.
func (c *apiClient) scrobbleLookup(ctx context.Context, path string, query url.Values, out any) (int, http.Header, *pluginv1.WatchSyncFault) {
	return c.doRequest(ctx, http.MethodGet, path, query, nil, out, true)
}
