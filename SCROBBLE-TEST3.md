# Trakt Test 0.2.0-test.3

This local test build resolves a canonical Trakt episode ID before sending a
scrobble. The live Trakt mapping for The Kardashians S08E01 remains unverified.
Earlier unauthenticated GET attempts returned HTTP 403; they did not establish
whether episode TMDB 7818338 or TVDB 12016209 exists in Trakt.

## Episode resolution

Validate every supplied numeric episode and show ID. Search by episode Trakt
ID, TVDB ID, then TMDB ID, proceeding to the next namespace only when a mapping
is absent (HTTP 404 or a completely paginated empty result). Require a unique
result of type episode, a positive canonical Trakt ID, and an exact match for
the queried ID. Reject conflicting supplied IDs; do not fall back after a
conflict, ambiguity, incomplete evidence, authorization failure, rate limit,
malformed response, or upstream service/transport failure.

When show IDs are present, resolve the show and require all supplied show IDs
to match. GET the numbered episode under that verified show. Require explicit
matching numbers, a positive canonical episode ID, no conflicting supplied
episode IDs, and at least one matching supplied episode ID. The scoped and
direct candidates must have the same canonical Trakt ID. An absent TVDB field
can therefore be tolerated when TMDB matches and show membership is verified.

Use the direct candidate's explicit Trakt numbers for this corroboration when
provider numbering differs. Without explicit candidate numbers, use the input
numbers and still require the same canonical episode ID. Never silently switch
to another episode at the input numbers. With no episode IDs, preserve the
verified-show-plus-explicit-numbers path. Supplied episode IDs that do not match
cannot be bypassed through that path. Without show IDs, a unique direct lookup
must match every supplied episode ID. No title matching is used.

POST only episode.ids.trakt, preserving progress and application fields. Movie
and history serialization remain unchanged. Invalid non-finite progress is
rejected before lookup rather than reaching JSON serialization after lookup.

## Cache, delivery and diagnostics

Reuse the existing two-minute, 256-entry cache scoped to API endpoint,
application, credential and complete media metadata. Cache successful
corroborated identities only, copy cached maps, share concurrent resolutions,
and preserve each waiter's cancellation. Invalidate a completed resolution on
POST 404 or returned identity mismatch. Do not immediately replay the POST.

Existing short 429 retries, 409 acknowledgment, HTTP-success acknowledgment,
and transport-ambiguity diagnostics remain. There is no alternate-identity POST
loop, history write fallback, or new automatic scrobble retry. The existing
TEMPORARY result after uncertain delivery can still cause host recovery to
retry; this local adapter change cannot guarantee host-wide exactly-once
semantics. A successful response with an identity concern is acknowledged and
logged to avoid requesting replay of an accepted write.

Preserve playback diagnostic stages, configuration, credential redaction and
privacy constraints. Selected diagnostics now report the canonical Trakt ID.
More GETs are required on cache misses. Missing verification evidence blocks a
write even when the previous direct-TVDB implementation would have sent it.

## Mock coverage

The suite covers Peppa Pig S01E29, The Kardashians S08E01, Friends, and the Cops
wrong-show regression. Canonical Trakt IDs and unspecified catalogue IDs in
fixtures are synthetic; passing mocks do not verify live catalogue mappings.
Coverage includes TVDB and TMDB resolution, empty and 404 search fallback,
show-scoped fallback, differing provider numbering, specials, missing IDs and
numbers, conflicts, wrong types, ambiguous results, incomplete pagination,
malformed responses, HTTP/transport failures, cache scope/expiry/concurrency,
POST 404 invalidation, and no alternate POST after rejection or uncertain
acceptance. Existing tests cover bounded 429 retries, response acknowledgment,
movie/history behavior, and diagnostics enabled/disabled equivalence.

POST-response-only tests explicitly seed an already verified canonical cache
entry to isolate acknowledgment and logging from lookup behavior. End-to-end
resolver tests use mock GETs and assert canonical payloads or zero POSTs.

## Local validation and packaging

See the report and logs beside the release ZIP in dist. Validation uses Go
1.26.4 and the tagged SDK v0.21.0 with GOWORK=off. The Linux amd64 binary is
statically linked and built with CGO_ENABLED=0, -trimpath, and version
0.2.0-test.3. The package manifest carries its SHA-256 checksum. ZIP permissions
preserve plugin mode 0755.

The native macOS binary's manifest command is checked locally. The Linux binary
is inspected as ELF amd64; it is not executed on this macOS host. The packaged
manifest is validated with the SDK, and the embedded source manifest is checked
in the Linux binary. This is local packaging only: no Silo changes, deployment,
container restart, credentials changes, live scrobbles, commits, or pushes.
