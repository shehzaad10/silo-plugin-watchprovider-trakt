package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

// Strict syntax for responses to writes: one complete object, no duplicate keys,
// bounded size/depth. Never trust partially decoded identity or acceptance.
func decodeWriteResponse(reader io.Reader, out any) error {
	raw, err := io.ReadAll(io.LimitReader(reader, maxResponseBytes+1))
	if err != nil || len(raw) > maxResponseBytes {
		return fmt.Errorf("unreadable write response")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var walk func(int) error
	walk = func(depth int) error {
		if depth > 64 {
			return fmt.Errorf("response too deep")
		}
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		if delim, ok := token.(json.Delim); ok {
			switch delim {
			case '{':
				seen := map[string]bool{}
				for decoder.More() {
					key, err := decoder.Token()
					if err != nil {
						return err
					}
					name, ok := key.(string)
					if !ok || seen[name] {
						return fmt.Errorf("duplicate response key")
					}
					seen[name] = true
					if err := walk(depth + 1); err != nil {
						return err
					}
				}
			case '[':
				for decoder.More() {
					if err := walk(depth + 1); err != nil {
						return err
					}
				}
			default:
				return fmt.Errorf("invalid delimiter")
			}
			_, err = decoder.Token()
			return err
		}
		return nil
	}
	if err := walk(0); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return fmt.Errorf("trailing response")
	}
	if len(bytes.TrimSpace(raw)) == 0 || bytes.TrimSpace(raw)[0] != '{' {
		return fmt.Errorf("response must be object")
	}
	return json.Unmarshal(raw, out)
}

type historyCounts struct {
	Movies   *int `json:"movies"`
	Episodes *int `json:"episodes"`
}
type historyWriteResponse struct {
	Added    *historyCounts              `json:"added"`
	Updated  *historyCounts              `json:"updated"`
	NotFound *map[string]json.RawMessage `json:"not_found"`
}

func (r historyWriteResponse) outcome(play localPlay) (pluginv1.WatchSyncApplyStatus, *pluginv1.WatchSyncFault) {
	unknown := func() (pluginv1.WatchSyncApplyStatus, *pluginv1.WatchSyncFault) { return 0, uncertainViewingFault() }
	if r.Added == nil || r.Updated == nil || r.NotFound == nil {
		return unknown()
	}
	for _, counts := range []*historyCounts{r.Added, r.Updated} {
		if counts.Movies == nil || counts.Episodes == nil || *counts.Movies < 0 || *counts.Movies > 1 || *counts.Episodes < 0 || *counts.Episodes > 1 {
			return unknown()
		}
	}
	// Updated state does not establish that this new viewing was added.
	if *r.Updated.Movies != 0 || *r.Updated.Episodes != 0 {
		return unknown()
	}
	added := *r.Added.Movies + *r.Added.Episodes
	if (play.kind == kindMovie && *r.Added.Episodes != 0) || (play.kind == kindEpisode && *r.Added.Movies != 0) {
		return unknown()
	}
	var rejected []json.RawMessage
	for kind, raw := range *r.NotFound {
		var rows []json.RawMessage
		if err := json.Unmarshal(raw, &rows); err != nil {
			return unknown()
		}
		if len(rows) == 0 {
			continue
		}
		if (play.kind == kindMovie && kind != "movies") || (play.kind == kindEpisode && kind != "episodes") {
			return unknown()
		}
		rejected = append(rejected, rows...)
	}
	if added == 1 && len(rejected) == 0 {
		return pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED, nil
	}
	if added != 0 || len(rejected) != 1 {
		return unknown()
	}
	var echo struct {
		IDs       traktIDs `json:"ids"`
		WatchedAt *string  `json:"watched_at"`
	}
	if json.Unmarshal(rejected[0], &echo) != nil || conflictingIDs(play.own, echo.IDs) || !scrobbleIDsVerified(play.own, echo.IDs) {
		return unknown()
	}
	if echo.WatchedAt != nil {
		at, err := time.Parse(time.RFC3339Nano, *echo.WatchedAt)
		// Trakt normalizes watched_at to minute precision. Accept that exact
		// normalization or an unchanged submitted second, not any time in the
		// same minute. This verifies a rejection; it never deduplicates plays.
		if err != nil || (!at.Equal(play.watchedAt.Truncate(time.Second)) && !at.Equal(play.watchedAt.Truncate(time.Minute))) {
			return unknown()
		}
	}
	return pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_REJECTED, invalidRequestFault("Trakt definitively rejected this history item as not_found")
}

type scrobbleResponse struct {
	Action   string        `json:"action"`
	Progress *float64      `json:"progress"`
	ID       *int64        `json:"id"`
	Show     *traktShow    `json:"show"`
	Episode  *traktEpisode `json:"episode"`
	Movie    *traktMovie   `json:"movie"`
}

func (r scrobbleResponse) validate(event *pluginv1.WatchSyncEvent, payload map[string]any) (bool, string) {
	if mediaKind(event.GetMedia()) == kindEpisode {
		if r.Movie != nil {
			return false, "identity_mismatch"
		}
		switch validateScrobbleIdentity(event.GetMedia(), payload, r.Show, r.Episode) {
		case scrobbleMismatch:
			return false, "identity_mismatch"
		case scrobbleUnverifiable:
			return false, "identity_unverifiable"
		}
	} else {
		if r.Episode != nil || r.Show != nil {
			return false, "identity_mismatch"
		}
		expected := payload["movie"].(map[string]any)["ids"].(traktIDs)
		if r.Movie == nil || !hasAnyID(expected) {
			return false, "identity_unverifiable"
		}
		if conflictingIDs(expected, r.Movie.IDs) {
			return false, "identity_mismatch"
		}
		if !scrobbleIDsVerified(expected, r.Movie.IDs) {
			return false, "identity_unverifiable"
		}
	}
	if r.Progress == nil || math.IsNaN(*r.Progress) || math.IsInf(*r.Progress, 0) || *r.Progress < 0 || *r.Progress > 100 || math.Abs(*r.Progress-payload["progress"].(float64)) > 0.01 {
		return false, "progress_unverifiable"
	}
	switch event.GetOperation() {
	case pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START:
		if r.Action != "start" {
			return false, "unexpected_action"
		}
	case pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_PAUSE:
		if r.Action != "pause" {
			return false, "unexpected_action"
		}
	default:
		switch r.Action {
		case "scrobble":
			if r.ID != nil && *r.ID <= 0 {
				return false, "invalid_remote_id"
			}
			if r.ID == nil || *r.Progress < 80 {
				return false, "completion_unverifiable"
			}
			if !event.GetCompleted() {
				return false, "unexpected_completion"
			}
			return true, ""
		case "pause":
			if event.GetCompleted() {
				return false, "completed_stop_paused"
			}
		default:
			return false, "unexpected_action"
		}
	}
	return false, ""
}
