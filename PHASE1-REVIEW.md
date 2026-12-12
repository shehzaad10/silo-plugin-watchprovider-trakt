# Phase 1 source review — NOT READY

Historical review: [PHASE1B-REVIEW.md](PHASE1B-REVIEW.md) supersedes the
history reconciliation and scrobble acknowledgement findings below. The earlier
minute-based history matching and HTTP-only acknowledgements have been removed.

This working tree contains a partial implementation of the requested test.6
safeguards. It is not a deployment candidate. The manifest remains
`0.2.0-test.5`; no installation ZIP or release binary was produced. Installed
plugins, services, settings and credentials were not changed.

## Implemented

- Watched episode exports now require supported show identity, canonical episode
  resolution and independently verified show membership before history I/O.
  Conflicting, ambiguous, absent or incomplete identity evidence never reaches a
  history POST. Transient lookup failures retain their retry classification;
  definitive invalid identity is rejected. Movie payload construction is unchanged.
- Episode exports use only a positive canonical Trakt ID. History reconciliation
  recognizes canonical episode keys in addition to the existing external-ID keys.
  When episode reconciliation encounters a remote episode without a canonical ID,
  it fails closed rather than creating a possible duplicate. Movie-only history
  reconciliation is unaffected by that check.
- An explicit deny-only guard rejects TVDB episode IDs `304014` and `304015` in
  both live scrobbling and watched export, including a cached/supplied canonical
  identity. These are Friends' split finale parts. No title, runtime ratio,
  neighbouring episode, or decrement rule authorizes a mapping. The guard rejects
  start and pause too: Phase 1 does not establish a safe multipart progress model.
- Playback rejects non-finite position, duration or completion; nonpositive
  duration; negative position; position beyond duration; and completion outside
  0..100. Valid progress remains position/duration, without clamping or rounding
  it to 100. CompletionPercent is range-checked, not treated as an alternative
  source of outgoing progress. The SDK does not indicate whether a zero-valued
  completion field was omitted; no equality assertion is made between that field
  and position/duration.
- Optional-secret handling was selectively adapted from the community fork:
  client ID remains required; configured secrets remain supported; absent secrets
  are omitted from device-token and refresh bodies. Existing token persistence,
  rotation and error handling remain. There is no browser PKCE implementation.
- Diagnostics distinguish wrong-show candidates, ambiguous/incomplete lookup,
  missing external-ID mapping, missing episode in a verified show and known
  multipart extent uncertainty. History preflight warnings use fixed reasons and
  exclude raw faults, IDs, titles, tokens and response bodies. Existing opt-in
  playback diagnostics, bounded cache and shared read pacing remain.

## Critical blocked work

The complete requested history acceptance/recovery policy is NOT implemented.
In particular, `addNewPlays` still uses the inherited response policy: it does
not inspect `not_found` or establish per-item acceptance from response counts.
Partial acceptance, malformed/empty successful responses, uncertain transport
outcomes, and ambiguous batch correlation still need a complete design. Do not
interpret passing identity tests as proof of safe acceptance or exactly-once
history export. Movies retain this inherited response/delivery limitation too.

The following sources were inspected read-only at host revision
`c78d233918ec7297d519fb2702f5473f5109eb9d`. This is a cached checkout previously
identified as deployed source, not fresh verification of the running image:

- `internal/watchsync/plugin_provider.go`: ExportHistory maps APPLIED/NO_CHANGE
  to Sent, REJECTED to NotFound, and RETRY to Failed. Scrobble success returns nil.
  `watchEventFromScrobble`, `watchEventFromLocalPlay` and `mediaFromIdentity` were
  inspected for metadata and correlation fields.
- `internal/watchsync/service.go`: `ExportWatched` commits those outcomes.
  Completed scrobbles persist an export before provider I/O. Successful stop
  dispatch can satisfy it. `SweepOpenScrobbles` can redeliver open stops.
- `internal/watchsync/repository.go`: `ListPendingHistoryExports` selects pending
  and failed rows only while attempt_count < 5; `MarkHistoryExportStatus`
  increments that count. `not_found` is terminal.
- SDK v0.21.0 `WatchSyncApplyResult` supports APPLIED, NO_CHANGE, RETRY and REJECTED;
  success cannot carry a fault. It has no durable uncertain-delivery/hold state.
  Batch-level faults cause per-item results to be ignored.

Changing uncertain delivery to REJECTED can suppress a legitimate play as
not-found. Returning success without acceptance can satisfy an unsent export.
Returning RETRY can duplicate a previously accepted write; blanket deferral also
exhausts the host's five-attempt budget. A temporary pre-dispatch deferral approach
was removed after this contract inspection. No replacement success semantics or
persistent process-local workaround remains in the final source.

Required next design: durable per-event delivery state/outbox; a reconciliation
hold that does not consume ordinary retry attempts; correlation between live
scrobble, recovery and watched export; read-only reconciliation before uncertain
resend; and per-item accepted/not-found accounting. Parsing definitive not_found
responses is useful independent work, but does not solve the remaining accepted
and uncertain batch outcomes. It is deferred here with the complete response
policy rather than represented as solved.

Existing live scrobble acknowledgement behavior is unchanged: an accepted 2xx
with mismatched/unverifiable identity is acknowledged with diagnostics and cache
invalidation where appropriate. Transport uncertainty remains retryable. A
response check occurs after the upstream write and cannot undo it. These are
release blockers, not proof that the Cops incident was reproduced or fixed.

## Multipart and numbering limits

The Friends guard is an explicit denial for two verified external records, not a
general multipart detector. If a catalogue drops those TVDB IDs, or describes an
unknown split/combined edition, current SDK/host data cannot prove playable extent.
No general guarantee for such cases is claimed. SDK metadata and absolute-number
fields exist, but the inspected host adapter does not supply numbering provenance,
explicit multipart membership, segment boundaries or watched interval coverage.
Durable multipart aggregation remains deferred.

The canonical resolution cache is identity-only, process-local, bounded to 256
entries for two minutes, and scoped to credentials/media. It is not an event
ledger. Minute-based history deduplication is not exactly-once processing. Delayed
and duplicate playback events retain their original valid percentage; no durable
ordering/replay mechanism was added. Host integration must resolve that concern.

## Regression coverage and validation

All requests in tests use synthetic credentials and local HTTP mocks. No live
Trakt account write, login, token refresh or settings change was performed.

- Peppa Pig: headerless unique lookup, verified membership, canonical ID 483799,
  start and stop; conflicting IDs, wrong show, ambiguous/scoped mismatch and
  partial pagination still block writes.
- Kardashians: empty TVDB lookup then TMDB lookup, canonical ID 14505835,
  verified membership, start/stop and unsafe variants. The canonical ID is
  user-supplied; the test is not a fresh live-catalogue verification. Shared
  lifecycle tests also retain explicitly synthetic IDs.
- Friends: both split-part IDs reject start/pause/stop/watched export, including
  supplied/cached canonical identity, with zero HTTP requests. A separate resolver
  fixture verifies the exact TVDB search -> show lookup -> show 1657 S08E24 404
  path, with zero writes.
- History: canonical-only outgoing JSON, verified show membership, conflicts,
  ambiguity, scoped 404, transient errors, absent show, existing canonical play,
  missing remote canonical ID, repeat delivery, movie/episode batching, and a
  mixed movie/rejected Friends batch with repeated event ID.
- Cops: existing wrong-returned-identity, wrong-show, conflicting-ID, ambiguity,
  cache invalidation and no-compensating-write regressions remain. The original
  production cause remains unexplained.
- OAuth: secret present/absent, exact field presence, device code, poll, refresh,
  returned rotated credentials and unchanged input credentials. Existing denial,
  expired-code, invalid-grant, rotation and logging-privacy tests remain.
- Progress: zero/negative duration, negative/past-end position, NaN/infinity in
  each field, invalid completion, and 0/1/79.999/80/80.001/100 percentages across
  valid start/pause/stop and redelivery construction. These do not test Trakt's
  live threshold or establish duplicate-stop idempotency.

Final local checks use Go 1.26.4, GOWORK=off,
GOPATH=/private/tmp/trakt-gopath and GOCACHE=/private/tmp/trakt-gocache:

| Check | Result |
| --- | --- |
| go test -count=1 ./... | PASS |
| go test -race -count=1 ./... | PASS; no races reported |
| go vet ./... | PASS |
| go build ./... | PASS |
| GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./... | PASS; compile check, no installation artifact |
| go run . manifest | PASS; isolated identity/capability retained |
| gofmt -l . | PASS; no output |
| git diff --check | PASS; no output |

Mock HTTP tests are plugin integration tests, not database-backed host tests.
Host acknowledgements/retry behavior is established by source inspection. Live
secretless authorization and refresh remain unverified. Current authentication
documentation supports secret deprecation but does not replace that verification:
https://developer.trakt.tv/docs/authentication-oauth

Friends external-record evidence:
https://thetvdb.com/series/friends/episodes/304014
https://thetvdb.com/series/friends/episodes/304015

Community source used for selective OAuth comparison:
https://github.com/kyle95wm/silo-plugin-watchprovider-trakt/commit/ebb6b8c588da96314028dc39877f0f63bcd52d78

## Packaging decision

NOT READY. No test.6 version bump, installation ZIP, release binary or release
checksums were produced. Existing rollback/release packages were not overwritten.
A separate diagnostic-only package could be considered after review if it keeps
the currently deployed write behavior and includes only independently approved
observability changes. This source candidate includes behavior changes and must
not be relabelled as diagnostic-only.

No commit, push, branch change, deployment, Silo restart, Docker Compose change,
database change, configuration change or production-plugin change occurred.

## Exact files changed in this task

- `README.md`
- `main_test.go`
- `manifest.json`
- `provider/device_auth.go`
- `provider/history.go`
- `provider/history_test.go`
- `provider/lists_test.go`
- `provider/playback_identity_test.go`
- `provider/provider.go`
- `provider/provider_test.go`
- `provider/scrobble.go`
- `provider/scrobble_identification_test.go`
- `provider/scrobble_kardashians_regression_test.go`
- `provider/scrobble_peppa_regression_test.go`
- `provider/scrobble_resolution.go`
- `provider/scrobble_validation_test.go`
- `provider/playback_validation.go`
- `provider/phase1_safety_test.go`
- `PHASE1-REVIEW.md`

Existing modifications in other files were preserved. Pre-existing untracked
files edited here (resolver and named regressions) remain untracked.

## Git status before

```text
 M main.go
 M main_test.go
 M manifest.json
 M provider/client.go
 M provider/helpers_test.go
 M provider/playback_identity_test.go
 M provider/provider.go
 M provider/scrobble.go
 M provider/scrobble_cache.go
 M provider/scrobble_diagnostics_test.go
 M provider/scrobble_identification_test.go
 M provider/scrobble_response_test.go
 M provider/scrobble_safety_review_test.go
 M provider/scrobble_validation_test.go
?? DIAGNOSTICS.md
?? SCROBBLE-TEST3.md
?? provider/playback_diagnostics.go
?? provider/playback_diagnostics_test.go
?? provider/scrobble_canonical_test.go
?? provider/scrobble_kardashians_regression_test.go
?? provider/scrobble_peppa_regression_test.go
?? provider/scrobble_resolution.go
```

## Git status after

```text
 M README.md
 M main.go
 M main_test.go
 M manifest.json
 M provider/client.go
 M provider/device_auth.go
 M provider/helpers_test.go
 M provider/history.go
 M provider/history_test.go
 M provider/lists_test.go
 M provider/playback_identity_test.go
 M provider/provider.go
 M provider/provider_test.go
 M provider/scrobble.go
 M provider/scrobble_cache.go
 M provider/scrobble_diagnostics_test.go
 M provider/scrobble_identification_test.go
 M provider/scrobble_response_test.go
 M provider/scrobble_safety_review_test.go
 M provider/scrobble_validation_test.go
?? DIAGNOSTICS.md
?? PHASE1-REVIEW.md
?? SCROBBLE-TEST3.md
?? provider/phase1_safety_test.go
?? provider/playback_diagnostics.go
?? provider/playback_diagnostics_test.go
?? provider/playback_validation.go
?? provider/scrobble_canonical_test.go
?? provider/scrobble_kardashians_regression_test.go
?? provider/scrobble_peppa_regression_test.go
?? provider/scrobble_resolution.go
```

## File purposes

| Files | Purpose |
| --- | --- |
| provider/history.go | Canonical episode/show preflight, canonical reconciliation keys, missing-remote-ID safety and positive-only episode serialization |
| provider/scrobble.go | Playback/extent validation and clearer wrong-show/scoped-404 faults |
| provider/scrobble_resolution.go | Shared supported-show identity check and mapping/ambiguity diagnostics |
| provider/playback_validation.go | New progress validator, deny-only Friends guard and fixed-reason history diagnostics |
| provider/provider.go; provider/device_auth.go | Optional-secret validation and OAuth request construction |
| manifest.json; README.md | Optional-secret setup compatibility and source-candidate readiness notice |
| main_test.go; provider/provider_test.go | Optional-secret configuration assertions |
| provider/history_test.go; provider/playback_identity_test.go | Mock preflight routes and canonical history payload expectations |
| provider/lists_test.go; provider/scrobble_identification_test.go; provider/scrobble_validation_test.go | Supply valid durations so existing identity/response tests retain their original purpose |
| provider/scrobble_peppa_regression_test.go; provider/scrobble_kardashians_regression_test.go | Validated start/stop and user-supplied Kardashians canonical episode ID |
| provider/phase1_safety_test.go | New request-level history, Friends, playback, OAuth and diagnostic privacy regressions |
| PHASE1-REVIEW.md | Scope, limitations, host blockers, verification and before/after Git status |

Before: 14 modified tracked files and 8 untracked files. After: 20 modified
tracked files and 11 untracked files. Branch and HEAD remained unchanged.
