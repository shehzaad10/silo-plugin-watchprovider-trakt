# Minimal test.6 candidate review

Decision: **NOT READY for dependable everyday release.** Normal playback and
identity safeguards pass local mocked validation. The current process-local
receipt implementation now allows conservative terminal-receipt eviction, but
late replay and recovery limits remain. See the receipt-cache follow-up below.
This is a reviewed candidate scope, not a versioned release or package.

## Work performed in the initial readiness review

Reviewed the existing Phase 1/1B modifications and preserved them. Added only
`provider/scrobble_lifecycle_test.go`, which checks movies and canonical episodes
through start, pause, resume-as-start and stop, then a second genuine viewing.
It asserts outgoing endpoints, identity, progress and event outcomes. Repeated
completed stops must reuse their receipt without an extra request.

No runtime source, configuration, manifest or version changed in that review.
This report was the other new file. No durable reconciliation, persistence,
host/SDK change, feature development, package, commit, push or deployment occurred.

## Proposed test.6 scope and files

| Classification | Files | Reason |
| --- | --- | --- |
| Essential identity protection | `provider/scrobble.go`, `provider/scrobble_resolution.go` | Resolve canonical episodes, verify show membership when supplied, reject conflicts/ambiguity, and validate returned identity |
| Essential playback protection | `provider/playback_validation.go`, `provider/write_responses.go`, `provider/client.go` | Reject invalid progress and unverified multipart extent; validate complete responses, action, identity, progress and completion history ID |
| Essential export/rewatch protection | `provider/history.go`, `provider/keys.go` | Share canonical preflight; one play per history POST; inspect acceptance/not_found; remove minute-based suppression of distinct rewatches |
| Existing provisional retry protection | `provider/viewing_receipts.go`, receipt integration in `provider/provider.go` | Prevent duplicate stop/history writes for the same viewing in one process; retain current safety behavior during review, but do not describe it as restart-safe or suitable for unlimited operation |
| Preserve existing diagnostics/configuration compatibility | `main.go`, `manifest.json`, `provider/provider.go`, `provider/playback_diagnostics.go`, `provider/scrobble_diagnostics.go`, `provider/scrobble_cache.go` | Keep isolated plugin identity, current opt-in diagnostics, fixed safe diagnostic reasons and bounded identity cache; no new diagnostic feature is needed |
| Preserve existing authentication compatibility | `provider/provider.go`, `provider/device_auth.go`, existing optional-secret manifest entries | Existing configurations with secrets continue working; absent secrets are omitted. This is not part of media matching and needs no further expansion |
| Documentation | `README.md`, `DIAGNOSTICS.md`, `PHASE1-REVIEW.md`, `PHASE1B-REVIEW.md`, `TEST6-READINESS.md` | Explain behavior and limitations; historical reviews remain historical |

Retain the accompanying tests: `main_test.go` and provider tests in
`client_test.go`, `helpers_test.go`, `history_test.go`, `keys_test.go`,
`lists_test.go`, `provider_test.go`, `playback_identity_test.go`,
`playback_diagnostics_test.go`, `phase1_safety_test.go`, `phase1b_test.go`,
`scrobble_canonical_test.go`, `scrobble_diagnostics_test.go`,
`scrobble_identification_test.go`, `scrobble_kardashians_regression_test.go`,
`scrobble_lifecycle_test.go`, `scrobble_peppa_regression_test.go`,
`scrobble_response_test.go`, `scrobble_safety_review_test.go` and
`scrobble_validation_test.go`.

Do not strip shared response/export safeguards merely to reduce file count:
the two watched-write paths share the same identity and rewatch requirements.
No multipart mapping, periodic progress timer, title fallback or alternative
provider framework belongs in this candidate. Version/checksum/package changes
remain deferred until separately approved.

## Preserved functionality and regression results

- Start/pause/resume/stop: pass for movies and canonical episodes; real outgoing
  progress is 0, 40, 40 and 90 in the new lifecycle test. Resume uses start.
- Peppa Pig S01E29: headerless unique lookup, canonical episode 483799 and
  validated start/stop pass.
- Kardashians S08E01: empty TVDB search followed by TMDB lookup, verified
  membership, canonical episode 14505835 and start/stop pass.
- Wrong-show, conflicting IDs, ambiguity and unexpected returned identity:
  rejection/hold tests pass with no unsafe identity follow-up writes. The
  original Cops incident remains unexplained.
- Friends S08E23/E24: TVDB 304014/304015 deny start/pause/stop/history export,
  including supplied/cached canonical identity; zero HTTP requests. The separate
  show 1657 S08E24 404 resolver test passes without a write. No automatic mapping.
- Genuine rewatches: separate IDs on different days, within one day/hour,
  one second apart and at identical timestamps remain separate. Resume reuses a
  logical viewing only when the host supplies the same history ID.
- History: accepted/not_found, malformed/missing/contradictory responses, mixed
  outcomes, stop/export receipt sharing and uncertain delivery tests pass.
- Imports of watched state, progress, favorites, watchlists, ratings and dropped
  shows remain enabled; their existing mocked tests pass. Unwatched/list/rating/
  dropped exports remain enabled and pass their existing mocked tests.

## Validation

All HTTP interactions in tests use mocks and synthetic credentials. No live
Trakt request was needed. Commands used Go 1.26.4, `GOWORK=off`,
`GOPATH=/private/tmp/trakt-gopath`, `GOCACHE=/private/tmp/trakt-gocache` and
`/private/tmp/go/bin/go`.

| Check | Final result |
| --- | --- |
| `go test -count=1 ./...` | PASS; root 0.184s, provider 3.349s; includes mocked integrations |
| `go test -race -count=1 ./...` | PASS; root 1.245s, provider 4.759s |
| `go vet ./...` | PASS |
| `go build ./...` | PASS; native build validation |
| `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...` | PASS; compile validation, no installation artifact |
| `go run . manifest` | PASS; isolated ID/capability, version remains 0.2.0-test.5 |
| `gofmt -l .` | Empty |
| `git diff --check` | PASS |

The new movie lifecycle assertion initially assumed empty ID fields were omitted;
the existing movie serializer includes them. The assertion was corrected to
validate the supplied movie ID without changing serialization. Full unit/race/vet
checks then passed. Native/Linux builds cover the unchanged runtime source.

## Remaining release limitations

1. The global receipt table remains bounded to 1,024 entries. The cache follow-up
   permits pressure-only eviction of terminal receipts idle for at least 24 hours.
   All in-flight/uncertain operations remain pinned. If every entry is pinned or
   recent, new watched writes still defer. Replaying an evicted completion can
   create a duplicate; the retention interval is not a guaranteed retry horizon.
2. Restart, credential rotation or another process can lose/bypass receipts and
   repeat an accepted stop or history write. The restart test intentionally
   characterizes that risk rather than claiming to solve it.
3. Trakt 409 does not identify the current logical viewing. It remains held,
   without a compensating write; a genuine rapid rewatch may therefore remain
   unrecorded. Separate-rewatch tests establish plugin behavior under accepted
   mocked responses, not acceptance by the live Trakt service.
4. Watched export stays enabled. Complete one-item acceptance is checked, but an
   uncertain response holds the operation in this process. A response-level
   fault prevents the current host adapter from committing known earlier items
   in that batch; receipts preserve those outcomes only while the process lives.
   This can defer unrelated exports. Missing stable history identity also holds
   before dispatch. None of these holds should be described as successful sync.
5. Progress reporting is event-driven; there is no periodic progress timer.
   Completion uses Trakt's threshold plus validated returned action, not a claim
   that the local position reached exactly 100%. Returned progress tolerance
   (0.01 percentage point) and response compatibility remain mocked, not live-tested.
6. Friends' guard recognizes the two known TVDB records; it is not a general
   detector for every split edition or metadata record missing those IDs.

All existing imports/exports and safeguards were preserved. The initial readiness
review started with 24 modified tracked files and 15 untracked files and added
two untracked files: this report and the lifecycle test. Branch remains
`test/isolated-trakt-plugin`; installed test.5 and production were untouched.

Recommendation: review this minimal scope and its explicit limitations before
authorizing a version bump or package. Passing mocked normal paths does not make
the current candidate dependable for unattended everyday history export.

## Receipt-cache follow-up

One focused runtime change replaces the lifetime ceiling with bounded,
pressure-only eviction. `provider/viewing_receipts.go` records terminal receipt
access time, refreshes it when the same viewing is acknowledged again, and at
capacity removes the least recently used eligible terminal receipt. A bounded
scan of at most 1,024 entries runs under the existing mutex; no new index, worker,
storage, dependency or configuration is introduced.

Only APPLIED, NO_CHANGE and REJECTED receipts idle for at least 24 hours qualify.
The interval begins at confirmation or the most recent reuse, not the original
play's timestamp. It is a conservative local policy choice, not an API or SDK
guarantee. Entries are not removed merely because they are old: eviction happens
only to admit a new viewing at capacity. In-flight and uncertain outcomes share
status zero and never qualify; other nonterminal states also stay pinned.

If no eligible receipt exists, the plugin returns a temporary capacity fault
before dispatch. More than 1,024 rapid viewings can therefore still defer until
terminal entries have been idle long enough. A full cache of unresolved operations
continues to block new watched writes indefinitely. This deliberately preserves
uncertain outcomes rather than turning capacity pressure into blind retries.

The existing viewing key and media fingerprint are unchanged. Distinct viewing
IDs remain distinct plays, including identical timestamps and close rewatches.
Repeated stops and stop/history redelivery reuse available confirmed receipts.
Canonical identity, progress/actions, response validation, Friends protection,
authentication, imports and exports were not changed.

**Late replay remains unsafe:** once a confirmed receipt is evicted, the cache
cannot distinguish its old event from an unseen viewing. A late stop or history
export can produce another POST and another Trakt play. Tests explicitly reproduce
that limitation. Keep the minimum idle retention and defer rather than evict
recent or unresolved entries; do not shorten retention or flush state to force
through an uncertain operation, and do not bulk-replay previously submitted
history on the assumption that this cache guarantees deduplication. Restart,
token rotation, replicas and 409 handling retain their previously documented
limitations. No persistent solution is included in this change.

Exact files changed in the follow-up:

- `provider/viewing_receipts.go`: idle timestamps, terminal-only LRU selection
  under pressure and a clearer pre-dispatch capacity fault.
- New `provider/viewing_receipts_test.go`: retention boundary and replay refresh,
  all terminal states, pinned nonterminal states, full-cache deferral, uncertain
  stop protection during eviction pressure, and 2,056 sequential viewings through
  each of live stop and history export. Every retained replay produces no extra
  POST; replay after eviction intentionally demonstrates another POST. Simulated
  local time advances for eligibility; no sleeps or live Trakt requests are used.
- `TEST6-READINESS.md`: current policy, validation and remaining limitations.

Follow-up validation passed with the same isolated Go environment:

| Check | Result |
| --- | --- |
| `go test -count=1 ./...` | PASS; root 0.229s, provider 3.630s |
| `go test -race -count=1 ./...` | PASS; root 1.201s, provider 6.979s |
| `go vet ./...` | PASS |
| Native and Linux AMD64 `go build ./...` | PASS; compile validation only |
| `gofmt -l .` | Empty |
| `git diff --check` | PASS |

The complete suite includes the existing lifecycle, close-rewatch, Peppa Pig,
Kardashians, Friends zero-write, Cops, response-accounting, concurrency and restart
limitation regressions. No version bump, package, commit, push, deployment or live
Trakt write occurred. Installed test.5, production and Silo remain untouched.
