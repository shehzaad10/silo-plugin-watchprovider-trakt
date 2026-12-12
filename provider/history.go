package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

const (
	historyPath = "/sync/history"

	traktTimeFormat = "2006-01-02T15:04:05.000Z"
)

// localPlay is a Silo play a MARK_WATCHED or MARK_UNWATCHED event carries.
type localPlay struct {
	index     int
	kind      string
	own       traktIDs
	series    traktIDs
	season    int
	episode   int
	watchedAt time.Time
}

func localPlayFrom(event *pluginv1.WatchSyncEvent, needTime bool) (localPlay, string) {
	media := event.GetMedia()
	play := localPlay{
		kind:    mediaKind(media),
		own:     traktIDsFrom(media.GetExternalIds()),
		series:  traktIDsFrom(media.GetSeriesExternalIds()),
		season:  int(media.GetSeasonNumber()),
		episode: int(media.GetEpisodeNumber()),
	}
	switch {
	case play.kind != kindMovie && play.kind != kindEpisode:
		return localPlay{}, "Trakt history holds movies and episodes only"
	case !hasAnyID(play.own) && (play.kind == kindMovie || !hasAnyID(play.series)):
		return localPlay{}, "Watch event needs an IMDb, TMDB, or TVDB ID"
	}
	if occurredAt := event.GetOccurredAt(); occurredAt != nil && occurredAt.CheckValid() == nil {
		play.watchedAt = occurredAt.AsTime().UTC()
	} else if needTime {
		return localPlay{}, "Watched event needs a valid watch time"
	}
	return play, ""
}

// Watched exports preserve logical viewing identity. Remote media/timestamp
// matches are never proof that a distinct local rewatch has been delivered.
func (s *Server) applyWatched(ctx context.Context, client *apiClient, stopAt time.Time, group eventGroup) *pluginv1.WatchSyncFault {
	var plays []localPlay
	// A repeated event ID is the same event; it shares the first one's result.
	first := make(map[string]int, len(group.pending))
	repeats := make(map[int]int)
	for _, index := range group.pending {
		eventID := group.events[index].GetEventId()
		if earlier, ok := first[eventID]; ok {
			repeats[index] = earlier
			continue
		}
		first[eventID] = index
		if client.pendingViewing(group.events[index]) {
			group.fail([]int{index}, uncertainViewingFault())
			continue
		}
		play, problem := localPlayFrom(group.events[index], true)
		if problem != "" {
			group.reject(index, problem)
			continue
		}
		if play.kind == kindEpisode {
			if fault := episodeExtentFault(group.events[index].GetMedia()); fault != nil {
				s.historyPreflightDiagnostic(ctx, fault)
				group.fail([]int{index}, fault)
				continue
			}
			media := group.events[index].GetMedia()
			if !hasScrobbleShowIdentity(media.GetSeriesExternalIds()) {
				s.historyPreflightDiagnostic(ctx, permanentFault("Trakt episode history requires verified show membership"))
				group.reject(index, "Trakt episode history requires verified show membership")
				continue
			}
			ids, fault := client.cachedScrobbleIDs(ctx, media, func() (map[string]int, *pluginv1.WatchSyncFault) {
				return canonicalScrobbleEpisode(ctx, client, media)
			})
			if fault != nil {
				s.historyPreflightDiagnostic(ctx, fault)
				if wide := group.fail([]int{index}, fault); wide != nil {
					return wide
				}
				continue
			}
			// Send the independently verified canonical identity.
			play.own = traktIDs{Trakt: ids["trakt"]}
		}
		play.index = index
		plays = append(plays, play)
	}
	if fault := s.addNewPlays(ctx, client, stopAt, group, plays); fault != nil {
		return fault
	}
	for index, earlier := range repeats {
		result := group.out[earlier]
		group.out[index] = &pluginv1.WatchSyncApplyResult{EventId: result.GetEventId(), Status: result.GetStatus(), Fault: result.GetFault()}
	}
	return nil
}

func (s *Server) addNewPlays(ctx context.Context, client *apiClient, stopAt time.Time, group eventGroup, plays []localPlay) *pluginv1.WatchSyncFault {
	for _, play := range plays {
		if !s.clock().Before(stopAt) {
			group.fail([]int{play.index}, temporaryFault(timeLimitMessage))
			continue
		}
		event := group.events[play.index]
		if event.GetWatchHistoryId() == "" {
			group.fail([]int{play.index}, temporaryFault("Trakt history export requires a stable Silo watch-history ID; no write dispatched"))
			continue
		}
		key, receipt, fault := client.beginViewing(event, play.own)
		if fault != nil {
			group.fail([]int{play.index}, fault)
			continue
		}
		if receipt != nil {
			applyViewingReceipt(group, play.index, receipt)
			continue
		}
		var response historyWriteResponse
		dispatchCtx, marker := dispatchContext(ctx)
		status, _, fault := client.do(dispatchCtx, http.MethodPost, historyPath, nil, historyPayload([]localPlay{play}), &response)
		if fault != nil {
			if !marker.Load() || refusedViewingWrite(status) {
				client.forgetViewing(key)
				if wide := group.fail([]int{play.index}, fault); wide != nil {
					return wide
				}
				continue
			}
			group.fail([]int{play.index}, uncertainViewingFault())
			continue
		}
		if status != http.StatusOK && status != http.StatusCreated {
			group.fail([]int{play.index}, uncertainViewingFault())
			continue
		}
		outcome, fault := response.outcome(play)
		if outcome == 0 {
			group.fail([]int{play.index}, uncertainViewingFault())
			continue
		}
		client.finishViewing(key, outcome, fault, 0)
		if fault != nil {
			group.fail([]int{play.index}, fault)
		} else {
			group.set(play.index, outcome)
		}
	}
	return nil
}

// applyUnwatched removes plays from the Trakt history. Like Silo's built-in
// provider, a removal names the item without a watch time, so it clears every
// play of the item, and repeating it changes nothing.
func (s *Server) applyUnwatched(ctx context.Context, client *apiClient, group eventGroup) *pluginv1.WatchSyncFault {
	var plays []localPlay
	var indexes []int
	for _, index := range group.pending {
		play, problem := localPlayFrom(group.events[index], false)
		if problem != "" {
			group.reject(index, problem)
			continue
		}
		ids, fault := canonicalRemovalIDs(ctx, client, group.events[index].GetMedia())
		if fault != nil {
			if wide := group.fail([]int{index}, fault); wide != nil {
				return wide
			}
			continue
		}
		play.own = ids
		play.index = index
		plays = append(plays, play)
		indexes = append(indexes, index)
	}
	if len(plays) == 0 {
		return nil
	}
	if _, _, fault := client.do(ctx, http.MethodPost, historyPath+"/remove", nil, historyRemovePayload(plays), nil); fault != nil {
		return group.fail(indexes, fault)
	}
	for _, index := range indexes {
		group.set(index, pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED)
	}
	return nil
}

func historyPayload(plays []localPlay) traktHistoryPayload {
	var payload traktHistoryPayload
	for _, play := range plays {
		watchedAt := play.watchedAt.UTC().Format(time.RFC3339)
		switch {
		case play.kind == kindMovie:
			payload.Movies = append(payload.Movies, traktHistoryMovie{WatchedAt: watchedAt, IDs: play.own})
		case play.own.Trakt > 0 || hasAnyID(play.own):
			payload.Episodes = append(payload.Episodes, traktHistoryEpisode{WatchedAt: watchedAt, IDs: play.own})
		default:
			payload.Shows = appendNestedEpisode(payload.Shows, play.series, play.season, traktHistoryShowEpisode{
				Number:    play.episode,
				WatchedAt: watchedAt,
			})
		}
	}
	return payload
}

func historyRemovePayload(plays []localPlay) traktHistoryRemovePayload {
	var payload traktHistoryRemovePayload
	for _, play := range plays {
		switch {
		case play.kind == kindMovie:
			payload.Movies = append(payload.Movies, traktHistoryRemoveItem{IDs: play.own})
		case play.own.Trakt > 0 || hasAnyID(play.own):
			payload.Episodes = append(payload.Episodes, traktHistoryRemoveItem{IDs: play.own})
		default:
			payload.Shows = appendNestedRemoveEpisode(payload.Shows, play.series, play.season, traktHistoryRemoveShowEpisode{
				Number: play.episode,
			})
		}
	}
	return payload
}

// appendNestedEpisode inserts an episode under the nested shows[] structure,
// merging by show ids then by season number so episodes of one show and
// season collapse into a single show and season entry.
func appendNestedEpisode(shows []traktHistoryShow, showIDs traktIDs, season int, episode traktHistoryShowEpisode) []traktHistoryShow {
	idx := slices.IndexFunc(shows, func(show traktHistoryShow) bool { return show.IDs == showIDs })
	if idx == -1 {
		shows = append(shows, traktHistoryShow{IDs: showIDs})
		idx = len(shows) - 1
	}
	seasons := &shows[idx].Seasons
	sIdx := slices.IndexFunc(*seasons, func(s traktHistorySeason) bool { return s.Number == season })
	if sIdx == -1 {
		*seasons = append(*seasons, traktHistorySeason{Number: season})
		sIdx = len(*seasons) - 1
	}
	(*seasons)[sIdx].Episodes = append((*seasons)[sIdx].Episodes, episode)
	return shows
}

func appendNestedRemoveEpisode(shows []traktHistoryRemoveShow, showIDs traktIDs, season int, episode traktHistoryRemoveShowEpisode) []traktHistoryRemoveShow {
	idx := slices.IndexFunc(shows, func(show traktHistoryRemoveShow) bool { return show.IDs == showIDs })
	if idx == -1 {
		shows = append(shows, traktHistoryRemoveShow{IDs: showIDs})
		idx = len(shows) - 1
	}
	seasons := &shows[idx].Seasons
	sIdx := slices.IndexFunc(*seasons, func(s traktHistoryRemoveSeason) bool { return s.Number == season })
	if sIdx == -1 {
		*seasons = append(*seasons, traktHistoryRemoveSeason{Number: season})
		sIdx = len(*seasons) - 1
	}
	(*seasons)[sIdx].Episodes = append((*seasons)[sIdx].Episodes, episode)
	return shows
}

// Canonical episode exports carry only the verified ID, without zero-valued
// alternative namespaces. Other legacy payloads retain their existing shape.
func (episode traktHistoryEpisode) MarshalJSON() ([]byte, error) {
	type plain traktHistoryEpisode
	ids := episode.IDs
	if ids.Trakt > 0 && ids.TVDB == 0 && ids.TMDB == 0 && ids.IMDb == "" && ids.Slug == "" {
		return json.Marshal(struct {
			WatchedAt string         `json:"watched_at"`
			IDs       map[string]int `json:"ids"`
		}{episode.WatchedAt, map[string]int{"trakt": ids.Trakt}})
	}
	return json.Marshal(plain(episode))
}

// Destructive writes always name a single independently verified canonical item.
func canonicalRemovalIDs(ctx context.Context, client *apiClient, media *pluginv1.WatchSyncMedia) (traktIDs, *pluginv1.WatchSyncFault) {
	if mediaKind(media) == kindEpisode {
		if fault := episodeExtentFault(media); fault != nil {
			return traktIDs{}, fault
		}
		if !hasScrobbleShowIdentity(media.GetSeriesExternalIds()) {
			return traktIDs{}, permanentFault("Trakt episode removal requires verified show membership")
		}
		ids, fault := canonicalScrobbleEpisode(ctx, client, media)
		return traktIDs{Trakt: ids["trakt"]}, fault
	}
	expected := traktIDsFrom(media.GetExternalIds())
	expected.Trakt, _ = positiveScrobbleID(media.GetExternalIds(), "trakt")
	canonical := 0
	for _, namespace := range []string{"trakt", "imdb", "tmdb", "tvdb"} {
		id := media.GetExternalIds()[namespace]
		if id == "" {
			continue
		}
		if namespace != "imdb" {
			if _, valid := positiveScrobbleID(media.GetExternalIds(), namespace); !valid {
				return traktIDs{}, permanentFault("Trakt removal identifiers must be positive integers")
			}
		}
		var matches []struct {
			Type  string     `json:"type"`
			Movie traktMovie `json:"movie"`
		}
		_, header, fault := client.scrobbleLookup(ctx, "/search/"+namespace+"/"+url.PathEscape(id), url.Values{"type": {"movie"}, "limit": {"2"}, "page": {"1"}}, &matches)
		if fault != nil {
			return traktIDs{}, fault
		}
		if len(matches) != 1 || !singleScrobbleLookupPage(header) || matches[0].Type != "movie" || matches[0].Movie.IDs.Trakt <= 0 {
			return traktIDs{}, permanentFault("Trakt movie removal identity is missing or ambiguous")
		}
		actual := matches[0].Movie.IDs
		queriedMatches := (namespace == "trakt" && actual.Trakt == expected.Trakt) || (namespace == "imdb" && actual.IMDb == expected.IMDb) || (namespace == "tmdb" && actual.TMDB == expected.TMDB) || (namespace == "tvdb" && actual.TVDB == expected.TVDB)
		if !queriedMatches {
			return traktIDs{}, permanentFault("Trakt movie removal lookup did not verify the queried identifier")
		}
		if conflictingIDs(expected, actual) || !scrobbleIDsVerified(expected, actual) || (canonical != 0 && canonical != actual.Trakt) {
			return traktIDs{}, permanentFault("Trakt movie removal identity conflicts with supplied IDs")
		}
		canonical = actual.Trakt
	}
	if canonical == 0 {
		return traktIDs{}, permanentFault("Trakt movie removal requires a verified identifier")
	}
	return traktIDs{Trakt: canonical}, nil
}

func (item traktHistoryRemoveItem) MarshalJSON() ([]byte, error) {
	if item.IDs.Trakt > 0 && item.IDs.IMDb == "" && item.IDs.TMDB == 0 && item.IDs.TVDB == 0 && item.IDs.Slug == "" {
		return json.Marshal(struct {
			IDs map[string]int `json:"ids"`
		}{map[string]int{"trakt": item.IDs.Trakt}})
	}
	type plain traktHistoryRemoveItem
	return json.Marshal(plain(item))
}
