Current status: this file preserves historical investigation states. Its earlier “authoritative” labels apply to those states only. See [RELEASE-REVIEW.md](RELEASE-REVIEW.md) for the reproducible Test 7 baseline and 0.3.0 review build.

# Scrobble outcome correction — 2026-10-17

## Current implementation status

The 2026-10-17 “Scrobble outcome correction” section is authoritative. Successful HTTP 2xx scrobbles return `APPLIED`, including mismatched or unverifiable responses, with structured diagnostics. Unknown transport delivery returns a temporary fault and can cause duplicate retries.

Earlier implementation policies, comparison tables and test claims are retained as historical investigation notes, not descriptions of current behaviour. The original Cops S01E01 production root cause remains unconfirmed.

This section supersedes every outcome policy and terminal-delivery claim below. Earlier sections remain as investigation history. This correction uses offline synthetic fixtures only; no production access, credentials, live Trakt requests, commits, pushes or deployment.

## Revised policy

Successful HTTP 2xx scrobbles return `APPLIED` without a fault, including malformed or unverifiable successful responses. Episode identity verification still distinguishes verified, unverifiable and explicitly conflicting identities. Unverifiable responses produce a structured WARN. Explicit episode or series conflicts invalidate the matching identity-resolution cache and produce a structured ERROR; acknowledgement does not mean identity was verified. The plugin does not roll back an accepted write. HTTP 409 remains `NO_CHANGE`.

A decode failure takes precedence over partially decoded identifiers, so an unreadable successful response is reported as unverifiable rather than asserting a conflict from incomplete JSON. Other validation, verified episode-ID construction, lookup caching, pacing and bounded rate-limit retries remain unchanged.

Before dispatch, encoding/request-construction failures retain their existing permanent faults; limiter and cancellation failures retain their existing temporary/rate-limit faults. An already-cancelled context is checked before entering `http.Client.Do`. Once `Do` starts, a transport error without successful response evidence is conservatively delivery-unknown, returns a temporary fault and emits a WARN. It does not prove bytes reached Trakt. A success status received before a body error remains known HTTP success. No result can truthfully represent unknown acceptance while guaranteeing this host will neither lose nor duplicate the play.

## Confirmed host behavior at c78d233918ec7297d519fb2702f5473f5109eb9d

Source references below are relative to `Silo-Server/silo-server` at that revision:

- Native `StopPlaybackV2` persists/replays the stop receipt (`internal/api/handlers/playback_service.go:515–611`). With a live session, `finishStopV2` reaches the ordinary native finalizer (`619–642`). Its fallback without a live session writes local history directly, without dispatching a scrobble there.
- Session authority ends before provider notification (`internal/api/handlers/playback_realtime.go:31–81`). Local history completion uses the configured host threshold (`internal/watchstate/service.go:142–160`). `notifyStoppedSession` calls asynchronous `ScrobbleStop`, not the Jellyfin confirmed-stop path (`internal/api/handlers/playback.go:1243–1259`). Provider failure does not undo local completion.
- `PluginProvider.applyScrobble` classifies `REJECTED` as permanent and accepts `APPLIED`/`NO_CHANGE` (`internal/watchsync/plugin_provider.go:542–571`). However, `dispatchScrobble` records any failure without a stop timestamp (`internal/watchsync/service.go:2380–2398`). `ListOpenScrobbleSessions` does not filter permanent errors (`internal/watchsync/repository.go:1833–1843`). `SweepOpenScrobbles` redelivers stops (`internal/watchsync/service.go:2435–2475`), and startup invokes it (`cmd/silo/main.go:2517–2528`). This is a confirmed startup mechanism, not evidence of periodic retries.
- Completed playback gets a pending export before plugin I/O (`internal/watchsync/service.go:2202–2214,2259–2288`). Successful stop dispatch closes the scrobble and satisfies its export (`2400–2417,2480–2489`). Rejection does neither. Export selection has no exclusion for open/rejected scrobbles (`internal/watchsync/repository.go:1328–1341`).
- With watched export enabled, `ExportWatched` reconciles remote history and can dispatch a separate `MARK_WATCHED` event (`internal/watchsync/service.go:922–937,1634–1702`; `internal/watchsync/plugin_provider.go:1191–1203`). This plugin can then POST `/sync/history`. Host matching and the plugin's additional minute-based history check can suppress a recognized play; duplicate creation is conditional, not reproduced.
- Native start leaves the stored scrobble `completed` false. Ordinary stop updates do not persist that field (`internal/api/handlers/playback_v3.go:2210–2214`; `internal/watchsync/repository.go:1668–1719`). A sweep reconstructs the stored value (`internal/watchsync/service.go:2493–2513`), so even successful recovery can skip export satisfaction.

## Diagnostics and privacy

`Server.WithLogger` injects a `slog.Logger` before RPC serving. The default JSON logger writes to stderr. Fixed messages and allowlisted plugin, operation, reason and HTTP-status fields exclude event/history/session/profile IDs, title/external IDs, credentials, credential hashes, raw errors, URLs and bodies. The host forwards plugin stderr to server stderr (`internal/pluginhost/host.go:218–221`), allowing administrators to inspect captured server logs. This is not a durable settings-UI warning or guaranteed alert. Success results omit faults as required by SDK v0.21.0.

## Outstanding risks

Acknowledging a mismatched successful response prioritizes avoiding further writes; it can leave the intended title unrecorded while an incorrect title remains on Trakt. It is not automatic correction. Unknown transport delivery remains eligible for recovery and export; permanent rejection cannot fix that. Crashes or lost RPC replies after upstream acceptance, already-selected/in-flight exports, visibility delays, mismatched identity keys and watch-minute boundaries can still cause duplicates. A process-local event cache cannot coordinate separate history exports across restarts or replicas. Durable host correlation and read-only reconciliation are needed for stronger guarantees. No production duplicate or wrong-title incident is claimed reproduced.

## Validation for this correction

Response-policy tests now expect acknowledgement after HTTP success. Added offline tests cover WARN/ERROR levels, absence of success faults, verified identities without warnings, malformed/trailing JSON, cache invalidation after acknowledged mismatch, logging privacy, pre-dispatch cancellation/encoding failure, and temporary ambiguous delivery. Existing validation, resolution, cache, pacing and 409 regressions remain enabled. These tests exercise plugin behavior; actual host recovery behavior is established by source inspection, not by a simulated status-driven retry test.

Final validation used Go 1.26.4 with `GOWORK=off`, `GOPATH=/private/tmp/trakt-gopath` and `GOCACHE=/private/tmp/trakt-gocache`:

- `go test ./...`: PASS, root package cached; provider 0.265s.
- `go test -race ./...`: PASS, both packages; no races reported.
- `go vet ./...`: exit 0, no output.
- `go build ./...`: exit 0, no output.
- `go run . manifest`: exit 0; output written outside the repository.
- `gofmt -l .`: exit 0, no output.
- `git diff --check`: exit 0, no output.

The initial sandboxed test run could not bind a loopback port. The permitted rerun and subsequent race runs passed with local synthetic HTTP fixtures. Existing unrelated working-tree changes were preserved. No host source was modified or host test suite run.

---

# Safety review implementation — 2026-10-17

Historical policy, superseded by the scrobble outcome correction above. All verification uses synthetic fixtures and local HTTP servers. No production access, real credentials, live Trakt scrobbles, commits, pushes or deployments were performed.

## Accepted writes and identity outcomes

The HTTP client now preserves the received status and headers when successful-response decoding fails, including a deadline during body decoding. Scrobble handling checks that status before classifying the decoding fault: a received 2xx with unreadable JSON returns a terminal `REJECTED` result with a `PERMANENT` fault, rather than `RETRY`. Extra JSON or malformed trailing data is rejected as unreadable. Partially decoded fields do not establish verification because the decoding fault takes precedence. The normal short-429 retry policy remains: a rate-limit refusal does not indicate an accepted write.

Once a scrobble POST reaches the HTTP transport, a transport failure is terminal and reports uncertain delivery. This includes failures where no response headers arrived: the plugin cannot prove whether Trakt committed the request. Requests prevented by the local write limiter remain safely retryable. This conservative choice can lose a scrobble that never reached Trakt, but avoids automatically resending one that might have succeeded.

Episode response validation now returns three internal outcomes:

- **Verified:** every episode identifier actually sent has the same positive identifier in the returned episode, and no supplied show identifier has a shared conflicting value. Direct episode IDs remain authoritative across alternate season/episode numbering. This verifies agreement with the requested ID, not the correctness of the host's catalog mapping or that a completed history entry exists.
- **Explicit mismatch:** shared episode or show identifiers conflict. Show validation runs even when `episode` is absent. A matching episode does not erase a parent-series conflict. The result is terminal `REJECTED` with an explicit conflict message; the matching resolution-cache entry is invalidated. The POST may already have changed Trakt and cannot be rolled back by this result. Stale host series metadata can still cause rejection of a correct episode write.
- **Accepted but unverifiable:** missing/null episode, absent sent namespace, incomplete identifiers, empty/whitespace/204 body, or unreadable successful JSON. Episode scrobbles return terminal `REJECTED` with a message saying Trakt accepted the write but its identity could not be verified and must not be resent automatically. Missing show corroboration alone is not a conflict and does not invalidate an otherwise verified direct episode ID.

SDK v0.21.0 only provides `APPLIED`, `NO_CHANGE`, `RETRY`, `REJECTED` and unspecified. Its `WatchSyncApplyResult` contract requires success statuses to omit faults and rejected results to carry a non-retryable fault. It has no accepted-but-unverified/uncertain-delivery status. Therefore both uncertainty and mismatch use `REJECTED`, distinguished by their safe messages and internal validation outcomes. Neither is reported as success or proof of correct identification. Movie identity validation remains outside this change; legacy empty successful movie bodies remain accepted, while malformed successful movie responses and uncertain movie POST delivery are terminal too. Existing 409-to-`NO_CHANGE` behavior remains unchanged.

## Preflight metadata, pagination and traffic

Before a write, missing corroborating lookup IDs or incomplete uniqueness evidence produce temporary faults; explicit conflicting identifiers produce permanent faults. Failed preflight validation sends no scrobble POST. Invalid local identifiers remain permanent errors. Existing HTTP classifications, including 404 rejection and temporary 5xx/JSON failures, remain in force.

Search lookups explicitly request page 1 and limit 2. A one-row result must have exactly one valid value for each pagination header: page 1, page count 1, item count 1, and a positive applied limit. Missing, empty, malformed, negative, overflowed, duplicate or contradictory metadata does not prove uniqueness and defers the event before POST. This intentionally favors safety over availability if Trakt omits pagination headers; no live request was made to establish their runtime consistency.

A cache belongs to each `Server`, has at most 256 entries including in-flight work, and retains successful resolutions for two minutes without sliding expiry. It stores only hashes of keys and copied positive episode-ID maps. Keys include the base URL, app client ID, access token, and the complete media object (own IDs, parent IDs, media type, season/episode and other supplied media context). Credentials and media are not retained in cache entries. Changes to any keyed input force fresh resolution. Failed resolutions are not cached. Concurrent callers for the same key share in-flight successful resolution; waiters retain their own cancellation/deadline, and the initiating caller's deadline bounds the lookup. If the initiating lookup fails, waiting callers can try again under their own deadlines. Capacity exhaustion bypasses caching rather than retaining additional entries. Explicit POST identity mismatches invalidate completed matching entries.

Within the TTL, an unchanged start/pause/stop lifecycle adds zero GETs for a single supported episode ID, one GET for paired Trakt/TVDB IDs (previously three), or two GETs for show-and-number fallback (previously six), plus three POSTs. Single-ID requests do not occupy the resolution cache. Longer lifecycles, expired entries, changed context, failed resolutions, or cache saturation can require fresh lookups. A cached mapping may change upstream during the two-minute window; the bounded TTL and response checks reduce but cannot eliminate that risk. Restart discards the cache.

Every lookup attempt, including an in-place 429 retry, uses the same credential read limiter as paged reads and the caller's context. Lookup HTTP requests retain the existing request timeout and Retry-After handling. Lookup limiter exhaustion/deadlines defer before POST. This does not move unrelated unpaged GETs onto the shared read limiter.

## Remaining delivery limitations

There is no durable event delivery ledger, automatic reconciliation, or rollback in this patch. A caller that ignores terminal status, independently redelivers an event, restarts after losing an RPC response, or later exports local history can still write again. The plugin does not use an in-memory response cache as a substitute for durable idempotency. Trakt's recent-scrobble 409 window is not an indefinite guarantee. SDK/host support for accepted-but-unverified writes, durable event/history correlation, and read-only reconciliation is needed to distinguish uncertainty without marking it successful or risking a duplicate. A terminal uncertain result can leave local and remote state divergent and requires investigation rather than a blind resend. No production duplicate or wrong-episode incident is claimed reproduced.

## Validation

Updated characterization tests now assert terminal handling of unverifiable episode responses, one POST after malformed 201 when following the returned retry status, and reduced lifecycle lookups. Added direct outcome tests, independent show-conflict cases, status/header preservation, malformed trailing JSON, pagination validation, cache expiry/input isolation/copy ownership/invalidation, failure non-caching, concurrent resolution reuse, canceled callers, shared-limiter deadlines, and terminal transport uncertainty. Existing numbering, wire-ID, fallback, 409, and upstream-failure regressions remain enabled.

Final checks passed with Go 1.26.4, `GOWORK=off`, `GOPATH=/private/tmp/trakt-gopath`, and `GOCACHE=/private/tmp/trakt-gocache`:

- `go test ./...`: both packages passed.
- `go test -race ./...`: both packages passed; no races reported.
- `go vet ./...`: exit 0.
- `go build ./...`: exit 0.
- `go run . manifest >/dev/null`: exit 0.
- `gofmt -l .`: no output.
- `git diff --check`: no output.

Tests using local HTTP servers ran with permission to bind loopback ports outside the filesystem sandbox. All HTTP fixtures use synthetic credentials. The missing-episode-number fallback regression distinguishes absent metadata (temporary preflight failure) from explicitly different numbers (permanent conflict). Existing unrelated working-tree changes were preserved.

---

# Episode identification investigation

The production Cops S01E01 cause remains **unconfirmed**. The uncommitted patch now constructs episode scrobbles with positive Trakt/TVDB IDs only, verifies multiple supported identifiers before writing, and resolves the show-and-numbers fallback through read-only metadata endpoints. Offline tests verify actual HTTP JSON and that ambiguous lookups cause no scrobble write. This is an identification hardening change, not a proven fix for the production incident.

No production server or Hetzner service was contacted. No real Trakt credentials were read or used, and no Trakt API writes were made. HTTP tests use local mock servers and synthetic credentials. Public documentation and source were fetched read-only.

## Implemented revision (2026-10-17)

Historical implementation, superseded by the scrobble outcome correction above. Historical source findings and production uncertainties below still apply. No commit, push, deployment, production access or live Trakt request was made during implementation. All HTTP tests target local mock servers with synthetic credentials.

### Exact behavior

`provider/scrobble.go` keeps the existing RPC interfaces, operations, endpoints, progress calculation, app metadata and 409 handling. Start, pause and stop call the same `scrobblePayload` builder. Movie serialization is unchanged, including its legacy zero fields; this change deliberately scopes clean identifier construction to episode scrobbles. History export, deduplication, authentication and the manifest are unchanged.

Episode payloads no longer use the response-oriented `traktIDs` struct. They contain exactly one positive numeric `trakt` or `tvdb` field under `episode.ids`, with no `show` object, episode TMDB/IMDb/slug fields, zero IDs or empty strings:

```json
{"episode":{"ids":{"tvdb":12016209}}}
{"episode":{"ids":{"tvdb":11961083}}}
```

Those are the tested identification portions for The Kardashians S08E01 and Dragon Ball Super: Beerus S01E01. Full requests retain `progress`, `app_version`, and UTC `app_date`.

Identification rules:

1. A single positive episode Trakt ID takes the direct path; otherwise a single positive episode TVDB ID does. Empty strings and literal `0` mean absent. Negative, non-decimal, whitespace-padded, fractional and overflowing supplied supported IDs cause a permanent safe error before any HTTP request. An invalid supported ID cannot silently fall through to another namespace.
2. When both episode Trakt and TVDB are supplied, a read-only `/search/trakt/{id}?type=episode&limit=2` must return exactly one episode with both IDs matching. The subsequent scrobble contains only the positive Trakt ID. Conflicting, missing or multiple results, or a pagination header indicating another page, cause rejection before POST. HTTP failures retain the existing client's error/retry classification.
3. When neither supported episode ID exists, valid season/episode numbers and a usable series identifier are required. Season zero is allowed; negative seasons and episode numbers below one are rejected. A supplied positive series Trakt ID is verified through `/shows/{id}`. Otherwise, the builder looks up the first usable series TMDB, TVDB or IMDb identifier through `/search/{namespace}/{id}?type=show&limit=2`. It requires one unambiguous show, a positive returned Trakt ID, and matching values for every supplied known series identifier. Missing requested response IDs are insufficient verification.
4. The fallback reads `/shows/{trakt}/seasons/{season}/episodes/{number}`. It requires the requested numbers, a positive Trakt episode ID, and agreement with any supplied episode TMDB/IMDb metadata. An unsupported episode TMDB ID can therefore corroborate a lookup result, but it is never sent as a scrobble identifier. The final POST contains only the resolved Trakt episode ID. The undocumented direct show-plus-numbers scrobble shape is removed.
5. Missing or conflicting fallback metadata returns a permanent safe error without a scrobble POST. Network, upstream and JSON-decoding failures stop construction and follow existing fault handling. No fallback attempts a history write or silently chooses a title match.

Response checks now compare the supported episode ID actually sent, instead of rejecting a direct ID request because providers number the same episode differently. Existing shared-series-ID mismatch detection remains, including supplied series Trakt IDs. These are post-write diagnostics; they cannot undo an upstream wrong play. Existing empty successful bodies, missing response fields and 409 behavior remain compatible.

### Regression coverage and scope

- `provider/scrobble_identification_test.go` checks actual decoded HTTP JSON for both known ID sets on all three playback endpoints. It requires the exact episode key set and absence of a show fallback, so unsupported episode fields and zero/empty placeholders cannot hide behind a typed Go decoder.
- It covers positive Trakt IDs, missing/zero/unsupported-only IDs, invalid numeric IDs, agreeing and conflicting supported IDs, absent/multiple/malformed lookup results, additional lookup pages, upstream 404/503 failures, and verifies that rejected or failed preflight lookups issue no POST.
- Fallback tests cover verified show/episode resolution, conflicting or missing series IDs, multiple shows, wrong episode numbers, conflicting episode TMDB IDs, absent resolved identity and negative seasons. Existing validation tests retain season-zero support and post-write mismatch diagnostics.
- `provider/lists_test.go` retains the exact serialized movie payload assertion. Episode assertions formerly expecting show-first requests were replaced by the stronger HTTP JSON tests.
- `provider/playback_identity_test.go` now expects supported episode IDs on playback while preserving the separate existing history-export path. `provider/scrobble_validation_test.go` reflects verified fallback lookups and episode-ID precedence. `provider/scrobble_response_test.go` retains the Cops mismatch regression.

Known limitations and remaining uncertainty:

- A single supported episode ID is trusted without a new lookup. Coexisting episode TMDB/IMDb metadata is ignored on that direct path and cannot influence Trakt's resolver through the request. This patch does not prove that the one selected ID is correctly mapped inside Trakt. Without preflight for every direct scrobble, conflicts between that ID and unsupported/local parent metadata cannot all be detected before a write. Their mere coexistence does not establish a conflict.
- The fallback checks every supplied known series ID against the returned show, but relies on the read endpoint's canonical show context for the episode's parent. With no corroborating episode ID, it cannot detect a host numbering convention that differs from Trakt's. Such agreement is an assumption of the conditional fallback, not proof about file contents. Season zero is indistinguishable from an absent season in the existing protobuf scalar contract.
- Schema compliance and mock metadata tests do not verify the deployed Trakt resolver or real ID mappings. The source contract for the read-only lookup is [Trakt's public search contract](https://github.com/trakt/trakt-api/blob/a62695dcaaaef57b5bed9a631b0ea6eec020cade/projects/api/src/contracts/search/index.ts); no remote requests were made to validate acceptance in this implementation turn.
- Verification adds one GET per event with both supported episode IDs, or two GETs per fallback event. There is no persistent resolution cache or new retry policy; failures can defer or reject a scrobble that previously attempted an unverified write. Normal single-ID playback adds no requests. Existing client transport, timeouts and upstream rate-limit handling apply.
- History-export payloads still use their existing identification and serialization rules. Pending production exports were not changed. This scrobble change does not establish safety for those separate history writes or resolve the four pending exports.
- Removing placeholders and unsupported episode identifiers eliminates those request variables. It does not establish that either caused Cops. No real-account acceptance test or production event/response capture was performed.

### Validation of this revision

Go 1.26.4, `GOWORK=off`, pinned SDK dependency, temporary `GOPATH=/private/tmp/trakt-gopath` and `GOCACHE=/private/tmp/trakt-gocache`:

| Check | Result |
|---|---|
| `go test ./...` | Passed |
| `go test -race ./...` | Passed |
| `go vet ./...` | Passed |
| `go build ./...` | Passed |
| Build executable to `/private/tmp/trakt-revised-plugin` | Passed |
| `/private/tmp/trakt-revised-plugin manifest` | Passed; manifest still reports 0.2.0 |
| `gofmt -l .` | No output |
| `git diff --check` | No output |

The initial sandbox test run could not bind a loopback port; the authorized run outside the sandbox passed. Compile errors during test editing were corrected before the final successful checks. No platform cross-build, live scrobble, production integration test or lint runner was executed for this revision. Older investigation binaries below predate this revision and must not be mistaken for the current working tree.

## Scope and source evidence

Reviewed all plugin production Go files, manifest, build/CI configuration, and the playback/history test coverage. Checked the pinned SDK v0.21.0 protobuf contract, generated RPC interface, and watch-sync documentation. Traced the relevant Silo native/compatibility playback adapters, identity resolver, plugin adapter, history export, scrobble dispatch, and recovery code.

The local checkout has no release tags. The [upstream v0.2.0 tag](https://github.com/Silo-Server/silo-plugin-watchprovider-trakt/releases/tag/v0.2.0) resolves through GitHub's public tags API to `fd0fa8138dc6ba4bd5caa29f9b5497bce5c3863d`, the parent of `c35265a`. Comparisons and baseline tests use that commit, not an assumed version string.

Host source examined: production revision `c78d233918ec7297d519fb2702f5473f5109eb9d`, compared with previously examined `35ef973bc64af293aff76bcd49fa2dcab82a7f74`. The user identifies production as build-1468, image `ghcr.io/silo-server/silo-server:latest`, with original Trakt v0.2.0. These deployment details are user-supplied; no running image or binary was inspected. The exact production source supports Trakt, whereas the previously examined revision retires it. See the production comparison below.

Relevant contracts and sources:

- [SDK v0.21.0 watch-sync protobuf](https://github.com/Silo-Server/silo-plugin-sdk/blob/v0.21.0/proto/silo/plugin/v1/watch_sync_provider.proto): separate episode/series IDs and numbers; ordered, at-least-once events; typed apply results; host-authoritative `completed`.
- [Silo plugin adapter](https://github.com/Silo-Server/silo-server/blob/35ef973bc64af293aff76bcd49fa2dcab82a7f74/internal/watchsync/plugin_provider.go): `watchEventFromScrobble`, `watchEventFromLocalPlay`, and `mediaFromIdentity` pass episode and series IDs separately.
- [Silo watch-sync service](https://github.com/Silo-Server/silo-server/blob/35ef973bc64af293aff76bcd49fa2dcab82a7f74/internal/watchsync/service.go): pending exports, ordered dispatch, success reconciliation, stale-session stop recovery, and scheduled history export.
- [Silo stable identity resolver](https://github.com/Silo-Server/silo-server/blob/35ef973bc64af293aff76bcd49fa2dcab82a7f74/internal/watchstate/identity.go): episode IDs come from episode metadata; series IDs come from the parent series.
- [Trakt scrobble contract](https://github.com/trakt/trakt-api/blob/2a8928cb9888d4b498c6df0c37f89c6271f40d15/projects/api/src/contracts/scrobble/index.ts): stop can return `action: scrobble` with a history ID, or `action: pause`; recent duplicate scrobbles return 409.
- [Trakt history contract](https://github.com/trakt/trakt-api/blob/2a8928cb9888d4b498c6df0c37f89c6271f40d15/projects/api/src/contracts/sync/index.ts): history writes accept episodes or nested shows/seasons/episodes and do not deduplicate repeated plays.

The current [Trakt episode request schema](https://github.com/trakt/trakt-api/blob/2a8928cb9888d4b498c6df0c37f89c6271f40d15/projects/api/src/contracts/scrobble/schema/request/episodeScrobbleRequestSchema.ts) exposes episode IDs, with only Trakt/TVDB IDs in its referenced episode-ID schema. It does not describe the existing plugin's show-plus-number fallback. This documentation discrepancy does not prove the service rejects the fallback, IMDb, or TMDB episode IDs; actual acceptance remains a controlled-test question. Mocks cannot answer it.

## Current API and new database evidence (2026-10-17)

This section supersedes earlier incident interpretations where they depended on an unknown client, unknown export attempts, or unexamined zero-ID/schema behavior. Earlier source comparisons and test results remain historical evidence. This update changes only this report; existing Go edits were left intact.

### Confirmed evidence and its limits

The following database findings and client details were supplied by the user from read-only production inspection; this investigation did not connect to production or independently query those rows:

| Local title | Episode TVDB | Episode TMDB | Series TVDB | Series TMDB |
|---|---:|---:|---:|---:|
| The Kardashians S08E01 | 12016209 | 7818338 | 414093 | 154521 |
| Dragon Ball Super: Beerus S01E01 | 11961083 | 6886436 | 473154 | 312359 |

Both have correct Silo `watch_identity` values. Their four history-export records remain pending with zero attempts. Seven later exports on the same connection reached `satisfied_by_scrobble`. Both incorrect Cops S01E01 plays have been deleted from Trakt. Playback used the native Apple TV Silo client, on host revision `c78d233918ec7297d519fb2702f5473f5109eb9d`.

These observations weaken a corrupt stored identity explanation and do not support attributing Cops to these four queued `/sync/history` exports. Zero attempts is queue evidence, not a complete HTTP audit: the source has windows between external I/O and durable result recording. The later seven satisfied rows show that native stop-to-export correlation works for other plays on this connection; they do not prove that either affected stop succeeded, or identify its payload. The compatibility-client missing-history-ID path discussed below does not apply to these native-client plays. Deletion prevents examining the original remote history rows unless a prior export or response exists; do not recreate them to investigate.

Read-only public TVDB pages independently resolve [episode 12016209](https://thetvdb.com/dereferrer/episode/12016209) to The Kardashians, season 8 episode 1, and [episode 11961083](https://thetvdb.com/dereferrer/episode/11961083) to Dragon Ball Super: Beerus, season 1 episode 1 (the latter page uses the Japanese series title). This corroborates the episode TVDB identities, not Trakt's internal mappings. Public Trakt page attempts returned an application shell or fetch failure, with no usable identifier mapping. No Trakt API credentials or public-app credentials were used. TMDB episode and series mappings were not independently verified in this update.

### Original v0.2.0 wire payload

Verified against release commit `fd0fa8138dc6ba4bd5caa29f9b5497bce5c3863d`, including [scrobble construction](https://github.com/Silo-Server/silo-plugin-watchprovider-trakt/blob/fd0fa8138dc6ba4bd5caa29f9b5497bce5c3863d/provider/scrobble.go), [ID serialization](https://github.com/Silo-Server/silo-plugin-watchprovider-trakt/blob/fd0fa8138dc6ba4bd5caa29f9b5497bce5c3863d/provider/models.go), and [ID conversion](https://github.com/Silo-Server/silo-plugin-watchprovider-trakt/blob/fd0fa8138dc6ba4bd5caa29f9b5497bce5c3863d/provider/provider.go): episode IDs take precedence over series-plus-numbers. All five ID fields are serialized. Conversion fills IMDb/TMDB/TVDB only, so outbound `trakt` is always zero and `slug` always empty, even if an input map contains a Trakt ID. The comment saying Trakt accepts zero values is a code assertion, not service-validation evidence.

For the supplied IDs, assuming no episode IMDb ID, the identification portions would be:

```json
{"episode":{"ids":{"trakt":0,"slug":"","imdb":"","tmdb":7818338,"tvdb":12016209}}}
{"episode":{"ids":{"trakt":0,"slug":"","imdb":"","tmdb":6886436,"tvdb":11961083}}}
```

These are source-derived reconstructions, not captured requests. If episode IMDb was present it would replace the empty value. Neither request carries the series identity or episode numbers. Start, pause and stop use the same builder. `progress`, `app_version`, and `app_date` accompany the identification. Correct stored history identity does not independently prove the live or recovered scrobble event contained identical IDs.

### Current published schema: acceptance is not matching

Fetched public Trakt HEAD, pinned to [`a62695dcaaaef57b5bed9a631b0ea6eec020cade`](https://github.com/trakt/trakt-api/tree/a62695dcaaaef57b5bed9a631b0ea6eec020cade). The [ID schema](https://github.com/trakt/trakt-api/blob/a62695dcaaaef57b5bed9a631b0ea6eec020cade/projects/api/src/contracts/_internal/request/idsRequestSchema.ts) and [episode scrobble schema](https://github.com/trakt/trakt-api/blob/a62695dcaaaef57b5bed9a631b0ea6eec020cade/projects/api/src/contracts/scrobble/schema/request/episodeScrobbleRequestSchema.ts) retain the previously examined restrictions. They are published client contracts, not proof of the deployed server's validator or resolver.

Offline execution of the actual schema definitions, with imports adapted for Node and the upstream locked Zod 3.25.20 plus zod-openapi 2.2.8, produced:

| Episode `ids` input | Episode request schema result |
|---|---|
| Either reconstructed original ID object | Pass; parsed result retains `trakt:0` and the supplied `tvdb`, strips `slug`, `imdb`, `tmdb` |
| `{"trakt":0}` | Pass |
| `{"tvdb":12016209}` | Pass |
| `{"tvdb":0}` | Pass |
| `{}` | Fail |
| `{"tmdb":7818338}` | Fail |
| `{"tvdb":"12016209"}` | Fail |
| `{"tvdb":null}` | Fail without another qualifying ID |

Thus the original mixed object is **accepted by the episode contract**, but episode TMDB is **not a supported identification field in that contract**. A genuine numeric episode TVDB ID is supported. Zero passes because `.int()` has no positive minimum; this says nothing about whether ID zero identifies a real item or is ignored by the service. Empty strings for omitted fields do not invalidate this Zod object because unknown keys are stripped, not rejected. An empty ID object is different from an object containing a zero Trakt ID.

The proposed `show` plus `episode.season`/`number` payload fails the dedicated episode schema because `episode.ids` is required. A further contract defect limits what a generic validation test proves: the [outer scrobble union](https://github.com/trakt/trakt-api/blob/a62695dcaaaef57b5bed9a631b0ea6eec020cade/projects/api/src/contracts/scrobble/index.ts) tries the movie branch first, whose `movie` is nullish. In the offline test the show-plus-numbers request passed that union and parsed to `{"progress":95}`. Consequently neither an outer-union pass nor a dedicated-schema failure establishes real service support for the patch. Do not use the client parser to normalize outgoing episode requests without checking this behavior.

### Public matching behavior and the Cops hypothesis

The public repository's [README](https://github.com/trakt/trakt-api/blob/a62695dcaaaef57b5bed9a631b0ea6eec020cade/README.md), source tree and source searches show API client interaction, request/response contracts, developer documentation and an OpenAPI server. No server-side media matcher, database query, identifier-zero special case, or Cops fallback implementation was found there. It would be inaccurate to describe these contracts as the deployed Trakt matching implementation.

A [Trakt maintainer's answer about episode scrobble precedence](https://github.com/trakt/trakt-api/discussions/324) documents the lookup order as `trakt`, `imdb`, `tmdb`, `tvdb`, `slug`, followed by title/year and then title fallback. It separately explains that nested show seasons/episodes use numbers. This is first-party behavioral documentation from 2022, not inspected current resolver code, and it predates the narrower published episode schema. It does not establish whether a zero/empty value is skipped, whether failed lookups continue, or which fields the current live episode endpoint accepts. No consensus or cross-check of all supplied IDs is promised by that precedence.

**Hypotheses, not confirmed findings:**

- A bad mapping for a higher-priority populated identifier could win before the correct TVDB ID if the live resolver accepts that identifier. This makes episode TMDB/IMDb worth checking, but there is no public mapping evidence linking either supplied episode to Cops.
- `trakt:0` or empty IMDb/slug might alter an undocumented resolver path. The common malformed placeholder across unrelated titles makes this a useful controlled-test variable, but neither schema acceptance nor published priority proves that zero wins, resolves to Cops, or prevents TVDB fallback. Numeric zero is not evidence of a valid Trakt episode ID.
- A resolver that drops unsupported episode TMDB and ignores zero/empty identifiers should still have a genuine TVDB ID for both requests. A theory that the original requests become entirely unidentified merely because TMDB is unsupported is inconsistent with the supplied positive TVDB values.
- Different live/recovery event contents or a Trakt mapping defect remain possible. Correct initial live display followed by wrong history needs request/response evidence across start and stop; unchanged plugin identity construction alone does not explain a transition.

No inspected public source documents a default to Cops S01E01 or proves that either affected external ID resolves there. The incident is not reproduced by these offline schema tests.

### Recommendation: revise the patch

Keep the response-mismatch checks and their earlier corrections as defensive diagnostics, while recognizing they run after a stop may already have written history. **Revise the show-first change rather than release it as a confirmed fix or revert unchanged to the original payload.**

1. Build outbound IDs explicitly from known, usable values; omit zero/empty placeholders. Use request-specific outbound models instead of blindly serializing the response-oriented `traktIDs` struct. Preserve legitimate season zero separately. Clean the series IDs in show-plus-numbers requests too: the existing patch still emits `trakt:0`, so it does not isolate that hypothesis.
2. Prefer a verified positive Trakt episode ID when available, or a positive TVDB episode ID supported by the published episode contract. Do not forward episode TMDB/IMDb as documented scrobble identifiers on the strength of response fields or legacy sync examples. Fixing Trakt input conversion would be required before claiming the plugin supports host-supplied Trakt IDs.
3. Retain show-plus-season/episode as a conditional fallback or a verified mitigation for these titles once real endpoint support and numbering agreement are established. If necessary, resolve a clean show ID plus numbers through a read-only lookup, verify returned episode/series IDs, then send the resolved positive Trakt episode ID. This avoids relying on the incomplete show-plus-number request contract. Such API lookups require separate authorized credentials and were not performed here.
4. Fail explicitly when no supported identity is available; do not silently downgrade to zero IDs. Apply the resulting serialization rules to start, pause and stop together. Evaluate history addressing separately against its own contract and deduplication keys; do not assume a scrobble-only fix protects future pending exports.

Before selecting a permanent addressing preference, obtain sanitized original start/stop or recovery requests and responses if retained, and read-only Trakt lookups by each positive episode ID and by series-plus-numbers. Check the same identifiers with placeholders removed. This evidence can distinguish upstream mapping from event differences without writing watched history. The current authorization does not permit credential use, so this remains an explicit evidence gap, not an action taken.

### Validation for this update

Only `INVESTIGATION.md` was edited. Public HTTP requests were unauthenticated GETs. The upstream archive and offline dependencies were placed in `/private/tmp`; schema tests ran locally without Trakt requests. Test script: `/private/tmp/trakt-schema-check/check.cjs`; run with `node /private/tmp/trakt-schema-check/check.cjs`. The test exercises schema parsing, not media resolution. No new plugin behavior was implemented, so prior Go validation below was not rerun or presented as validation of this recommendation. No credentials were inspected, no history entries were created, and no production state, commits, pushes or deployments were changed.

## Exact production revision comparison

Fetched public GitHub source archives for both full commit hashes and checked the [production commit API response](https://api.github.com/repos/Silo-Server/silo-server/commits/c78d233918ec7297d519fb2702f5473f5109eb9d): SHA `c78d233918ec7297d519fb2702f5473f5109eb9d`, tree `3ee8545d043917857df8312a882206c8008c2ed5`, committed 2026-10-16 02:55:03 UTC. This pins the investigation to source, independently of the mutable `latest` image tag. Archives were extracted under temporary directories; no host source was changed or executed. The original v0.2.0 manifest declares a maximum batch size of 100, so this production sync sends at most 100 eligible plays per plugin batch/run.

### What changed between the examined hosts

| Area | Production `c78d233` versus previously examined `35ef973` |
|---|---|
| Episode identity | `internal/watchstate/identity.go` and `internal/watchsync/scrobble_identity.go` are byte-identical. Own IDs come from episode IMDb/TMDB/TVDB fields, series IDs from the parent series, and numbers from the episode row. No Trakt-specific resolver branch. |
| Plugin event construction and dispatch | `internal/watchsync/plugin_provider.go` is byte-identical. Start/pause/stop use the same media conversion; history export uses that conversion too. |
| Native playback | `playback_service.go`, `playback_realtime.go`, and the stop/history/identity functions in `internal/api/handlers/playback.go` are unchanged. That file's differences concern subtitle segment serving. `playback_v3.go` has transport/planning differences; its start scrobble construction has no identity-selection change. |
| Compatibility playback | `playback_scrobble.go` and `terminal_scrobble_recovery.go` are byte-identical. `streams.go` differs only in an audio-restart logging variable; its stop staging, cleanup and delivery are unchanged. |
| Stop success and recovery | `service.go` has no behavioral difference in scrobble persistence, dispatch, success reconciliation or sweep logic. Repository scrobble and export-satisfaction SQL is unchanged. |
| Pending exports | Production reads up to 100 oldest pending/failed rows, then sends at most one plugin batch per sync. The later revision drains batches using a `(watched_at,id)` cursor, adds a deadline reserve, protects exports created after the history snapshot, rechecks history visibility, and reloads connection credentials between batches. These affect scheduling/races, not episode-ID selection. |
| Trakt availability | Production maps first-party `silo.watchprovider.trakt` to `trakt`; the later revision removes that mapping and filters retired Trakt installations during registration. |

Sources: [production resolver](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/watchstate/identity.go#L45), [production adapter](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/watchsync/plugin_provider.go#L1191), [production export loop](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/watchsync/service.go#L1621), [later export loop](https://github.com/Silo-Server/silo-server/blob/35ef973bc64af293aff76bcd49fa2dcab82a7f74/internal/watchsync/service.go#L1628), [production registration mapping](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/watchsync/first_party.go#L28), [later registration filter](https://github.com/Silo-Server/silo-server/blob/35ef973bc64af293aff76bcd49fa2dcab82a7f74/cmd/silo/main.go#L4512).

There **are Trakt-specific host facilities**, including first-party key/config migration and collection/discovery access (`AppClientID`, `AccessToken`, and the [Trakt collection client](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/metadata/trakt/client.go#L269), which issues GET requests). No Trakt-specific playback, stop-to-history conversion, Cops fallback, or identity substitution was found in the traced host paths. Provider settings, declared capabilities, media support and history-source exclusion can differ across plugins; generic dispatch does not imply identical provider HTTP payloads.

### Stop versus history metadata

The host does not deliberately choose different episode IDs for stop. Native start/pause/stop resolve the current catalog identity separately. Native stop first saves a history row with a stable identity, then resolves its scrobble identity again. Later export reads the **identity stored in the history row**, rather than re-resolving its external IDs. Thus separate reads, metadata changes, lookup failures, or different playback targets can produce different values without a provider-specific branch. No such difference has been captured in production.

The event envelopes intentionally differ:

- Scrobbles carry session ID, position, duration, calculated completion percentage, `completed`, current occurrence time, and a scrobble event ID. Native completed stop normally carries the local history ID.
- `MARK_WATCHED` carries the history ID as event ID, stored watch time, duration and provider item key, with reconciliation origin. It does not populate session ID, position, completion percentage or `completed`. Both use the same `mediaFromIdentity` for own IDs, series IDs and episode numbers.
- Titles/years are best-effort catalog enrichment on both paths; a timeout can omit them. They do not replace external IDs. See [media title enrichment](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/watchsync/media_titles.go#L30).

Sources: [native stop/history and re-resolution](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/api/handlers/playback.go#L1033), [history identity snapshot](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/watchstate/service.go#L143), [export identity extraction](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/watchsync/service.go#L1963), [event envelopes](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/watchsync/plugin_provider.go#L1191).

### Can successful stop be followed by MARK_WATCHED?

**Yes, under specific conditions; it is not an unconditional follow-up to stop.** Host success means the plugin returned `APPLIED` or `NO_CHANGE`, not that the host verified a Trakt history ID or returned episode. Original v0.2.0 ignores Trakt's scrobble response body and maps 409 to `NO_CHANGE`.

For native completed stop with a history ID and usable provider key, the host inserts a pending export before provider I/O. After plugin success it records stop delivery and marks the `(connection_id,history_id)` export `satisfied_by_scrobble`. Upsert preserves this terminal status, and pending selection excludes it. A later reconciliation or local watched event for **that same history ID** normally sends nothing. The SQL guard is per play, not per episode. See [stop persistence and success](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/watchsync/service.go#L2201) and [export SQL guards](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/watchsync/repository.go#L1302).

Confirmed source paths that can still send a separate watched event:

1. **Compatibility playback has no history correlation on its scrobble event.** `compatScrobbleEvent` populates `Completed` but never `HistoryID`. Stop staging snapshots that event. Cleanup calls `FinishSession`; the native finish hook records local history using the deterministic compatibility play ID, without attaching that ID to the staged event. Consequently both pending-export persistence and successful-stop reconciliation skip it. A later enabled watched-export sync can select the completed local row and send `MARK_WATCHED`, even after a successful compat stop. This correlation gap exists in **both** examined revisions. Sources: [compat event](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/jellycompat/playback_scrobble.go#L62), [cleanup/finish](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/jellycompat/streams.go#L1920), [staging and delivery](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/jellycompat/streams.go#L2004), [deterministic history ID](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/api/handlers/playback.go#L1307), [finish hook](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/api/handlers/playback.go#L1396).
2. **A concurrent export already selected the row, or database reconciliation failed after upstream success.** Export selection and external stop delivery/satisfaction are not one transaction or one queue. An export selected before satisfaction is not rechecked immediately before RPC. A crash/error between remote success and local satisfaction leaves a window for export. Recovery attempts to close this window; it cannot retract an RPC already sent. This is a source-derived race possibility, not an observed production race.
3. **A distinct history row exists**, for example another completed play, eligible cross-provider import, or a manual mark that actually creates a new row. It has a different history ID and is not suppressed by the earlier stop. Manual marking an already completed target is normally a no-op. A stop without `completed=true` or a history ID does not satisfy a later independently recorded completed row. Sources: [manual watched dispatch](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/api/handlers/watch_state_service.go#L190), [local export](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/watchsync/service.go#L1774).

A later export requires an eligible completed local history row, provider watched-export capability, enabled connection export, usable identity, a runnable sync and a pending/failed export with fewer than five attempts. Same-provider imported history is excluded; other-provider history can be eligible. `PluginProvider.FetchHistory` returns no remote plays, so the host relies on durable export rows rather than independently checking Trakt scrobble history. Original v0.2.0 then performs its own minute-level history deduplication before `/sync/history`; dispatching `MARK_WATCHED` does **not** prove a second HTTP write occurs. Sources: [sync export gate](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/watchsync/service.go#L922), [provider history behavior](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/watchsync/plugin_provider.go#L433).

### Recovery limits and incident interpretation

Open-session recovery rebuilds stop from persisted session IDs, numbers, duration and last progress; it does not freshly resolve episode IDs. Start/resume upserts identity, but ordinary pause/stop updates only action, progress, history ID and delivery/error fields. In particular, ordinary stop does not update persisted `completed` or duration; confirmed-stop preparation updates those fields but does not replace an existing session's external IDs. A recovered event can therefore differ from the latest live stop. The sweep selects unsent sessions except `stop_confirming`/`stop_retry`; confirmed compat retries use the staged-terminal machinery instead. Pending successful-stop reconciliation requires persisted `completed=true` and a nonempty history ID, so it cannot repair the compat missing-ID case, and an ordinary session whose completion remained false may miss that recovery selection. Sources: [session persistence](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/watchsync/repository.go#L1672), [recovery queries](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/watchsync/repository.go#L1833), [sweep/reconciliation](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/watchsync/service.go#L2423), [compat recovery](https://github.com/Silo-Server/silo-server/blob/c78d233918ec7297d519fb2702f5473f5109eb9d/internal/jellycompat/terminal_scrobble_recovery.go#L11).

The user reports correct Floppy identification, correct Simkl tracking reported by other users, and correct Trakt display during playback followed by Cops S01E01 at completion. These are useful observations, not inspected event traces. They favor comparing the actual stop and history requests, including each provider's choice of own IDs versus series-plus-numbers. They do not establish identical metadata, client path, completion thresholds, settings or provider matching. The compat correlation gap is a concrete source finding, but the latest native Apple TV client evidence excludes it for these affected plays; a later watched export and any change of scrobble identity remain unverified. A second path alone does not explain Cops: with unchanged identity v0.2.0 still prefers own episode IDs for both stop and history.

This update used source reads, exact-snapshot comparisons and static control-flow/SQL review only. Existing source tests for successful-stop satisfaction and persistence-failure recovery were inspected, not executed. No host integration or new Go tests were run for this documentation-only update. Production logs, plugin RPCs, Trakt requests/responses and deployed image provenance remain uninspected. The latest database findings are user-supplied and recorded above.

## Playback and history lifecycle

1. Silo resolves a playback target to episode IDs, parent series IDs, and season/episode numbers. Native pause transitions resolve identity again; resume sends another start. Compatibility playback has its own report ordering and terminal recovery.
2. The host plugin adapter constructs `WatchSyncEvent` and calls `ApplyEvents`. The SDK transports the identity; it does not select a Trakt episode.
3. The plugin sends start, pause, and stop to `/scrobble/start`, `/scrobble/pause`, and `/scrobble/stop`. All three use the **same identification builder**. With identical media metadata, v0.2.0 does not switch from a correct series identity on start to a different episode identity on stop. Progress and endpoint change; identity selection does not.
4. Trakt decides whether stop records history from progress. The plugin computes position/duration and ignores `completed`, `completion_percent`, and the returned `action`/history ID. A 409 becomes `NO_CHANGE`. There is no plugin-local fallback from a failed scrobble to `/sync/history`.
5. In both inspected host revisions, completed stop with a usable history ID/key persists a pending history export before provider I/O. Successful stop with `completed=true` and a history ID satisfies that export after database updates succeed. Failure can leave recovery/export work pending. Compatibility stops omit the history ID, so their separately recorded local history is not covered by this guard. Open-session sweeping can resend a stop using persisted identity. Compatibility terminal recovery can redeliver staged stops.
6. A separate `MARK_WATCHED` event reaches `applyWatched`. The plugin reads `/sync/history` around the watch minute, compares keys, and posts unmatched plays. It prefers episode IDs; only episodes without those IDs use nested show/season/episode objects. `MARK_UNWATCHED` follows the same identity preference for removal.
7. Remote-state import reads watched lists and playback progress. It does not write watched history directly. The history write discards its response body, including `not_found` and added counts, and treats a successful HTTP status as applied.

Authentication, list/rating/drop operations, and request pacing do not substitute a Cops identity. There is no production-code Cops constant or default S01E01 selection. Numeric conversion failures yield zero; host metadata and upstream matching still require investigation.

## Confirmed findings

| Behavior | v0.2.0 | c35265a | Working candidate |
|---|---|---|---|
| Episode scrobble with own and usable series IDs | Own IDs | Show + numbers | Show + numbers |
| History export with own and series IDs | Own IDs | Own IDs | Own IDs |
| Reject returned wrong series/number | No validation | Yes, when response fields permit comparison | Same |
| Correct ID-only response when host numbers are absent | Accepted | Incorrectly rejected | Accepted |
| Correct ID-only response with different provider numbering | Accepted | Incorrectly rejected | Accepted |
| Conflicting returned episode ID with absent numbers | Accepted | Incorrectly accepted | Rejected |
| Empty successful scrobble body | Accepted; body ignored | Accepted via EOF exception | Same |

`TestPlaybackAndHistoryEpisodeIdentificationPaths` exercises `ApplyEvents` through mock HTTP start, pause, stop, and a separately supplied watched event. It verifies that stop does not invoke a hidden history fallback, and that the history event sends the original own IDs despite the scrobble response returning a different episode ID. The plugin does not persist that returned correction. This is a payload/path reproduction, **not a reproduction of Trakt's real Cops matching** or a test of the host database/orchestration.

The candidate's original Cops response test supplies the wrong title in a mock response. It proves detection after a write; it does not prove why production selected Cops. A stop may already have written the wrong play before validation rejects it. No rollback occurs. A rejection can leave host recovery/export pending, where own episode IDs are still preferred.

Empty-body handling preserves v0.2.0 compatibility after adding response decoding. It neither corrects episode IDs nor establishes that a play was recorded. Missing response fields and non-overlapping ID sets remain unverifiable and are accepted. Malformed JSON is retryable; a later retry can encounter 409. Duplicate prevention beyond Trakt's recent-scrobble window remains a separate limitation.

## Hypotheses, not established causes

- **Different completion metadata or recovery identity:** correct live playback and wrong completion are consistent with differing start/stop events, persisted session identity, or local history identity. No captured events are available to confirm this.
- **History export using incorrect own IDs:** confirmed as a possible path if the host supplies those IDs and sends a watched event. The candidate does not fix it. Neither incorrect production IDs nor an actual history export during the incident has been demonstrated.
- **Trakt resolving a valid-looking payload incorrectly:** possible, including inconsistent or stale external-ID mappings. No actual response or read-only mapping evidence ties the supplied IDs to Cops.
- **Zero/empty identifiers affecting matching:** all outbound `traktIDs` objects include `trakt:0`, empty slug/IMDb, and missing numeric IDs as zero. This is confirmed serialization, but no evidence establishes that Trakt resolves those values to Cops. Changing serialization solely on that assumption would not establish a fix.
- **Different numbering conventions:** preferring show + numbers can select a different episode when Silo metadata and Trakt use different episode ordering. Own episode IDs are not inherently wrong. The preference change is conditional mitigation, not a universally safer identity rule.

Correct playback establishes the media file selection, not external-ID correctness. Correct live display supports investigating completion paths first, but does not distinguish scrobble stop, a later history export, or upstream matching.

## Earlier candidate changes (superseded by implemented revision)

The smallest verified correction to `c35265a` is to validate the identity actually sent: compare numbers for show-plus-number requests, and shared episode IDs for ID-only requests. That avoids rejecting legitimate ID-only responses and detects conflicting returned episode IDs. The helper excludes negative seasons from the preferred show path and preserves season zero for specials. It does not add general input validation.

Files changed relative to `c35265a`:

- `provider/scrobble.go`: the validation correction and shared identity-selection helper.
- `provider/scrobble_validation_test.go`: ID-only regressions, alternate numbering, specials, wrong series, conflicting own IDs, empty/whitespace/204 responses, malformed JSON, and 409.
- `provider/playback_identity_test.go`: mock HTTP lifecycle and history-path characterization.
- `provider/scrobble_identification_test.go`, `provider/scrobble_response_test.go`: gofmt only; these candidate files had formatting drift.
- `INVESTIGATION.md`: this report.

No history identification or deduplication policy was changed. There is insufficient evidence to choose the smallest reliable **production root-cause fix**. If a captured history export proves wrong own IDs, address their source or deliberately align history addressing and deduplication with a verified show identity. If a correct stop request returns Cops, investigate Trakt's mapping before broadening host changes. Merely rejecting a post-write response cannot prevent the wrong entry.

## Earlier validation

Used Go 1.26.4, `GOWORK=off`, the pinned SDK dependency, and temporary GOPATH/build caches. Go was absent from PATH; the official toolchain was downloaded to `/private/tmp/go`. Initial tests failed at dependency setup because sandbox DNS blocked module downloads; an approved retry downloaded dependencies and passed.

- Untouched v0.2.0 snapshot: `go test ./...` passed.
- Initial c35265a checkout: `go test ./...` passed.
- New identity/path tests on a temporary c35265a snapshot: three expected failing subtests (absent numbers, differing provider numbering, conflicting episode ID). The path characterization passed.
- New identity/path tests on a temporary v0.2.0 snapshot: expected failures for show preference on start/pause/stop and missing response mismatch detection. These are comparisons, not unexplained remaining suite failures.
- Working candidate: `go test ./...` and `go test -race ./...` passed.
- `go vet ./...`, `go build ./...`, and `go run . manifest` passed.
- Static builds passed for linux/amd64, linux/arm64, and darwin/arm64, with `main.version=c35265a-investigation`. Binaries are `/private/tmp/trakt-candidate-{linux-amd64,linux-arm64,darwin-arm64}`.
- `gofmt -l .` and `git diff --check` produced no output.
- golangci-lint and a running Silo integration were not run. No live Trakt validation occurred.

No commits, pushes, pull requests, or deployments were made.

## Controlled-test handoff

Use a compatible isolated Silo build and test profile. The exact production host source is now pinned above; use the now-confirmed native Apple TV playback path. The previously examined later revision retires this plugin. The built artifacts are uncommitted investigation builds; the manifest still declares 0.2.0, so distinguish them by build version and checksum rather than that manifest field.

Before any real-account test, capture or replay sanitized start, pause, stop, and watched events through mocks. Record event/session/history correlation, own IDs, series IDs, numbers, position, duration, `completed`, endpoint, status, returned item IDs/numbers, action, and history ID. Exclude all credentials and authorization headers. Include a completion failure followed by a separately delivered watched event, and a stale-session stop.

For an existing offending play, a separately authorized read-only history inspection can distinguish `action: scrobble` from `action: watch` and identify the resolved episode IDs; this investigation performed no such inspection. Couple that evidence with the outgoing event/request to identify the responsible path. Read-only resolution of each supplied external ID can then test the metadata/mapping hypothesis without creating history.

Acceptance requires correct identity through completion and recovery/export, with no unexpected duplicate play. A mock test with a hard-coded Cops response is not acceptance evidence. Real watched-history creation remains outside this investigation's authorization.
