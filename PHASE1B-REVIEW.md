# Phase 1B review — NOT READY

Local implementation and mocked validation are complete. Restart recovery can
still duplicate watched entries. Do not install this candidate. No version bump,
installation package, deployment, live Trakt write, credential change, commit or
push was performed. The manifest remains `0.2.0-test.5`, plugin
`silo.watchprovider.trakt.test`, capability `trakt-test`.

## History response accounting

`provider/history.go:55` retains canonical episode resolution, show-membership
verification and the existing Friends extent guard. `addNewPlays` at line 113
now sends one logical viewing per `/sync/history` POST. Movie identification and
unwatched removal semantics remain unchanged.

`provider/write_responses.go:16` reads the complete bounded response, rejecting
truncation, duplicate JSON keys, trailing data and excessive nesting. Both
history and scrobble writes use it through `provider/client.go:132`.

`historyWriteResponse.outcome` at line 86 requires `added`, `updated` and
`not_found`, including both movie and episode integer counts. Only one added
play of the submitted media type, zero updated counts and no rejected items
establish APPLIED. A single exact, nonconflicting not_found echo establishes
REJECTED. If an echo supplies watched_at, it must match the submitted second.
Missing, null, contradictory, fractional, negative, unknown or unrelated outcomes
remain unconfirmed. Updated state or an existing watched flag never proves that
a new rewatch was recorded. HTTP 200/201 alone is insufficient; other success
statuses also remain unconfirmed.

Confirmed rejection remains cached as rejection; confirmed acceptance becomes
NO_CHANGE on redelivery of that same logical viewing. Earlier known items survive
a later failure in process memory. The current host adapter discards per-item
results on a response-level TEMPORARY fault, so it cannot persist that known
prefix immediately. A later delivery can reuse receipts while this process lives.

The response contract was checked against Trakt's public
[history response schema](https://github.com/trakt/trakt-api/blob/master/projects/api/src/contracts/sync/schema/response/historyResponseSchema.ts)
and [bulk media schema](https://github.com/trakt/trakt-api/blob/master/projects/api/src/contracts/_internal/request/bulkMediaRequestSchema.ts).
No authenticated live compatibility test was performed. Legacy/incomplete
responses now remain pending rather than receiving an optimistic acknowledgement.

## Scrobble response validation

`provider/scrobble.go:18` and `scrobbleResponse.validate` in
`provider/write_responses.go:149` validate action, canonical episode/movie
identity, optional show membership, finite returned progress and remote history
ID. Unexpected media objects also invalidate the response. Returned progress
must agree with submitted progress within 0.01 percentage point; this strict
compatibility policy is mocked, not verified against a live account.

Start must return `start`; pause must return `pause`. These confirm playback
updates, not watched completion. A stop returning `scrobble` requires progress
at least 80 and a positive integer history ID. The receipt associates that ID
with the logical viewing in memory. A completed stop returning `pause` remains
unconfirmed. An incomplete stop returning `pause` confirms progress only and
releases its reservation so the same viewing can resume and later complete.
Malformed/missing completion IDs, identity mismatch and invalid response progress
never produce APPLIED. No follow-up or compensating write is made.

Trakt describes completion and pause behavior in its public
[scrobble contract](https://github.com/trakt/trakt-api/blob/master/projects/api/src/contracts/scrobble/index.ts).
A 409 identifies a recent play of the media, not the current Silo viewing. It is
held, not acknowledged as an already delivered rewatch. A genuine quick rewatch
rejected this way needs future coordinated recovery; no automatic history
compensation was introduced.

## Rewatches, retries and connection boundaries

`provider/viewing_receipts.go` implements a bounded, mutex-protected process-local
receipt table. It is not a durable reconciliation ledger. The primary identity
is Silo WatchHistoryId, shared across history export and live stop, scoped by a
hash of endpoint, app client ID and access token. Media IDs are only a consistency
fingerprint. No date, minute, hour, watched status, historical play or title is
used to merge genuine viewings. The old minute-based matching and export-side
history scan were removed, including `playMatchKey` in `provider/keys.go`.

Distinct history IDs produce distinct requests even at identical timestamps.
Different credentials remain independent. Repeated delivery, a resumed viewing
with the same history ID, concurrent requests and the two watched-write paths
share one receipt. Potentially completing stops (Completed or >=80% progress)
and history exports require WatchHistoryId before dispatch. Missing identity is
held without a write; the plugin does not guess whether a new session is a
resume or rewatch. If the host assigns distinct history IDs to an interrupted
viewing, the plugin cannot discover that relationship safely.

Before dispatch a reservation is recorded. Uncertain transport, 5xx, malformed
success or unexpected completion is held with response-level TEMPORARY and blocks
another watched write for that viewing in this process. Known refusal or failure
before dispatch releases the reservation. Existing short-429 retries remain;
no transport/5xx replay was added. Start/pause progress updates have no completion
receipt and can be redelivered. Diagnostics distinguish these from watched writes.

The table holds at most 1,024 viewings globally, with no eviction. At capacity
new watched writes are held before dispatch. This prevents eviction from silently
reopening an uncertain operation, but eventually blocks legitimate exports. It
is an investigation safeguard, not a long-running production design. Only hashes,
status/fault and numeric remote history IDs are retained; keys are never logged.
Opt-in structured playback diagnostics retain their existing behavior.

## Host and SDK findings: unresolved blockers

Source inspected: cached Silo checkout `/private/tmp/silo-c78d233`, revision
`c78d233918ec7297d519fb2702f5473f5109eb9d`, SDK v0.21.0. These findings are
source-confirmed for that checkout; the running server was not inspected or changed.

- `internal/watchsync/plugin_provider.go:1191` sends history ID as EventID and
  WatchHistoryId; line 1206 sends session, history ID, Completed and progress for
  scrobbles. Playback handler `internal/api/handlers/playback.go:1093` supplies
  the stopped history ID. The SDK authenticated context has no stable connection
  ID, and apply results have no remote-history receipt or pending-reconciliation
  field.
- `plugin_provider.go:487` returns a response-level fault before consuming item
  results. Lines 506–515 translate APPLIED/NO_CHANGE to sent, REJECTED to not_found,
  and RETRY to failed. `internal/watchsync/service.go:1702` commits known outcomes,
  then leaves unmentioned items pending on a retryable connection error (1758).
- `internal/watchsync/repository.go:1310` preserves terminal statuses and exhausted
  attempts; line 1328 selects pending/failed entries with fewer than five attempts;
  line 1427 increments attempts. Using per-item RETRY for uncertain delivery would
  eventually exhaust retries without resolving whether the play was recorded.
  The response-level hold avoids that loss but cannot persist uncertainty.
- `service.go:2202` creates fallback history for a completed stop. Lines 2370–2421
  send the stop, close it on success and satisfy fallback history when Completed.
  Lines 2423 onward sweep open sessions after restart; line 2493 reconstructs an
  event with a new recovery time. Disabling export_watched alone does not disable
  open-stop recovery. A lost stop response can therefore trigger both recovery
  paths without a durable receipt.

**Unresolved duplicate paths:** process restart, another replica, credential
rotation or host retry after acknowledgement persistence fails can lose/bypass
the receipt and repeat an accepted `/scrobble/stop` or `/sync/history` operation.
The restart test deliberately demonstrates another POST in a fresh Server.
Token-based scoping is provisional: refresh changes the namespace; connections
sharing credentials cannot be formally isolated if their local IDs collide. The
SDK guarantees insufficient stable connection identity for a complete solution.

A prior history row, matching media/time or watched flag cannot distinguish an
unrelated rewatch from this uncertain operation. Trakt history IDs can identify a
known accepted stop, but a lost response loses that ID; history-add counts return
no per-viewing receipt. Exactly-once cannot be promised without remote idempotency
or reliable attribution, plus durable coordination. A durable outbox alone cannot
resolve the send/response crash window.

Future work needs a stable connection/viewing key, persistent pending/uncertain
outcomes, remote receipts, one coordinator for both write paths and host support
to defer reconciliation without falsely succeeding or exhausting five attempts.
Read-only reconciliation may supply evidence, but ambiguous outcomes must remain
pending for explicit resolution. No durable ledger was implemented in this phase.

## Validation

All tests use mocked Trakt responses. No live Trakt write or account lookup was
needed. Final source validation passed:

- `go test -count=1 ./...`: root 0.197s, provider 3.485s; unit and mocked integration tests.
- `go test -race -count=1 ./...`: root 1.455s, provider 4.704s.
- `go vet ./...`: pass.
- `go build ./...`: native compile pass.
- `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build`: pass; disposable compile output
  `/private/tmp/trakt-phase1b-linux-amd64`, not an installation/release artifact.
- `go run . manifest`: pass; isolated ID/capability/version preserved.
- `gofmt -l .`: empty. `git diff --check`: pass.

Commands used `GOWORK=off`, `/private/tmp/go/bin/go`, and isolated pre-existing
GOPATH/GOCACHE. One focused mocked test needed loopback permission outside the
sandbox. A newly added history-status fixture initially lacked OccurredAt; that
test fixture was corrected and the complete suite rerun successfully.

`provider/phase1b_test.go` asserts outgoing requests and event outcomes for accepted,
rejected, malformed, missing and contradictory history responses; mixed outcomes;
known-prefix preservation; possible accepted-but-lost responses; concurrency and
capacity. Rewatch cases include other days, same day, same hour, one-second gaps,
identical timestamps, independent credentials, repeated events, resume and both
write-path orderings. Live tests cover all three actions, paused completion,
remote ID validation, progress, HTTP statuses and mixed media. The restart test
records the remaining unsafe behavior rather than claiming restart deduplication.

Existing Peppa Pig (483799), Kardashians (14505835), Friends and Cops suites pass.
Friends split parts remain denied before writes even with a supplied canonical
ID; no E24→E23 or extent inference was added. Wrong-show, conflict, ambiguous and
returned-identity mismatch coverage remains. Rejected identity tests assert zero
unsafe writes. The original Cops incident remains unexplained.

## Files changed in this phase

Pre-existing Phase 1 changes were retained. Phase 1B changes are:

- `provider/history.go`, `keys.go`: one-play accounting; remove time-window suppression.
- `provider/scrobble.go`, `scrobble_diagnostics.go`: validate playback versus completion;
  hold unknown outcomes; report fixed, credential-free reasons.
- `provider/client.go`, `provider.go`: strict write-response parsing, dispatch marker,
  shared receipt state.
- New `provider/write_responses.go`, `viewing_receipts.go`: acceptance validation and
  bounded process-local replay protection.
- New `provider/phase1b_test.go`: focused acceptance, rewatch, retry and limitation tests.
- `provider/client_test.go`, `helpers_test.go`, `history_test.go`, `keys_test.go`,
  `lists_test.go`, `playback_identity_test.go`, `playback_diagnostics_test.go`,
  `phase1_safety_test.go`, `scrobble_canonical_test.go`, `scrobble_diagnostics_test.go`,
  `scrobble_identification_test.go`, `scrobble_kardashians_regression_test.go`,
  `scrobble_peppa_regression_test.go`, `scrobble_response_test.go`,
  `scrobble_safety_review_test.go`, `scrobble_validation_test.go`: complete realistic
  successful response fixtures; preserve adversarial identity tests; replace old
  HTTP-only/minute-dedup expectations with verified event outcomes and request counts.
- `README.md`, `PHASE1-REVIEW.md`, new `PHASE1B-REVIEW.md`: current policy and blockers.

No new community-fork feature was copied in Phase 1B. Phase 1 optional-secret work
and all other existing edits remain in place. Manifest/main/auth files were not
changed by this phase. No rollback package was touched.

## Decision

**NOT READY.** Confirmed response accounting and process-local safeguards improve
safety and preserve distinct rewatches, but they do not solve durable recovery.
Neither full history synchronization nor completed-stop recovery should be
advertised as reliably duplicate-safe with the current contracts. Keep this as
local, unversioned review work. Await review before any packaging or live testing.

## Working-tree status before and after

Before Phase 1B (existing work):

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

After Phase 1B:

```text
 M README.md
 M main.go
 M main_test.go
 M manifest.json
 M provider/client.go
 M provider/client_test.go
 M provider/device_auth.go
 M provider/helpers_test.go
 M provider/history.go
 M provider/history_test.go
 M provider/keys.go
 M provider/keys_test.go
 M provider/lists_test.go
 M provider/playback_identity_test.go
 M provider/provider.go
 M provider/provider_test.go
 M provider/scrobble.go
 M provider/scrobble_cache.go
 M provider/scrobble_diagnostics.go
 M provider/scrobble_diagnostics_test.go
 M provider/scrobble_identification_test.go
 M provider/scrobble_response_test.go
 M provider/scrobble_safety_review_test.go
 M provider/scrobble_validation_test.go
?? DIAGNOSTICS.md
?? PHASE1-REVIEW.md
?? PHASE1B-REVIEW.md
?? SCROBBLE-TEST3.md
?? provider/phase1_safety_test.go
?? provider/phase1b_test.go
?? provider/playback_diagnostics.go
?? provider/playback_diagnostics_test.go
?? provider/playback_validation.go
?? provider/scrobble_canonical_test.go
?? provider/scrobble_kardashians_regression_test.go
?? provider/scrobble_peppa_regression_test.go
?? provider/scrobble_resolution.go
?? provider/viewing_receipts.go
?? provider/write_responses.go
```
