# Duplicate-history follow-up — Trakt Watch Provider 0.3.0

> Historical report for earlier 0.3.0 review packages. Its lifetime-cache policy
> and release decision are superseded by [LIGHTWEIGHT-REVIEW.md](LIGHTWEIGHT-REVIEW.md).


## Production decision

**The production blocker remains.** Normal plugin-managed OAuth rotation and
delayed replay within the same process now preserve replay evidence. A process
restart, another process, or lost credential metadata can still bypass it.
No extra Trakt history writes, relaxed identity checks or account changes were
introduced. The visible name is Trakt Watch Provider; plugin ID
`silo.watchprovider.trakt.test`, capability `trakt-test` and version `0.3.0` stay.

## Which version introduced each risk?

All three risks existed in Test 7. None originated in the initial 0.3.0 review
changes. The preserved initial 0.3.0 source archive contains exactly the Test 7
baseline hashes for provider/viewing_receipts.go, provider/provider.go and
provider/history.go. Before the initial review changes, the full working source
also reproduced the preserved Test 7 executable byte-for-byte. Both versions
used token-scoped, process-local receipts with terminal eviction after 24 idle
hours under capacity pressure. The initial 0.3.0 completion/diagnostic fixes did
not change those mechanisms.

Evidence remains in dist/release-research/test7-source-hashes.json and
dist/trakt-0.3.0-review/trakt-0.3.0-source.tar.gz. The preserved Test 7 ZIP is
unchanged, SHA-256
`753a13d7225e1f726f85d221711b4ded8441a40ce4221eaab444ff58e86210aa`.
This compares local artifacts; the running installation was not inspected.

## Exact failure sequences

### Process restart — still unresolved

1. A completed stop or separate watched export reaches Trakt and records a play.
2. The plugin may receive confirmation and remember it, or acceptance may be
   uncertain because a response is lost. Host acknowledgement/persistence may
   also fail after Trakt accepts the write.
3. The process exits. Its receipt map disappears, including known and unknown
   outcomes. A stable namespace by itself contains no delivered-event ledger.
4. If the host still considers that viewing pending, recovery/redelivery reaches
   a new process. The map has no record of the viewing and dispatch can occur.
5. Trakt can accept another scrobble once its recent-item duplicate protection
   no longer applies. Separate history writes are not a safe fallback either.

A restart **does not automatically duplicate every viewing**. Host redelivery
and remote acceptance of a repeated request are necessary. A viewing whose host
result was durably consumed normally is not resent merely because of restart.
The mocked tests show the adapter can dispatch twice, not that a live account
actually acquired duplicate rows.

Trakt documents a 409 response for a recent same-item scrobble, with watched_at
and expires_at. This is not a durable identifier for a Silo logical viewing.
The plugin continues holding that conflict rather than declaring delivery or
writing to history to compensate. [Scrobble contract](https://github.com/trakt/trakt-api/blob/master/projects/api/src/contracts/scrobble/index.ts)

### OAuth rotation — fixed for normal plugin-managed refresh in one process

Previously, viewingKey hashed endpoint, client ID, **access token**, identity
domain and logical viewing ID. After a successful or uncertain completion under
token A, refresh produced token B. The same viewing then had a different key;
the original confirmed receipt or uncertainty hold was bypassed. This could
affect both a repeated stop and a later export of the same viewing.

The updated adapter computes a stable scope from the initial token and returns
it on refresh in the existing host-encrypted credential attribute
`trakt_viewing_scope_v1`. authenticatedClient reads that scope, and viewingKey
uses endpoint, app client ID, scope and logical viewing identity. Refresh keeps
it through later rotations and preserves other opaque credential attributes.
Initial connections without the attribute continue using their token-derived
scope until refresh carries it forward; no reconnect is required.

The value is a digest, not the old token, account name or a delivery ledger.
The plugin retains no credentials on disk and does not log the attribute. It is
transported as transient RPC data and persisted through Silo's existing complete
credential replacement contract. No SDK field, database schema or live
credential was modified. Malformed scope values fail before dispatch rather
than silently selecting a new receipt namespace. Missing old access tokens use
the new token's scope, avoiding a shared hash-of-empty-token namespace.

This guarantee depends on the host retaining the returned opaque attribute.
A reconnect, external token replacement, older plugin refresh that drops the
attribute, or a new process can still lose continuity or receipt evidence.
Different accounts with different initial credentials stay isolated; endpoint
and app client ID remain part of the key. Credential rotation still resets
token-keyed pacing and identity caches; that is not a viewing receipt reset.

The pinned SDK v0.21.0 already provides secret_attributes and requires returned
credentials to replace the whole bundle; the inspected host adapter preserves
the map. Tests simulate that round trip, not a running-server migration.
[SDK contract](https://github.com/Silo-Server/silo-plugin-sdk/blob/v0.21.0/proto/silo/plugin/v1/watch_sync_provider.proto),
[inspected host adapter](https://github.com/Silo-Server/silo-server/blob/365e3d436fc2fac8e8b3f4f6d42111ff1baeb48b/internal/watchsync/plugin_provider.go)

### Delayed playback replay — fixed while the process retains the same scope

Previously a confirmed receipt could be evicted once idle for 24 hours and the
1,024-entry store needed space. An old completed-stop replay with the same
identity then appeared new and could dispatch again. Age alone did not cause
eviction; elapsed idle time **and capacity pressure** were required. A replay
before eviction reused its receipt even in Test 7.

The updated store never evicts confirmed, rejected, in-flight or uncertain
outcomes. An existing receipt still yields NO_CHANGE, its recorded rejection,
or an uncertainty hold. A different session/event delivery carrying the same
watch-history identity uses that same receipt. Distinct local viewings keep
distinct IDs and are not merged by title, watched status or timestamp.

At 1,024 retained entries across all accounts in the plugin process, **new
viewing writes defer without dispatch**. There
is no TTL, automatic reset or cleanup that trades old evidence for another
write. This is a deliberate availability cost, not a sustainable production
solution. A large backfill can reach the limit quickly; new watched exports and
stop reservations can then remain blocked. Existing receipts remain usable;
start/pause and unrelated list operations do not consume these receipt slots.
Incomplete stops can still release a reservation after a validated pause, since
that establishes no watched completion. Explicit upstream refusal before a
viewing is recorded can also release its reservation, as before.

Restart or scope loss still removes/bypasses this protection. A replay presented
with a different logical viewing identity cannot reliably be distinguished from
a genuine rewatch; the adapter does not guess from media/time similarity.

## Why not add a durable plugin file or compensate remotely?

The current adapter has no configured, guaranteed persistent and shared journal
location. Saving beside an executable would depend on deployment permissions,
replacement cleanup and replica topology. Even a local journal would need an
intent recorded before dispatch, crash recovery that holds ambiguous outcomes,
and coordination between processes. An after-response receipt file alone would
leave the remote-acceptance/crash window open. No such filesystem or deployment
assumption was introduced here.

A full guarantee needs durable coordinated delivery evidence and a safe policy
for ambiguous outcomes, or provider-supported idempotency tied to logical
viewings. Those facilities are not implemented by this adapter. This does not
claim that every conceivable plugin-only journal is impossible; it explains why
this review does not invent one or depend on new Silo/SDK behavior.

The safest supported plugin-only behavior is the implemented conservative hold:
retain evidence, block redispatch of uncertain outcomes, keep identity checks,
and defer at capacity. Do not restart, clear receipts, reconnect, bulk-replay or
send extra history to bypass a hold. Do not promote this build for unattended
production while restart recovery remains unresolved.

## Regression and packaging evidence

| Final check | Result |
| --- | --- |
| go test -count=1 ./... | PASS; root 0.191s, provider 3.695s |
| go test -race -count=1 ./... | PASS; root 1.217s, provider 5.849s |
| go vet ./... | PASS, no findings |
| gofmt -l . | PASS, empty output |
| git diff --check | PASS |
| Packaging helper tests | PASS, 2 tests |
| Comparison with initial 0.3.0 source | Episode resolution/cache, scrobble/history paths, multipart guard and write-response validation unchanged |

- Rotation matrix: movie/episode, stop/history, confirmed/uncertain outcomes,
  two successive refreshes and subsequent same-viewing history export: no extra
  viewing write. Tests use complete replacement credentials and synthetic tokens.
- In-flight stop plus concurrent refresh/replay: new credentials cannot bypass
  the pending receipt; later confirmation remains reusable.
- Separate account isolation, malformed scopes, opaque-attribute preservation
  and missing-old-token handling remain explicit.
- Capacity/delay tests retain all outcomes across years of simulated time; old
  replay sends no write, and new viewings defer rather than claim success.
- Restart tests intentionally still demonstrate a second possible write,
  including with a preserved stable scope. They characterize the unresolved
  blocker, not a passing exactly-once guarantee.
- Full movie/episode identity, ambiguity, show mismatch, canonical regressions,
  multipart guards and strict scrobble response tests remain enabled.

Final full/race/vet/format/package results accompany the updated package in
VALIDATION.md. Updated packages remain version 0.3.0 in
dist/trakt-0.3.0-review-updated; initial review packages and Test 7 are preserved.
No live authenticated request, deployment, installation, publication, commit,
push or change to Silo/SDK/other providers occurred.
