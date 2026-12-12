package provider

import (
	"context"
	"math"
	"strings"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

// Invalid playback is rejected before metadata reads or writes. CompletionPercent
// is validated but position/duration remains the source of outgoing progress.
func playbackProgress(event *pluginv1.WatchSyncEvent) (float64, *pluginv1.WatchSyncFault) {
	position, duration, completion := event.GetPositionSeconds(), event.GetDurationSeconds(), event.GetCompletionPercent()
	for _, n := range []float64{position, duration, completion} {
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, permanentFault("Trakt playback values must be finite")
		}
	}
	if duration <= 0 || position < 0 || position > duration || completion < 0 || completion > 100 {
		return 0, permanentFault("Trakt playback requires positive duration, position within duration, and completion within 0..100")
	}
	return position / duration * 100, nil
}

// These exact TVDB records describe split parts, not the full Trakt finale.
// https://thetvdb.com/series/friends/episodes/304014
// https://thetvdb.com/series/friends/episodes/304015
// This deny-only guard never maps to a neighbouring episode, uses no title or
// runtime heuristic, and applies even when a direct canonical ID is present.
func episodeExtentFault(media *pluginv1.WatchSyncMedia) *pluginv1.WatchSyncFault {
	if mediaKind(media) != kindEpisode {
		return nil
	}
	id, _ := positiveScrobbleID(media.GetExternalIds(), "tvdb")
	switch id {
	case 304014, 304015:
		return permanentFault("Trakt multipart extent is unverified: Friends TVDB finale parts cannot authorize a combined-episode write")
	}
	return nil
}

// Emit a fixed reason only; faults may contain catalogue paths, so never log
// their full text, event IDs, titles, credentials, or response bodies here.
func (s *Server) historyPreflightDiagnostic(ctx context.Context, fault *pluginv1.WatchSyncFault) {
	reason := "identity_unverified"
	message := fault.GetSafeMessage()
	switch {
	case strings.Contains(message, "requires verified show membership"):
		reason = "missing_show_identity"
	case strings.Contains(message, "extent"):
		reason = "multipart_extent_uncertain"
	case strings.Contains(message, "wrong-show"):
		reason = "wrong_show_candidate"
	case strings.Contains(message, "conflict"):
		reason = "conflicting_ids"
	case strings.Contains(message, "ambiguous"), strings.Contains(message, "unique"):
		reason = "ambiguous_lookup"
	case strings.Contains(message, "missing from"):
		reason = "missing_episode_in_verified_show"
	case fault.GetCode() == pluginv1.WatchSyncFaultCode_WATCH_SYNC_FAULT_CODE_TEMPORARY:
		reason = "transient_or_incomplete_lookup"
	}
	s.logger.WarnContext(ctx, "Trakt episode history rejected before dispatch", "plugin", capabilityID, "reason", reason)
}
