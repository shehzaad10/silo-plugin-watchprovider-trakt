package provider

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"google.golang.org/protobuf/proto"
)

// A missing mapping is not a conflict. It is usable only when another supplied
// episode identifier matches; the caller independently verifies show membership.
func episodeEvidence(expected, actual traktIDs) bool {
	if conflictingIDs(expected, actual) {
		return false
	}
	hasIDs := expected.Trakt > 0 || expected.TVDB > 0 || expected.TMDB > 0 || expected.IMDb != ""
	return !hasIDs || (expected.Trakt > 0 && expected.Trakt == actual.Trakt) ||
		(expected.TVDB > 0 && expected.TVDB == actual.TVDB) ||
		(expected.TMDB > 0 && expected.TMDB == actual.TMDB) ||
		(expected.IMDb != "" && expected.IMDb == actual.IMDb)
}

type scrobbleCandidate struct {
	Season *int     `json:"season"`
	Number *int     `json:"number"`
	IDs    traktIDs `json:"ids"`
}

func canonicalScrobbleEpisode(ctx context.Context, client *apiClient, media *pluginv1.WatchSyncMedia) (map[string]int, *pluginv1.WatchSyncFault) {
	if media.GetSeasonNumber() < 0 || media.GetEpisodeNumber() < 0 {
		return nil, permanentFault("Trakt episode numbers must not be negative")
	}
	own := media.GetExternalIds()
	expected := traktIDsFrom(own)
	for _, ids := range []map[string]string{own, media.GetSeriesExternalIds()} {
		for _, key := range []string{"trakt", "tvdb", "tmdb"} {
			if _, ok := positiveScrobbleID(ids, key); !ok {
				return nil, permanentFault("Trakt identifiers must be positive integers")
			}
		}
	}
	expected.Trakt, _ = positiveScrobbleID(own, "trakt")
	var candidate *scrobbleCandidate
	for _, key := range []string{"trakt", "tvdb", "tmdb"} {
		id, _ := positiveScrobbleID(own, key)
		if id == 0 {
			continue
		}
		var matches []struct {
			Type    string            `json:"type"`
			Episode scrobbleCandidate `json:"episode"`
		}
		status, header, fault := client.scrobbleLookup(ctx, "/search/"+key+"/"+strconv.Itoa(id), url.Values{"type": {"episode"}, "limit": {"2"}, "page": {"1"}}, &matches)
		client.server.playbackLog(ctx, "lookup_candidates", "count", len(matches))
		if fault != nil {
			if status == http.StatusNotFound {
				continue
			}
			return nil, fault
		}
		for i := 0; i < len(matches) && i < 2; i++ {
			e := matches[i].Episode
			logged := &traktEpisode{IDs: e.IDs}
			if e.Season != nil {
				logged.Season = *e.Season
			}
			if e.Number != nil {
				logged.Number = *e.Number
			}
			client.server.diagnoseLookupIdentity(ctx, nil, logged)
		}
		if len(matches) == 0 {
			client.server.playbackLog(ctx, "identity_evidence", "reason", "missing_external_id_mapping")
			if !emptyScrobbleLookupPage(header) {
				return nil, temporaryFault("Trakt empty lookup lacks complete pagination evidence")
			}
			continue
		}
		if !singleScrobbleLookupPage(header) || len(matches) != 1 || matches[0].Type != "episode" {
			return nil, temporaryFault("Trakt episode lookup is ambiguous or lacks complete uniqueness evidence")
		}
		e := matches[0].Episode
		if conflictingIDs(expected, e.IDs) {
			return nil, permanentFault("Trakt episode identifiers conflict")
		}
		actual := map[string]int{"trakt": e.IDs.Trakt, "tvdb": e.IDs.TVDB, "tmdb": e.IDs.TMDB}
		if e.IDs.Trakt <= 0 || actual[key] != id {
			return nil, temporaryFault("Trakt episode lookup is missing queried identity")
		}
		// With no show metadata, retain the stricter requirement that every supplied
		// ID agrees. Missing mappings need independent show-scoped corroboration.
		candidate = &e
		break
	}
	series := media.GetSeriesExternalIds()
	hasShow := hasScrobbleShowIdentity(series)
	if !hasShow {
		if candidate == nil {
			return nil, permanentFault("Trakt episode identity could not be resolved")
		}
		if !scrobbleIDsVerified(expected, candidate.IDs) {
			return nil, temporaryFault("Trakt episode lookup is missing corroborating identifiers")
		}
		return map[string]int{"trakt": candidate.IDs.Trakt}, nil
	}
	scoped := proto.Clone(media).(*pluginv1.WatchSyncMedia)
	if candidate != nil {
		// Provider numbering can differ. Verify the identified episode under the
		// expected show using Trakt's explicit numbers, never silently substitute the
		// local numbered episode for a disagreeing direct identity.
		if candidate.Season != nil && candidate.Number != nil {
			if *candidate.Season < 0 || *candidate.Number <= 0 || int64(*candidate.Season) > 2147483647 || int64(*candidate.Number) > 2147483647 {
				return nil, permanentFault("Trakt episode lookup has invalid numbers")
			}
			scoped.SeasonNumber, scoped.EpisodeNumber = int32(*candidate.Season), int32(*candidate.Number)
		}
	}
	resolved, fault := resolveScrobbleEpisode(ctx, client, scoped)
	if fault != nil {
		return nil, fault
	}
	if candidate != nil && candidate.IDs.Trakt != resolved {
		return nil, permanentFault("Trakt direct and show-scoped episode identities conflict")
	}
	return map[string]int{"trakt": resolved}, nil
}

func emptyScrobbleLookupPage(header http.Header) bool {
	// Like a short nonempty ID search, an empty response can omit pagination.
	// It establishes no candidate; continue with other IDs and verified membership.
	if absentScrobblePagination(header) {
		return true
	}
	for key, want := range map[string]int{"X-Pagination-Page": 1, "X-Pagination-Item-Count": 0} {
		n, ok := scrobbleHeaderInt(header, key)
		if !ok || n != want {
			return false
		}
	}
	pages, ok := scrobbleHeaderInt(header, "X-Pagination-Page-Count")
	limit, valid := scrobbleHeaderInt(header, "X-Pagination-Limit")
	return ok && pages <= 1 && valid && limit > 0
}

// A nonempty map containing only zero or unknown keys cannot prove membership.
func hasScrobbleShowIdentity(series map[string]string) bool {
	if series["imdb"] != "" {
		return true
	}
	for _, key := range []string{"trakt", "tvdb", "tmdb"} {
		if id, ok := positiveScrobbleID(series, key); ok && id > 0 {
			return true
		}
	}
	return false
}
