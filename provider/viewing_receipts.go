package provider

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

// Silo owns durable acknowledgements. This cache only covers recent overlap.
const (
	viewingReceiptLimit    = 4096
	viewingReceiptTTL      = 24 * time.Hour
	unresolvedViewingLimit = 64
)

// The SDK already transports opaque, host-encrypted credential attributes.
// This is a namespace, not a receipt ledger or a credential stored by the plugin.
const viewingScopeAttribute = "trakt_viewing_scope_v1"

func tokenViewingScope(token string) string {
	digest := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(digest[:])
}

func credentialViewingScope(credentials *pluginv1.WatchSyncCredentials) (string, *pluginv1.WatchSyncFault) {
	value, present := credentials.GetSecretAttributes()[viewingScopeAttribute]
	if !present {
		return tokenViewingScope(credentials.GetAccessToken()), nil
	}
	if len(value) != sha256.Size*2 {
		return "", invalidRequestFault("Trakt viewing receipt scope is invalid; no request dispatched")
	}
	decoded, err := hex.DecodeString(value)
	if err != nil || len(decoded) != sha256.Size {
		// Silently falling back would bypass existing receipts.
		return "", invalidRequestFault("Trakt viewing receipt scope is invalid; no request dispatched")
	}
	return hex.EncodeToString(decoded), nil
}

type viewingReceipt struct {
	fingerprint     [32]byte
	status          pluginv1.WatchSyncApplyStatus // zero means in-flight or uncertain
	fault           *pluginv1.WatchSyncFault
	remoteHistoryID int64
	expires         time.Time
	recent          *list.Element
	expiry          *list.Element
}
type viewingReceipts struct {
	mu      sync.Mutex
	entries map[[32]byte]*viewingReceipt
	recent  list.List
	expiry  list.List
}

// Uncertainty is a visible per-event retry, never a successful acknowledgement.
// Holds do not expire or get evicted in this process. Restart loses all state.
func uncertainViewingFault() *pluginv1.WatchSyncFault {
	return temporaryFault("Trakt viewing outcome is unconfirmed; automatic redispatch blocked in this process; review required")
}

// remove and expire require mu. The two queues keep LRU touches independent
// from the fixed lifetime measured from confirmation, not from last replay.
func (v *viewingReceipts) remove(key [32]byte) {
	if entry := v.entries[key]; entry != nil {
		if entry.recent != nil {
			v.recent.Remove(entry.recent)
			v.expiry.Remove(entry.expiry)
		}
		delete(v.entries, key)
	}
}
func (v *viewingReceipts) expire(now time.Time) {
	for v.expiry.Len() > 0 {
		key := v.expiry.Front().Value.([32]byte)
		if now.Before(v.entries[key].expires) {
			break
		}
		v.remove(key)
	}
}

func (c *apiClient) viewingKey(event *pluginv1.WatchSyncEvent) [32]byte {
	domain, identity := "event", event.GetEventId()
	if event.GetWatchHistoryId() != "" {
		domain, identity = "history", event.GetWatchHistoryId()
	} else if event.GetOperation() == pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP && event.GetPlaybackSessionId() != "" {
		domain, identity = "session", event.GetPlaybackSessionId()
	}
	scope := c.receiptScope
	if scope == "" {
		scope = tokenViewingScope(c.token)
	}
	encoded, _ := json.Marshal([]any{c.server.baseURL, c.app.clientID, scope, domain, identity})
	return sha256.Sum256(encoded)
}

func (c *apiClient) pendingViewing(event *pluginv1.WatchSyncEvent) bool {
	key := c.viewingKey(event)
	cache := &c.server.viewings
	cache.mu.Lock()
	defer cache.mu.Unlock()
	return cache.entries[key] != nil && cache.entries[key].status == 0
}

func (c *apiClient) beginViewing(event *pluginv1.WatchSyncEvent, item any) ([32]byte, *viewingReceipt, *pluginv1.WatchSyncFault) {
	key := c.viewingKey(event)
	encoded, _ := json.Marshal([]any{mediaKind(event.GetMedia()), item})
	fingerprint := sha256.Sum256(encoded)
	cache := &c.server.viewings
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.expire(c.server.clock())
	if old := cache.entries[key]; old != nil {
		if old.fingerprint != fingerprint {
			return key, nil, uncertainViewingFault()
		}
		if old.status == 0 {
			return key, nil, uncertainViewingFault()
		}
		cache.recent.MoveToBack(old.recent)
		copy := *old
		return key, &copy, nil
	}
	if len(cache.entries)-cache.recent.Len() >= unresolvedViewingLimit {
		return key, nil, temporaryFault("Trakt unresolved viewing capacity reached; no write dispatched; review required")
	}
	if cache.entries == nil {
		cache.entries = make(map[[32]byte]*viewingReceipt)
	}
	cache.entries[key] = &viewingReceipt{fingerprint: fingerprint}
	return key, nil, nil
}

func (c *apiClient) finishViewing(key [32]byte, status pluginv1.WatchSyncApplyStatus, fault *pluginv1.WatchSyncFault, remoteID int64) {
	cache := &c.server.viewings
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if entry := cache.entries[key]; entry != nil {
		if entry.recent == nil {
			cache.expire(c.server.clock())
			for cache.recent.Len() >= viewingReceiptLimit {
				cache.remove(cache.recent.Front().Value.([32]byte))
			}
			entry.expires = c.server.clock().Add(viewingReceiptTTL)
			entry.recent = cache.recent.PushBack(key)
			entry.expiry = cache.expiry.PushBack(key)
		}
		entry.status, entry.fault, entry.remoteHistoryID = status, fault, remoteID
	}
}
func (c *apiClient) forgetViewing(key [32]byte) {
	cache := &c.server.viewings
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.remove(key)
}
func applyViewingReceipt(group eventGroup, index int, receipt *viewingReceipt) {
	if receipt.status == pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
		group.set(index, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE)
	} else {
		group.out[index] = &pluginv1.WatchSyncApplyResult{EventId: group.events[index].GetEventId(), Status: receipt.status, Fault: receipt.fault}
	}
}

type dispatchMarkerKey struct{}

func dispatchContext(ctx context.Context) (context.Context, *atomic.Bool) {
	marker := &atomic.Bool{}
	return context.WithValue(ctx, dispatchMarkerKey{}, marker), marker
}
func markDispatch(ctx context.Context) {
	if marker, ok := ctx.Value(dispatchMarkerKey{}).(*atomic.Bool); ok {
		marker.Store(true)
	}
}

// These statuses explicitly refuse the request. Unknown transport/5xx and
// unreadable successful responses must not automatically re-enter dispatch.
func refusedViewingWrite(status int) bool {
	switch status {
	case 400, 401, 403, 404, 405, 409, 410, 412, 420, 422, 423, 426, 429:
		return true
	}
	return false
}
