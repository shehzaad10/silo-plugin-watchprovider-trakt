# Trakt Watch Provider 0.3.0 — lightweight review

## Decision and scope

Prepared for controlled installation testing after the validation recorded below.
Deployment still requires explicit approval. This is a best-effort adapter, not
an exactly-once delivery service. No plugin history database or persistent journal
was added. No production system, account data, deployment, Silo core, SDK or other
provider was changed. No live Trakt scrobbles/history writes, commits or pushes.

This document supersedes the lifetime-cache decisions in RELEASE-REVIEW.md and
DUPLICATE-HISTORY-REVIEW.md. Earlier packages remain unchanged.

## Architecture

Silo owns local history, sessions, durable acknowledgements and export queues;
Trakt owns remote viewing history. The plugin translates and verifies operations.

- Recent terminal outcomes: 4,096 entries, fixed 24 hours from confirmation.
  Definitive not-found rejections share this bounded cache. Replays touch LRU
  recency but do not extend expiry. Expiry is cleaned lazily on viewing operations. Expired entries go first, then least-recently-
  used terminal entries. New successes do not consume a lifetime write budget.
- In-flight/uncertain viewings: separate 64-entry process-wide budget. No expiry
  or eviction. Saturation visibly defers new viewing writes before dispatch;
  known cached outcomes remain available. This exceptional circuit is shared
  across accounts; it is not 64 entries per user. Definitive refusals and valid
  incomplete-stop responses release their reservations.
- Identity: digest of API base, app ID, stable credential scope and local viewing
  ID; stable playback session fallback for stops lacking a viewing-history ID.
  Media identity is an independently verified fingerprint. Distinct users and
  distinct local viewing IDs are not collapsed by title, episode, media ID or time.
- Normal plugin-managed OAuth rotation preserves trakt_viewing_scope_v1 through
  host-encrypted credential attributes. Reconnects or lost metadata can break
  continuity. Old Test 7 credentials retain the existing fallback until refresh.
- Only stop/history operations reserve viewing state. Start, pause, resume,
  lists, ratings and drops are not suppressed by a blanket event-ID cache.
- Uncertainty returns per-event TEMPORARY/RETRY, never APPLIED/NO_CHANGE. Other
  events continue and confirmed results survive in the response. On the inspected
  Silo host, per-event failures count toward its five-attempt export budget;
  an event can remain failed and require operator review. This is visible pending
  work, not proof of remote non-delivery. Account-wide faults retain SDK semantics.

Successful stop/export overlap shares a viewing key. Concurrent callers see an
in-flight retry; after validated completion, the other path returns NO_CHANGE.
Silo persists success and satisfies the corresponding export. No second history
write is generated after a successful scrobble. Watched export still serves manual
marks and genuinely pending playback recovery.

## Destructive removals

Movie removals independently resolve each supplied ID, require a unique canonical
movie and corroborating IDs, and send only the canonical Trakt ID. Episode removals
reuse canonical resolution, require series membership and retain multipart guards.
Ambiguity, incorrect series, missing membership and conflicting IDs refuse deletion.
Only movie/episode item arrays are emitted after preflight, never an accidental
whole-show/season target. Explicit unwatch still removes ALL Trakt plays of the
identified item, including viewings made through other integrations. Keep it opt-in.

## All 12 settings preserved

| Feature | Implementation | Mock coverage / boundary |
| --- | --- | --- |
| Import watched | list_state.go watched states | Every page, episodes, applied limits, settled snapshots; latest timestamp and play-count projection |
| Import paused progress | playbackStates | Playback listing and position/timestamp projection; newer-local conflict resolution belongs to Silo |
| Send watched | history.go applyWatched/addNewPlays | Strict accounting, timestamp normalization, rewatches, partial outcomes and stop/export overlap |
| Send unwatched | applyUnwatched/canonicalRemovalIDs | Canonical movie/episode deletion; ambiguous, conflicting, COPS-series and multipart refusal |
| Favorites | list_state.go/lists.go | Complete paginated snapshots, additions, movie/show scope and not_found |
| Favorite removals | lists.go | Explicit scoped removal payloads and convergent not_found behaviour |
| Watchlist | list_state.go/lists.go | Pagination and additions; order is not advertised |
| Watchlist removals | lists.go | Explicit removal and correct item identity |
| Import ratings | ratings.go | Complete movie/show snapshots, integer 1–10 SDK values |
| Send ratings | applyRatingEvents | Set, clear, invalid input and unknown-item accounting |
| Dropped shows | dropped.go/lists.go | Dropped snapshot, drop/undrop and media-type rejection |
| Playback | scrobble.go | Start/pause/resume, incomplete/completed stops, real percentages, response identity/action/progress/history ID |

The manifest still declares every relevant flag. The host owns each user setting;
no setting, capability or identifier was removed. Native/compatible-client event
generation, durable acknowledgement and visibility reconciliation are Silo-owned;
these tests exercise SDK event fixtures, not a running Silo installation.

Recommended initial settings: watched/progress imports and playback on; favorites
and watchlist available/on for two-way use; watched export supported but review the
existing backlog before enabling; destructive history/list removals off; ratings
import on, export opt-in; dropped synchronization opt-in. No defaults were changed
in Silo or the production connection.

## Rewatch, failure and identity evidence

New lightweight tests cover movie/episode rewatches within minutes, within 24 hours
and after expiry, separate users, full cache, rotation between viewings, exact
replays, session fallback and concurrent stop/export in both directions. An upstream
409 test verifies that a distinct second local viewing is attempted but is NOT
acknowledged when Trakt rejects it. Existing COPS, Peppa Pig, Kardashians, ambiguous
mapping, missing-ID, conflicting membership and multipart regressions remain.

Existing uncertainty tests model transport failures, remote acceptance without a
usable reply, malformed/truncated responses, missing history IDs, 409/503, restart
and rotated credentials. The partial-batch test confirms accepted/unknown/accepted
results and ensures a replay sends no additional POST. The long-lived hold test
advances ten years and verifies uncertainty is not expired.

## Validation and performance

Final validation: 850 Go tests/subtests passed, zero failed or skipped; full race
suite passed; vet and formatting/whitespace checks passed; two Python packaging
tests passed. Final mocked unit and race logs: dist/lightweight-evidence/unit.jsonl and race.log.
Go vet, formatting, git diff whitespace and Python packaging tests are checked
separately. Exact final counts and artifact verification appear in the package's
VALIDATION.md. No intentionally skipped live validation is represented as passed.

The long-running test performs 10,000 successful mocked history writes. The cache
stays at 4,096 and continues admitting distinct viewings. It verifies recent replay,
LRU eviction, expiry and fixed lifetime despite cache touches. No history GET is
needed. BenchmarkLightweightReceiptCache runs 100,000 local cache operations:
1,185 ns/op, 865 allocated B/op, 21 allocations/op, 4,096 retained entries and
approximately 1,857,056 additional live heap bytes on Apple M4/darwin-arm64.
Allocation traffic is not retained memory; the heap estimate includes runtime
allocation effects and is not a portable exact cache size. This supports the
24-hour/4,096 candidate without adding permanent storage. No network latency or
Trakt throughput is inferred from the cache benchmark.

## API compatibility and known limitations

- Restart loses both caches. A remotely accepted operation with a lost host
  acknowledgement can be delivered again. Separate processes do not share holds.
  Replay after cache expiry/LRU eviction can also be submitted again. Silo's durable
  success bookkeeping handles ordinary retirement; this cache is only recent protection.
- Trakt's temporary 409 guard can refuse a genuine immediate rewatch. The plugin
  preserves distinct local intent but cannot guarantee two accepted remote plays.
  A 409 is held as unresolved/conflicting, not declared success or automatically
  retried at expires_at; no artificial timestamp or compensating history write.
- A session-only fallback cannot identify a later history export that first gains
  a different history ID. No media/time heuristic bridges that exceptional gap.
- Trakt receives actual progress. Host completion below Trakt's threshold can
  yield pause and remain unconfirmed; no fake percentage is sent.
- Remote watched data can lag writes. No remote absence or minute-window media
  match is used as proof that resending is safe.
- A fresh Silo library can import matched watched state/latest timestamps, using
  paginated snapshots. The host does not recreate every historical rewatch from
  aggregate play counts. Import tests verify the SDK projection, not a real Silo
  database rebuild. Missing/ambiguous library matches remain host limitations.
- Unwatch is item-wide; list removal and OAuth persistence depend on host version.
  Open Silo #2549 concerns stale connection snapshots overwriting refreshed tokens;
  no Silo fix is included. Check the installed host version before testing.
- Trakt standard writes are paced one/second per token. Other integrations share
  account limits. Existing short 429 retries remain bounded/deadline-aware; missing
  hints retain a conservative five-minute deferral. No speculative retry rewrite.
- Trakt iOS cache behaviour is external. The independent Plex/Scrobblex reproduction
  required no new history submission. No refresh workaround was added.
- Rating conversion to/from Silo's five-star model, show numbering differences,
  remote progress-reset cycles and watchlist order remain documented boundaries.

Sources: [SDK watch sync](https://github.com/Silo-Server/silo-plugin-sdk/blob/6a1b575ae92b47b578648da84b94d77e8427e97f/proto/silo/plugin/v1/watch_sync_provider.proto),
[Silo acknowledgement/export reconciliation](https://github.com/Silo-Server/silo-server/blob/365e3d436fc2fac8e8b3f4f6d42111ff1baeb48b/internal/watchsync/service.go#L2402),
[Trakt scrobble contract](https://github.com/trakt/trakt-api/blob/master/projects/api/src/contracts/scrobble/index.ts),
[history contract](https://github.com/trakt/trakt-api/blob/master/projects/api/src/contracts/sync/index.ts),
[timestamp normalization](https://github.com/trakt/trakt-api/discussions/694),
[watched pagination](https://github.com/trakt/trakt-api/discussions/775),
[rate limits](https://developer.trakt.tv/docs/rate-limiting),
[stale watched reads #972](https://github.com/trakt/trakt-api/issues/972),
[Silo token persistence #2549](https://github.com/Silo-Server/silo-server/pull/2549).

## Changes in this follow-up

| Files | Change |
| --- | --- |
| provider/viewing_receipts.go | TTL/LRU terminal cache, separate unresolved bound, temporary-state documentation |
| provider/provider.go | Preserve per-event results through temporary group faults; canonical removal method dispatch |
| provider/history.go | Continue past uncertain members; canonical removal preflight and canonical-only removal serialization |
| provider/scrobble.go | Stable playback-session fallback for completed stops |
| provider/viewing_receipts_test.go | Replace obsolete lifetime-retention assertions with capacity/expiry/LRU/partial-result tests |
| provider/lightweight_regression_test.go | Rewatches/users/rotation/capacity/overlap/409/removal/uncertainty/performance coverage |
| provider/phase1b_test.go | Partial-result and session-fallback expectations, unresolved saturation fixture |
| provider/helpers_test.go | Require honest per-event temporary retries |
| provider/history_test.go | Canonical lookup fixtures and single-item destructive scope assertion |
| README.md, CHANGELOG.md, UPGRADE.md | Current operating policy and safe review/upgrade/rollback instructions |
| RELEASE-REVIEW.md, DUPLICATE-HISTORY-REVIEW.md | Mark previous lifetime-cache conclusions as historical |
| scripts/package_release.py | Current best-effort review status and instructions in new packages |
| LIGHTWEIGHT-REVIEW.md | This current architecture, coverage, limitations and review record |

## Release identity and provenance

Name: Trakt Watch Provider. Version: 0.3.0. Plugin ID:
silo.watchprovider.trakt.test. Capability: trakt-test. SDK: v0.21.0; API v1.
No cosmetic ID migration or reconnect requirement was introduced.

Base Git revision 1bc71b39823abb7962839e88a81f58085628cb3f plus preserved existing
uncommitted fixes and this follow-up. There is deliberately no release commit.
Package provenance records every included source hash, source archive, dirty state,
Go toolchain, SDK and build flags. This is a review of the captured source, not an
assertion that every current file reproduces the running Test 7 binary.

Artifacts: dist/trakt-0.3.0-lightweight-review/. Linux AMD64, Linux ARM64 and macOS
ARM64 ZIPs contain the executable and matching manifest. Checksums and the source
snapshot accompany them. See UPGRADE.md for in-place replacement after approval,
authentication expectations and same-installation Test 7 rollback limitations.
