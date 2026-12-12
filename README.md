# Trakt Watch Provider for Silo

The **Trakt Watch Provider 0.3.0** lightweight review build is prepared for
controlled installation testing after validation; deployment requires approval.
[LIGHTWEIGHT-REVIEW.md](LIGHTWEIGHT-REVIEW.md) records the current architecture,
validation and limitations. Earlier review reports describe earlier source states.

Silo owns durable acknowledgements. The plugin keeps at most 4,096 recent
confirmed outcomes for 24 hours, evicting expired entries then least-recently-used
outcomes. Ordinary successful use does not exhaust a lifetime write budget.
A separate process-wide budget holds at most 64 in-flight or uncertain viewings;
these do not expire or get silently evicted. At that budget, new viewing writes
visibly defer. Restart loses both caches. Exactly-once delivery is not promised.
Normal plugin-managed OAuth rotation preserves the cache namespace.

This community fork implements `watch_sync_provider.v1` with SDK v0.21.0. It
keeps plugin ID `silo.watchprovider.trakt.test` and capability `trakt-test` for
connection compatibility. The visible name is **Trakt Watch Provider**. It does not claim the
retired first-party ID or migrate old built-in connections.

## Functionality

- Device-code sign-in and OAuth refresh. Silo owns encrypted credentials.
- Watched movie/episode imports, including play counts and last-watched time.
- Paused-progress imports and event-driven start, pause and stop.
- Canonical episode resolution, show-membership verification when supplied,
  ambiguity/conflict rejection and returned movie/episode identity validation.
- Completed-stop confirmation requires the host's completed flag and Trakt's
  validated completion action, progress and positive history ID. An unfinished
  stop at 80% or higher uses pause with the actual percentage; a documented
  sub-1% stop refusal is non-retryable.
- Separate watched exports and unwatched exports. Unwatch verifies canonical movie/episode identity and removes every play
  of that identified item, including plays recorded by other integrations. A stop never triggers an extra history write.
- Favorites, watchlists and movie/show ratings in both directions, including
  removals; dropped-show synchronization. Watchlist order is not synchronized.

Episode exports require verified show membership. Missing/conflicting identity
is rejected before dispatch. Known TVDB split records for the Friends finale
remain blocked; this is not a general multipart mapping solution.

## Synchronization and diagnostics

Watched reads paginate explicitly and request extended=progress for the show
breakdown. Multi-page snapshots are checked for consistency before being
claimed authoritative. Resume progress uses the documented unpaged
/sync/playback response. Playback remains event-driven.

Writes are paced to one per second per token. Short Trakt 429 waits are retried
at most twice when the deadline permits; longer waits defer. The local limiter
can return a rate-limit fault without making a request if the next slot exceeds
the deadline. Its process-local budget cannot coordinate all clients of the
same Trakt account. Missing Retry-After retains a five-minute deferral.

Detailed diagnostics are off by default. They project fixed actions, validated
completion, history-ID presence, progress, rate-limit origin and bounded numeric
rate metadata. Tokens, raw response bodies and raw history IDs are omitted.
Viewing metadata remains sensitive. See [DIAGNOSTICS.md](DIAGNOSTICS.md).

The official Trakt iOS watched-state discrepancy was independently reproduced
with Plex and Scrobblex on 19 October 2026. No duplicate history submission,
synthetic viewing or repeated scrobble is sent to refresh another app.

## Setup and upgrade

Keep Test 7 installed until deployment is explicitly approved. See
[UPGRADE.md](UPGRADE.md) for replacement requirements and rollback. Do not
install this build as another active writer against the same account.

For a future new installation, create a Trakt API app and configure its Client
ID and optional Client secret. Each profile connects through device-code
sign-in. Trakt controls developer/account access. Changing the client ID can
invalidate existing connections. No new account access is required to build.

## Development

Use Go 1.26.4 with the tagged SDK and GOWORK=off. Tests use synthetic mock APIs.

```sh
make test
GOWORK=off go test -race -count=1 ./...
GOWORK=off go vet ./...
make build
./plugin manifest
make package
# Preserve existing review artifacts when preparing another build:
python3 scripts/package_release.py --go go --output-dir dist/trakt-0.3.0-review-updated
```

Build version defaults to the manifest version. Packaging creates a new
`dist/trakt-0.3.0-review/` with platform ZIPs, checksums, a source archive and
provenance. It refuses to overwrite existing output. It validates packages but
does not run tests or approve production promotion; run validation first.
Builds do not publish or install anything. Historical review documents describe
their own source states, not necessarily this build.

Read [CONTRIBUTING.md](CONTRIBUTING.md) before contributing. License:
AGPL-3.0-only. This community fork is maintained independently of Silo's
retired first-party Trakt provider.
