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

// applyScrobble forwards one playback event. Trakt itself decides from the
// progress whether a stop records a play (at 80% or more), as it did for
// Silo's built-in provider.
func (s *Server) applyScrobble(ctx context.Context, client *apiClient, operation pluginv1.WatchSyncOperation, group eventGroup) *pluginv1.WatchSyncFault {
	index := group.pending[0]
	event := group.events[index]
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
	var response struct {
		Show    *traktShow    `json:"show"`
		Episode *traktEpisode `json:"episode"`
	}
	status, _, fault := client.do(ctx, http.MethodPost, path, nil, payload, &response)
	if fault != nil {
		if status >= 200 && status < 300 {
			s.scrobbleDiagnostic(ctx, slog.LevelWarn, operation, status, "identity_unverifiable")
			group.set(index, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED)
			return nil
		}
		// Trakt answers 409 when it scrobbled the same item moments ago, so a
		// redelivered stop does not record a second play.
		if status == http.StatusConflict {
			group.set(index, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_NO_CHANGE)
			return nil
		}
		return group.fail([]int{index}, fault)
	}
	if mediaKind(event.GetMedia()) == kindEpisode {
		outcome := validateScrobbleIdentity(event.GetMedia(), payload, response.Show, response.Episode)
		switch outcome {
		case scrobbleMismatch:
			client.invalidateScrobbleIDs(event.GetMedia())
			s.scrobbleDiagnostic(ctx, slog.LevelError, operation, status, "identity_mismatch")
		case scrobbleUnverifiable:
			s.scrobbleDiagnostic(ctx, slog.LevelWarn, operation, status, "identity_unverifiable")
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
	progress := 0.0
	if event.GetDurationSeconds() > 0 {
		progress = event.GetPositionSeconds() / event.GetDurationSeconds() * 100
	}
	payload := map[string]any{"progress": progress, "app_version": "Silo", "app_date": now.UTC().Format("2006-01-02")}
	media := event.GetMedia()
	if mediaKind(media) != kindEpisode {
		payload["movie"] = map[string]any{"ids": traktIDsFrom(media.GetExternalIds())}
		return payload, nil
	}
	own := media.GetExternalIds()
	trakt, validTrakt := positiveScrobbleID(own, "trakt")
	tvdb, validTVDB := positiveScrobbleID(own, "tvdb")
	if !validTrakt || !validTVDB {
		return nil, permanentFault("Trakt episode identifiers must be positive integers")
	}
	var ids map[string]int
	var fault *pluginv1.WatchSyncFault
	if client != nil && (trakt == 0 && tvdb == 0 || trakt > 0 && tvdb > 0) {
		ids, fault = client.cachedScrobbleIDs(ctx, media, func() (map[string]int, *pluginv1.WatchSyncFault) {
			return scrobbleEpisodeIDs(ctx, client, media, trakt, tvdb)
		})
	} else {
		ids, fault = scrobbleEpisodeIDs(ctx, client, media, trakt, tvdb)
	}
	if fault != nil {
		return nil, fault
	}
	payload["episode"] = map[string]any{"ids": ids}
	return payload, nil
}

func scrobbleEpisodeIDs(ctx context.Context, client *apiClient, media *pluginv1.WatchSyncMedia, trakt, tvdb int) (map[string]int, *pluginv1.WatchSyncFault) {
	ids := map[string]int{}
	switch {
	case trakt > 0 && tvdb > 0:
		// Multiple supported namespaces must agree before a write, rather than
		// relying on undocumented resolver handling of conflicting identifiers.
		var matches []struct {
			Type    string       `json:"type"`
			Episode traktEpisode `json:"episode"`
		}
		_, header, fault := client.scrobbleLookup(ctx, fmt.Sprintf("/search/trakt/%d", trakt), url.Values{"type": {"episode"}, "limit": {"2"}, "page": {"1"}}, &matches)
		if fault != nil {
			return nil, fault
		}
		if !singleScrobbleLookupPage(header) || len(matches) != 1 || matches[0].Type != "episode" {
			return nil, temporaryFault("Trakt episode lookup lacks complete unique identity evidence")
		}
		expected := traktIDs{Trakt: trakt, TVDB: tvdb}
		if conflictingIDs(expected, matches[0].Episode.IDs) {
			return nil, permanentFault("Trakt episode identifiers conflict")
		}
		if !scrobbleIDsVerified(expected, matches[0].Episode.IDs) {
			return nil, temporaryFault("Trakt episode lookup is missing corroborating identifiers")
		}
		ids["trakt"] = trakt
	case trakt > 0:
		ids["trakt"] = trakt
	case tvdb > 0:
		ids["tvdb"] = tvdb
	default:
		resolved, fault := resolveScrobbleEpisode(ctx, client, media)
		if fault != nil {
			return nil, fault
		}
		ids["trakt"] = resolved
	}
	return ids, nil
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
		return reject()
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
	_, _, fault := client.scrobbleLookup(ctx, path, nil, &episode)
	if fault != nil {
		return 0, fault
	}
	own := media.GetExternalIds()
	for _, key := range []string{"tmdb", "tvdb", "trakt"} {
		if _, valid := positiveScrobbleID(own, key); !valid {
			return reject()
		}
	}
	if conflictingIDs(traktIDsFrom(own), episode.IDs) {
		return reject()
	}
	if episode.Season == nil || episode.Number == nil {
		return 0, temporaryFault("Trakt episode lookup is missing episode numbers")
	}
	if *episode.Season != int(media.GetSeasonNumber()) || *episode.Number != int(media.GetEpisodeNumber()) {
		return reject()
	}
	if episode.IDs.Trakt <= 0 || !scrobbleIDsVerified(traktIDsFrom(own), episode.IDs) {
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
	// Search requests explicitly ask for page 1, limit 2, and require one row.
	// Require every pagination field: absent metadata is not uniqueness evidence.
	for key, want := range map[string]int{"X-Pagination-Page": 1, "X-Pagination-Page-Count": 1, "X-Pagination-Item-Count": 1} {
		if n, ok := scrobbleHeaderInt(header, key); !ok || n != want {
			return false
		}
	}
	limit, ok := scrobbleHeaderInt(header, "X-Pagination-Limit")
	return ok && limit > 0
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
	if conflictingIDs(expected, episode.IDs) {
		return scrobbleMismatch
	}
	if !scrobbleIDsVerified(expected, episode.IDs) {
		return scrobbleUnverifiable
	}
	// Direct IDs are authoritative across differing provider episode numbering.
	return scrobbleVerified
}
