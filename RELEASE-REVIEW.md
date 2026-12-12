# Trakt Watch Provider 0.3.0 release review — 19 October 2026

> Historical report for earlier 0.3.0 review packages. Its lifetime-cache policy
> and release decision are superseded by [LIGHTWEIGHT-REVIEW.md](LIGHTWEIGHT-REVIEW.md).


## Decision

**Not production-ready.** A tested, installable local review package is prepared,
but production promotion and deployment are withheld. The remaining critical
problem is that completed-viewing receipts are process-local. A restart or another process can repeat a previously accepted viewing. Normal
plugin-managed token rotation and delayed replay in the same process now retain
receipt protection. The receipt store no longer evicts: new viewing writes defer
when it reaches 1,024 entries. See [the follow-up review](DUPLICATE-HISTORY-REVIEW.md)
for the precise conditions, trade-offs and Test 7 comparison. The existing restart characterization test proves
the gap; its passing result does not prove restart-safe delivery.

No Silo server, SDK, other provider, running installation, database, credential
or Trakt account was modified. No live authenticated request, publication,
commit, push, installation or restart occurred. Research copies are inert local
evidence under ignored dist/release-research, not changes to upstream projects.

## Source provenance

Branch: test/isolated-trakt-plugin. Base revision:
`1bc71b39823abb7962839e88a81f58085628cb3f`, plus pre-existing uncommitted changes.
There were 24 modified tracked files and 19 untracked files at task start.
No changes were discarded, staged or reset. The working fixes include canonical
resolution, strict write-response validation, multipart guards, device auth,
diagnostics, process-local viewing receipts and their regression tests. Earlier
review documents and artifact directories remain historical evidence.

The preserved Test 7 ZIP and executable match their recorded SHA-256 values.
Before implementation, rebuilding the working source with Go 1.26.4,
CGO_ENABLED=0, GOOS=linux, GOARCH=amd64, GOWORK=off, -trimpath and
`-ldflags='-s -w -X main.version=0.2.0-test.7'` produced an executable
**byte-for-byte identical** to the preserved Test 7 executable:
`f11d047197a44e0f287a6379bfe29492d356a9d94e88b4fecd1ea5b87f023e0e`.
The archive hash is
`753a13d7225e1f726f85d221711b4ded8441a40ce4221eaab444ff58e86210aa`.
This establishes a reproducible compiled baseline, despite the dirty Git state.
It does not verify the running installation's checksum, which was not accessed.
Source/build-file baseline hashes are retained under dist/release-research.

The new package records its base revision, dirty state, all included source
hashes, source archive, SDK, flags, toolchain and artifact checksums. A Git SHA
alone does not describe this release candidate. No unrelated research sources,
experimental binaries or local credentials are included in its source archive.

## Silo architecture

Reviewed the project website, official SDK, watch-provider architecture, host
adapter, first-party registration and installer. Upstream revisions inspected:

| Repository | Revision | Commit date (UTC) |
| --- | --- | --- |
| silo-server | 365e3d436fc2fac8e8b3f4f6d42111ff1baeb48b | 2026-10-18 |
| silo-plugin-sdk | 6a1b575ae92b47b578648da84b94d77e8427e97f | 2026-10-17 |
| silo-plugin-watchprovider-simkl | 4a738e14e89f14861e9265c2c2eb23d5398e51df | 2026-10-13 |
| silo-plugin-watchprovider-floppy | 63bd2666461e7a2d2b8adc9b83fdee360c779783 | 2026-10-01 |
| silo-plugin-watchprovider-mdblist | d79d35da952046cbcea43733f52e886dd14c4b73 | 2026-10-18 |

Plugins advertise manifest capabilities and serve typed gRPC services. The host
installs an archive/binary, validates its manifest/platform/checksum, starts the
process and discovers registered capabilities. Merely declaring a capability
does not implement it. The host uses each descriptor's flags and media types to
decide what work to send.

The host owns encrypted per-profile credentials, device/auth flow persistence,
connection management, background scheduling, desired-state events, ordering,
retries, reconciliation and cooldowns. Authenticated RPCs receive configuration
and credentials for that invocation. Returned credentials replace the complete
bundle. Device sign-in registers the separate device-authorization service.
ApplyEvents is at-least-once; replaying one event must not create another play.
The host's completed flag is authoritative for playback completion.

ListRemoteState returns typed watched, progress, list, rating and dropped data.
Complete snapshots authorize removal reconciliation; partial snapshots do not.
The SDK supports more than every individual provider implements, including
watchlist ordering and newer connection preferences. This fork retains the
tagged v0.21.0 dependency, its existing supported features and host compatibility;
it does not raise the SDK simply for parity with MDBList v0.27.

The pinned host grants watch-sync calls a two-minute default timeout. Rate-limit
faults stop/defer a sync; per-item results distinguish rejection, retry,
application and no change. Response-level faults can prevent earlier items'
results from being consumed, which makes transient receipts useful but not
durable. The plugin's one-second local limiter can refuse a slot before dispatch
when the RPC deadline is too close. That can produce the observed retry-after-1s
message without an upstream HTTP 429. No evidence establishes which source
produced the historical message.

Sources: [website](https://siloserver.org/),
[SDK contract](https://github.com/Silo-Server/silo-plugin-sdk/blob/6a1b575ae92b47b578648da84b94d77e8427e97f/README.md),
[host architecture](https://github.com/Silo-Server/silo-server/blob/365e3d436fc2fac8e8b3f4f6d42111ff1baeb48b/docs/architecture/watch-provider-plugins.md),
[adapter](https://github.com/Silo-Server/silo-server/blob/365e3d436fc2fac8e8b3f4f6d42111ff1baeb48b/internal/watchsync/plugin_provider.go),
[installer](https://github.com/Silo-Server/silo-server/blob/365e3d436fc2fac8e8b3f4f6d42111ff1baeb48b/internal/plugins/installer.go).

## Provider comparison

Versions below are manifest versions at the pinned source revisions, not claims
that their latest published binaries contain every inspected source change.
All three repositories have recent upstream commits; production service quality
was not independently tested. D+S means declared and supported by inspected
source paths, not live verified. No other provider tests were run.

| Feature | Simkl | Floppy | MDBList | This Trakt build |
| --- | --- | --- | --- | --- |
| Manifest version | 0.4.1 | 0.3.0 | 0.2.0 | 0.3.0, review only |
| Plugin ID suffix under silo.watchprovider | simkl | floppy | mdblist | trakt.test, retained |
| Capability ID | simkl | floppy | mdblist | trakt-test, retained |
| Auth | Device code | Per-profile API token and server URL | Per-profile API key | Device code / token refresh |
| Watched import/export | D+S | D+S | D+S | D+S, mock tested |
| Unwatched export | D+S | Not advertised | D+S | D+S; clears all title plays |
| Live start/pause/stop | D+S | D+S | D+S | D+S, mock tested |
| Paused-progress import | D+S | D+S | D+S | D+S |
| Favorites/removal | Not available | Not advertised | D+S, opt-in private list | D+S, native favorites |
| Watchlist/removal | D+S, plan-to-watch | Not advertised | D+S, ordered | D+S, membership only |
| Movie/show ratings/removal | D+S; movie export waits for watched | D+S; tracked TMDB titles | D+S | D+S; integer 1–10 |
| Dropped shows | D+S | Not advertised | Not implemented | D+S |
| Genuine rewatches | Opt-in, PRO/VIP; provider merges close plays | Per-play history | Provider folds nearby plays | Distinct local viewing IDs; upstream acceptance not guaranteed |

### Identity, import and retry patterns

- **Simkl:** activities timestamps gate incremental list reads; plan-to-watch is
  a full snapshot. Imports one last watch per title, with separate anime
  handling. Payloads carry external IDs, parent show and episode numbers.
  Anime IDs are interpreted with provider-specific type checks. History export
  checks same-second existing plays; supported rewatch writes explicitly opt
  in. Writes pace at one/second and short limit/lock refusals retry at most twice;
  persistent/quota limits defer. Import identity/completeness problems produce
  sync warnings. Its two-day rewatch merging must not be copied to Trakt.
- **Floppy:** flat, paginated per-play history and durable playback progress;
  history lookups check completed deliveries. Scrobbles use its own
  /api/v1/scrobble/ payload and completion flag; episodes use series identity
  plus numbers. TMDB/manual/anime distinctions constrain ratings. HTTP faults
  map to typed auth/rate/temporary/rejection outcomes; 429 honors Retry-After.
  Older Floppy grouped history can hide entries after the 30th in a day, so
  source support does not prove every deployed server provides complete reads.
- **MDBList:** complete per-play history, cursor/offset completeness checks,
  ordered watchlists and optional private-list favorites. Episode TMDB/TVDB IDs
  are preferred; a provider-specific series/number fallback is supported there.
  History export scans existing plays within a bounded read and relies on
  MDBList's folding when that scan is incomplete. Keys are paced around one
  request/second; short 429 waits retry at most twice, larger/daily limits defer.
  Import warnings and per-play failures are typed. Its private favorites list,
  fallback matching and play-folding are not Trakt guarantees.
- **Trakt:** complete aggregate watched/progress/list reads; explicit pagination
  and progress expansion; canonical episodes and strict returned identity.
  Genuine viewing identity is never replaced with a time-window deduplication
  rule. Per-process receipts hold uncertain outcomes and correlate stop/export.
  No stateless adapter result can close the crash window between remote write
  acceptance and durable host acknowledgement using the current receipt design.

Useful patterns retained are explicit capability flags, bounded retries,
provider-specific identity evidence, snapshot consistency and safe diagnostics.
No parity feature was added without an appropriate Trakt contract.

Sources: pinned [Simkl](https://github.com/Silo-Server/silo-plugin-watchprovider-simkl/tree/4a738e14e89f14861e9265c2c2eb23d5398e51df),
[Floppy](https://github.com/Silo-Server/silo-plugin-watchprovider-floppy/tree/63bd2666461e7a2d2b8adc9b83fdee360c779783),
[MDBList](https://github.com/Silo-Server/silo-plugin-watchprovider-mdblist/tree/d79d35da952046cbcea43733f52e886dd14c4b73).

## Trakt compatibility audit

| Area | Finding and decision |
| --- | --- |
| Start/pause/stop | Existing endpoints remain appropriate. Start resumes; pause saves position. A completed stop requires validated identity, action=scrobble, finite matching progress and a positive 64-bit history ID. HTTP 201 alone is insufficient. |
| Host completion | Test 7 could record a high-progress stop despite completed=false. The review build sends pause at the real percentage for that case; completed=true still requires independent Trakt confirmation. No percentage is forced to 100. |
| HTTP 409 | A recent play is not proof of this logical viewing. Retain uncertainty/hold; no compensating history operation or blind success. |
| HTTP 422 | Only an actual stop below 1% gets the new non-retryable classification. Other 422 behavior stays unchanged. |
| Uncertain writes | Transport/decode failures and unverified success remain held in this process. Restart replay is unresolved; no exactly-once guarantee is claimed. |
| Identity | Canonical episode lookup and verified show membership remain. Missing show identity on export is protective, now named explicitly in diagnostics. Movies retain their working external-ID payload and response checks. |
| Payloads | No verified deprecation requires removing app_version/app_date. Current public schemas omit them but are not proof of deployed rejection. No zero-ID serializer change was needed to preserve successful movie behavior. |
| Watched reads | Explicit page/limit and extended=progress already handle the July 2026 changes; effective response limits drive traversal. Instability detection is retained; it is not an atomic upstream snapshot. |
| History exports | Separate one-viewing POST /sync/history with strict added/updated/not_found validation. No history write follows a stop automatically. |
| Timestamp normalization | Exact minute-normalized rejection echoes now match. Other times and mismatched IDs remain uncertain. This does not merge viewings or reinterpret updated counts as a confirmed new play. |
| History removal | POST /sync/history/remove by item removes all plays. Existing behavior remains explicit; not used as recovery. |
| Lists and ratings | Favorites, watchlist and movie/show rating endpoints remain; removals and paginated full snapshots are preserved. Ratings use 1–10 regardless of website display scale. Watchlist ordering is deliberately not advertised. |
| Paused progress | /sync/playback remains intentionally unpaged: the current sync contract documents all results without page/limit. No new progress timer. |
| Dropped shows | Existing hidden/dropped reads and add/remove writes retained; not confused with other hidden sections. Provider omissions and host agreements limit removal interpretation. |
| OAuth/account | Device code, poll statuses, rotating refresh credentials and /users/settings remain. expires_in is honored; missing refresh retains the previous token. Expiration is estimated from receipt time, not created_at, and no live auth was tested. A compatible optional encrypted credential attribute now preserves the receipt namespace across plugin-managed refresh. It is not a durable receipt ledger. |
| Rate limits | One write/second and paced reads retained. Local deadlines and upstream refusals are distinguished in opt-in logs. No bypass, extra write retry or reduction of the safety delay. |

Relevant 2025–2026 announcements: OAuth expiration changed to 24 hours effective
20 March 2025; watched_at minute precision was announced 29 January 2026;
pagination and watched expansion changes were confirmed live 3 July 2026.
Read-side changes do not impose another write after a completed scrobble.
The timestamp announcement describes identical-item/time deduplication, while
the public sync contract still warns against duplicates. Neither makes sending
two operations for one viewing an acceptable refresh mechanism.

Sources: [scrobble contract](https://github.com/trakt/trakt-api/blob/master/projects/api/src/contracts/scrobble/index.ts),
[sync contract](https://github.com/trakt/trakt-api/blob/master/projects/api/src/contracts/sync/index.ts),
[OAuth guide](https://developer.trakt.tv/docs/authentication-oauth),
[token expiration](https://github.com/trakt/trakt-api/discussions/495),
[timestamp normalization](https://github.com/trakt/trakt-api/discussions/694),
[watched pagination/progress](https://github.com/trakt/trakt-api/discussions/775),
[rate limits](https://developer.trakt.tv/docs/rate-limiting),
[pagination](https://developer.trakt.tv/docs/pagination).

## Independent iOS reproduction

The user reports that on 19 October 2026 Plex + Scrobblex resolved Peppa Pig
S01E36, The Sleepy Princess, through TMDB 475782 after an unsuccessful IMDb
lookup. Around 14:50 UK time, Web showed the correct watched episode/timestamp
and official Trakt iOS showed the history-feed entry but inconsistent watched
state and No activity. Clearing iOS cache around 14:55 corrected the item
without another playback/write. These are user-supplied observations, not
account requests executed here. [Scrobblex](https://github.com/ryck/scrobblex)
is independent of this Silo plugin.

This strengthens the integration-independent cache/read-refresh explanation.
It does not prove whether the stale value originated on-device or in an iOS
backend read. No documented public API lets this plugin invalidate another
client's cache. No iOS workaround was implemented.

## Changes implemented and excluded

| Files | Change and rationale |
| --- | --- |
| manifest.json | Trakt Watch Provider display name, 0.3.0 version, fork publisher/support links and neutral diagnostics text; existing IDs/config/capabilities retained. |
| main.go, main_test.go | Rename runtime wrapper; retain configuration/device service registration; update name/identity compatibility assertion. |
| provider/scrobble.go | Honor host incomplete flag at high progress; classify only documented low-progress stop refusal; project validated outcomes to diagnostics. |
| provider/write_responses.go | Exact normalized rejection timestamp comparison; disallow confirmed completion when host says unfinished. |
| provider/playback_diagnostics.go | Safe action, progress, history-ID presence and confirmation; local/upstream distinction and bounded rate metadata; no raw headers/bodies/history IDs. |
| provider/playback_validation.go | Specific missing_show_identity diagnostic, preserving rejection. |
| provider/viewing_receipts.go, provider/provider.go | Keep the receipt scope through refresh; remove terminal eviction and defer safely at capacity. |
| provider/viewing_rotation_test.go, provider/viewing_receipts_test.go, provider/device_auth_test.go | Rotation, in-flight writes, account isolation, capacity and delayed replay regressions; explicit restart characterization retained. |
| provider/release_regression_test.go | Timestamp/identity boundary, incomplete stop, scoped 422, diagnostics privacy and missing-show regressions. |
| Existing canonical/boundary/identity/history-ID/diagnostic tests | Make intended host completion explicit; extend expected log field allowlist and cover unexpected completion. |
| Makefile, scripts/package_release.py | Manifest-derived version, tagged-module builds and local packages with executable hashes, ZIP validation, runtime manifest, source archive and provenance; no overwrite or publish. |
| README.md, UPGRADE.md, CHANGELOG.md, RELEASE-REVIEW.md | Current behavior, evidence, comparison, build/upgrade procedure and explicit production hold. |
| DIAGNOSTICS.md, INVESTIGATION.md | Add pointers identifying old policy text as historical; preserve earlier evidence. |

Excluded: duplicate history fallbacks, synthetic events, forced percentages,
repeat-scrobble timers, weakened identity guards, speculative movie matching,
new SDK/host dependencies, provider-specific rewatch merging and Silo core
changes. No account actions or changes to watched-export configuration occurred.

## Validation and package status

The initial review validation passed as recorded below. The updated build reruns
the full suite; its final results are in dist/duplicate-review-evidence and the
updated package VALIDATION.md. These older timings are historical:

| Check | Result |
| --- | --- |
| go test -count=1 ./... | PASS; root 0.176s, provider 3.673s |
| go test -race -count=1 ./... | PASS; root 1.419s, provider 6.932s |
| go vet ./... | PASS, no findings |
| gofmt -l . | PASS, empty output |
| git diff --check | PASS |
| Packaging script syntax | PASS |

Exact logs are retained under dist/release-research. Existing coverage includes
movie/episode identity, conflicts/ambiguity, canonical regressions, completed
response confirmation, lifecycle/rewatches, receipt concurrency/capacity,
normalization, rate limits, pagination, authentication and manifest registration.
The restart test explicitly continues to characterize duplicate risk.

An intermediate sandbox run could not bind httptest's loopback listener;
permitted reruns use synthetic local servers. Intermediate completion fixtures
were corrected to specify their intended host flag. A downloaded installer
source accidentally entered Go's package scan and was renamed to inert research
text before final checks. These failures were investigated, not hidden.

Skipped: real account/auth tests, live scrobbles, running-host upgrade/rollback,
other providers' test suites, runtime execution of non-native binaries and
golangci-lint. No account or deployment validation is inferred from mocks.

Updated review outputs live in dist/trakt-0.3.0-review-updated; the initial
review outputs in dist/trakt-0.3.0-review are preserved. Platform ZIPs are named
trakt-0.3.0-linux-amd64.zip, trakt-0.3.0-linux-arm64.zip and
trakt-0.3.0-darwin-arm64.zip. Each contains plugin and manifest.json; checksums.txt
records hashes and provenance.json identifies the complete dirty-source build.
Read UPGRADE.md before considering any future approved installation.

## Remaining limitations and deployment readiness

1. Cross-process replay can still duplicate history. In-process receipts are
   bounded at 1,024 and never evicted, including confirmed outcomes. At capacity,
   existing receipts remain usable and new viewing writes defer indefinitely.
   Normal plugin-managed refresh preserves their scope; reconnects or external
   credential replacement that lose it remain outside that guarantee.
2. There is no provider idempotency key tying a Trakt scrobble to a Silo logical
   viewing. A remote play/time match does not prove a separate local rewatch was
   delivered. No new durable guarantee was invented within this adapter.
3. Completed=true below Trakt's threshold can still return pause and be held.
   Progress is never falsified to avoid that discrepancy. Exact 80% boundary
   wording and response precision remain mocked compatibility assumptions.
4. Unsupported split editions, absent show identity and conflicting mappings
   remain rejected. The known Friends deny-list is not exhaustive.
5. No real host replacement or new live-account acceptance was performed.
   Current source can inform upgrade planning, not certify the running version.

The packages are structurally ready for **offline review and controlled isolated
testing**, not approved replacements on the running server. Production promotion
is held rather than disguising these limitations with a normal version number.
Test 7 remains the unchanged rollback artifact. No Silo core remedy is proposed
or implemented within this task.
