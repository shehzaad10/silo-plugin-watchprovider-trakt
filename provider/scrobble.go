package provider

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

// applyScrobble forwards one playback event. Only host-completed playback may
// record a play; Trakt must independently confirm completion in its response.
func (s *Server) applyScrobble(ctx context.Context, client *apiClient, operation pluginv1.WatchSyncOperation, group eventGroup) *pluginv1.WatchSyncFault {
	index := group.pending[0]
	event := group.events[index]
	ctx = s.playbackContext(ctx, event)
	if operation == pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP && client.pendingViewing(event) {
		return uncertainViewingFault()
	}
	if kind := mediaKind(event.GetMedia()); kind != kindMovie && kind != kindEpisode {
		group.reject(index, "Trakt scrobbles movies and episodes only")
		return nil
	}
	path := "/scrobble/start"
	switch operation {
	case pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_PAUSE:
		path = "/scrobble/pause"
	case pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP:
		path = "/scrobble/stop"
	}
	payload, fault := scrobblePayload(ctx, client, event, s.clock())
	if fault != nil {
		return group.fail([]int{index}, fault)
	}
	// Silo's completed flag is authoritative. Trakt would record a stop at
	// this percentage even when Silo says unfinished; pause preserves the real
	// resume percentage without creating a viewing or inventing progress.
	if operation == pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP && !event.GetCompleted() && payload["progress"].(float64) >= 80 {
		path = "/scrobble/pause"
	}
	if operation == pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP && event.GetCompleted() && event.GetWatchHistoryId() == "" && event.GetPlaybackSessionId() == "" {
		return temporaryFault("Trakt completed viewing requires a stable Silo watch-history or playback-session ID; no write dispatched")
	}
	s.diagnoseSelected(ctx, payload)
	stopping := operation == pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP
	var key [32]byte
	if stopping {
		var item any
		if mediaKind(event.GetMedia()) == kindEpisode {
			item = traktIDs{Trakt: payload["episode"].(map[string]any)["ids"].(map[string]int)["trakt"]}
		} else {
			item = payload["movie"].(map[string]any)["ids"]
		}
		var receipt *viewingReceipt
		key, receipt, fault = client.beginViewing(event, item)
		if fault != nil {
			return fault
		}
		if receipt != nil {
			applyViewingReceipt(group, index, receipt)
			return nil
		}
	}
	var response scrobbleResponse
	dispatchCtx, marker := dispatchContext(ctx)
	status, _, fault := client.do(dispatchCtx, http.MethodPost, path, nil, payload, &response)
	s.diagnoseReturned(ctx, status, fault, response.Show, response.Episode)
	if fault != nil {
		s.diagnoseScrobbleOutcome(ctx, response, false, false, false)
		// A sub-1% stop is explicitly ignored by Trakt. This known refusal
		// cannot be helped by retrying. Other 422s retain existing handling.
		if path == "/scrobble/stop" && status == http.StatusUnprocessableEntity && payload["progress"].(float64) < 1 {
			client.forgetViewing(key)
			group.reject(index, "Trakt ignored the stop because playback progress is below 1%")
			return nil
		}
		if status == http.StatusNotFound {
			client.invalidateScrobbleIDs(event.GetMedia())
		}
		// A 409 only identifies a recent play of the item. It does not identify
		// this logical viewing and must not suppress a legitimate rewatch.
		if !marker.Load() || (refusedViewingWrite(status) && status != http.StatusConflict) {
			if stopping {
				client.forgetViewing(key)
			}
			return group.fail([]int{index}, fault)
		}
		s.scrobbleDiagnostic(ctx, slog.LevelWarn, operation, status, "delivery_unconfirmed")
		return unconfirmedScrobbleFault(stopping)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		s.diagnoseScrobbleOutcome(ctx, response, true, false, false)
		return unconfirmedScrobbleFault(stopping)
	}
	recorded, reason := response.validate(event, payload)
	s.diagnoseScrobbleOutcome(ctx, response, true, reason == "", recorded)
	if reason != "" {
		level := slog.LevelWarn
		if reason == "identity_mismatch" {
			client.invalidateScrobbleIDs(event.GetMedia())
			level = slog.LevelError
		}
		s.scrobbleDiagnostic(ctx, level, operation, status, reason)
		return unconfirmedScrobbleFault(stopping)
	}
	if stopping {
		if recorded {
			client.finishViewing(key, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED, nil, *response.ID)
		} else {
			client.forgetViewing(key)
		}
	}
	group.set(index, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED)
	return nil
}

// Missing IDs do not establish a mismatch; only conflicting shared IDs do.
func conflictingIDs(expected, actual traktIDs) bool {
	return (expected.Trakt > 0 && actual.Trakt > 0 && expected.Trakt != actual.Trakt) ||
		(expected.TVDB != 0 && actual.TVDB != 0 && expected.TVDB != actual.TVDB) ||
		(expected.TMDB != 0 && actual.TMDB != 0 && expected.TMDB != actual.TMDB) ||
		(expected.IMDb != "" && actual.IMDb != "" && expected.IMDb != actual.IMDb)
}

// positiveScrobbleID accepts only positive decimal identifiers. Empty and zero
// values mean absent; malformed or negative supplied identifiers are errors.
func positiveScrobbleID(ids map[string]string, key string) (int, bool) {
	raw := ids[key]
	if raw == "" || raw == "0" {
		return 0, true
	}
	for _, c := range raw {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(raw)
	return n, err == nil && n > 0
}

// scrobblePayload is shared by start, pause and stop. Movie serialization stays
// unchanged. Episode requests contain only supported positive identifiers.
func scrobblePayload(ctx context.Context, client *apiClient, event *pluginv1.WatchSyncEvent, now time.Time) (map[string]any, *pluginv1.WatchSyncFault) {
	progress, fault := playbackProgress(event)
	if fault != nil {
		return nil, fault
	}
	if fault := episodeExtentFault(event.GetMedia()); fault != nil {
		return nil, fault
	}
	payload := map[string]any{"progress": progress, "app_version": "Silo", "app_date": now.UTC().Format("2006-01-02")}
	media := event.GetMedia()
	if mediaKind(media) != kindEpisode {
		payload["movie"] = map[string]any{"ids": traktIDsFrom(media.GetExternalIds())}
		return payload, nil
	}
	if client == nil {
		return nil, permanentFault("Trakt episode resolution requires an API client")
	}
	ids, fault := client.cachedScrobbleIDs(ctx, media, func() (map[string]int, *pluginv1.WatchSyncFault) {
		return canonicalScrobbleEpisode(ctx, client, media)
	})
	if fault != nil {
		return nil, fault
	}
	payload["episode"] = map[string]any{"ids": ids}
	return payload, nil
}

// Resolve numbers under a verified show before writing. The public scrobble
// contract does not describe show+numbers requests, so never POST that shape.
func resolveScrobbleEpisode(ctx context.Context, client *apiClient, media *pluginv1.WatchSyncMedia) (int, *pluginv1.WatchSyncFault) {
	reject := func() (int, *pluginv1.WatchSyncFault) {
		return 0, permanentFault("Trakt episode requires supported IDs or verified show and episode numbers")
	}
	if media.GetSeasonNumber() < 0 || media.GetEpisodeNumber() <= 0 {
		return reject()
	}
	series := media.GetSeriesExternalIds()
	expected := traktIDsFrom(series)
	showTrakt, ok := positiveScrobbleID(series, "trakt")
	if !ok {
		return reject()
	}
	expected.Trakt = showTrakt
	// Validate every supplied numeric show ID before choosing a lookup.
	for _, key := range []string{"tmdb", "tvdb"} {
		if _, valid := positiveScrobbleID(series, key); !valid {
			return reject()
		}
	}
	var show traktShow
	if showTrakt > 0 {
		_, _, fault := client.scrobbleLookup(ctx, fmt.Sprintf("/shows/%d", showTrakt), nil, &show)
		if fault == nil {
			client.server.diagnoseLookupIdentity(ctx, &show, nil)
		}
		if fault != nil {
			return 0, fault
		}
	} else {
		namespace, id := "", ""
		for _, key := range []string{"tmdb", "tvdb", "imdb"} {
			if (key == "imdb" && series[key] != "") || (key != "imdb" && parseInt(series[key]) > 0) {
				namespace, id = key, series[key]
				break
			}
		}
		if namespace == "" {
			return reject()
		}
		var matches []struct {
			Type string    `json:"type"`
			Show traktShow `json:"show"`
		}
		_, header, fault := client.scrobbleLookup(ctx, "/search/"+namespace+"/"+url.PathEscape(id), url.Values{"type": {"show"}, "limit": {"2"}, "page": {"1"}}, &matches)
		client.server.playbackLog(ctx, "lookup_candidates", "count", len(matches))
		if fault == nil {
			for i := 0; i < len(matches) && i < 2; i++ {
				client.server.diagnoseLookupIdentity(ctx, &matches[i].Show, nil)
			}
		}
		if fault != nil {
			return 0, fault
		}
		if !singleScrobbleLookupPage(header) || len(matches) != 1 || matches[0].Type != "show" {
			return 0, temporaryFault("Trakt show lookup lacks complete unique identity evidence")
		}
		show = matches[0].Show
	}
	// Missing requested IDs cannot establish agreement either.
	if conflictingIDs(expected, show.IDs) {
		return 0, permanentFault("Trakt show identifiers conflict: wrong-show candidate")
	}
	if show.IDs.Trakt <= 0 || !scrobbleIDsVerified(expected, show.IDs) {
		return 0, temporaryFault("Trakt show lookup is missing corroborating identifiers")
	}
	var episode struct {
		Season *int     `json:"season"`
		Number *int     `json:"number"`
		IDs    traktIDs `json:"ids"`
	}
	path := fmt.Sprintf("/shows/%d/seasons/%d/episodes/%d", show.IDs.Trakt, media.GetSeasonNumber(), media.GetEpisodeNumber())
	status, _, fault := client.scrobbleLookup(ctx, path, nil, &episode)
	if status == http.StatusNotFound {
		return 0, invalidRequestFault("Trakt episode is missing from the verified show")
	}
	if fault == nil {
		client.server.playbackLog(ctx, "lookup_episode", "season_present", episode.Season != nil, "episode_present", episode.Number != nil,
			"season", episode.Season, "episode", episode.Number, "trakt", episode.IDs.Trakt, "tvdb", episode.IDs.TVDB, "tmdb", episode.IDs.TMDB)
	}
	if fault != nil {
		return 0, fault
	}
	own := media.GetExternalIds()
	for _, key := range []string{"tmdb", "tvdb", "trakt"} {
		if _, valid := positiveScrobbleID(own, key); !valid {
			return reject()
		}
	}
	expectedEpisode := traktIDsFrom(own)
	expectedEpisode.Trakt, _ = positiveScrobbleID(own, "trakt")
	if conflictingIDs(expectedEpisode, episode.IDs) {
		return reject()
	}
	if episode.Season == nil || episode.Number == nil {
		return 0, temporaryFault("Trakt episode lookup is missing episode numbers")
	}
	if *episode.Season != int(media.GetSeasonNumber()) || *episode.Number != int(media.GetEpisodeNumber()) {
		return reject()
	}
	if episode.IDs.Trakt <= 0 || !episodeEvidence(expectedEpisode, episode.IDs) {
		return 0, temporaryFault("Trakt episode lookup is missing corroborating identifiers")
	}
	return episode.IDs.Trakt, nil
}

func scrobbleIDsVerified(expected, actual traktIDs) bool {
	return (expected.Trakt <= 0 || expected.Trakt == actual.Trakt) &&
		(expected.TVDB <= 0 || expected.TVDB == actual.TVDB) &&
		(expected.TMDB <= 0 || expected.TMDB == actual.TMDB) &&
		(expected.IMDb == "" || expected.IMDb == actual.IMDb)
}

// An ID lookup must be unique across pages, not just on the returned page.
func singleScrobbleLookupPage(header http.Header) bool {
	// Trakt ID lookups can omit pagination metadata entirely for a short
	// response. Callers require exactly one candidate after requesting limit 2;
	// retain every identity and show-membership check before using that row.
	// Partial metadata is not this compatibility case and must still validate.
	if absentScrobblePagination(header) {
		return true
	}
	// Search requests explicitly ask for page 1, limit 2, and require one row.
	// When metadata is supplied, require every field to agree.
	for key, want := range map[string]int{"X-Pagination-Page": 1, "X-Pagination-Page-Count": 1, "X-Pagination-Item-Count": 1} {
		if n, ok := scrobbleHeaderInt(header, key); !ok || n != want {
			return false
		}
	}
	limit, ok := scrobbleHeaderInt(header, "X-Pagination-Limit")
	return ok && limit > 0
}

func absentScrobblePagination(header http.Header) bool {
	for _, key := range []string{"X-Pagination-Page", "X-Pagination-Page-Count", "X-Pagination-Item-Count", "X-Pagination-Limit"} {
		if len(header.Values(key)) != 0 {
			return false
		}
	}
	return true
}

func scrobbleHeaderInt(header http.Header, key string) (int, bool) {
	values := header.Values(key)
	if len(values) != 1 || values[0] == "" {
		return 0, false
	}
	for _, c := range values[0] {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(values[0])
	return n, err == nil
}

type scrobbleIdentityOutcome int

const (
	scrobbleUnverifiable scrobbleIdentityOutcome = iota
	scrobbleVerified
	scrobbleMismatch
)

func validateScrobbleIdentity(media *pluginv1.WatchSyncMedia, payload map[string]any, show *traktShow, episode *traktEpisode) scrobbleIdentityOutcome {
	if show != nil {
		expected := traktIDsFrom(media.GetSeriesExternalIds())
		expected.Trakt, _ = positiveScrobbleID(media.GetSeriesExternalIds(), "trakt")
		if conflictingIDs(expected, show.IDs) {
			return scrobbleMismatch
		}
	}
	if episode == nil {
		return scrobbleUnverifiable
	}
	sent := payload["episode"].(map[string]any)["ids"].(map[string]int)
	expected := traktIDs{Trakt: sent["trakt"], TVDB: sent["tvdb"]}
	original := traktIDsFrom(media.GetExternalIds())
	original.Trakt, _ = positiveScrobbleID(media.GetExternalIds(), "trakt")
	if conflictingIDs(original, episode.IDs) || conflictingIDs(expected, episode.IDs) {
		return scrobbleMismatch
	}
	if !scrobbleIDsVerified(expected, episode.IDs) {
		return scrobbleUnverifiable
	}
	// Direct IDs are authoritative across differing provider episode numbering.
	return scrobbleVerified
}

// Start/pause retries update progress; they have no completed-viewing receipt.
func unconfirmedScrobbleFault(stopping bool) *pluginv1.WatchSyncFault {
	if stopping {
		return uncertainViewingFault()
	}
	return temporaryFault("Trakt playback response is unconfirmed; no watched completion established")
}
