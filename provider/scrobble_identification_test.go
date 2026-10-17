package provider

import (
    "testing"
    "time"

    pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

func TestScrobblePrefersSeriesAndEpisodeNumbers(t *testing.T) {
    event := &pluginv1.WatchSyncEvent{
        PositionSeconds: 900,
        DurationSeconds: 1200,
        Media: &pluginv1.WatchSyncMedia{
            MediaType: pluginv1.WatchSyncMediaType_WATCH_SYNC_MEDIA_TYPE_EPISODE,
            ExternalIds: map[string]string{
                "tmdb": "7741850",
                "tvdb": "11965722",
            },
            SeriesExternalIds: map[string]string{
                "imdb": "tt33248156",
                "tmdb": "291431",
                "tvdb": "453660",
            },
            SeasonNumber: 2,
            EpisodeNumber: 5,
        },
    }

    payload := scrobblePayload(event, time.Now())

    if _, exists := payload["show"]; !exists {
        t.Fatal("expected show identifiers in scrobble payload")
    }

    episode, ok := payload["episode"].(map[string]any)
    if !ok {
        t.Fatal("expected episode object")
    }

    if episode["season"] != int32(2) || episode["number"] != int32(5) {
        t.Fatalf("expected S02E05, got %#v", episode)
    }

    if _, exists := episode["ids"]; exists {
        t.Fatal("expected series/episode identification instead of episode IDs")
    }
}
