# Changelog

## 0.3.0 — local review build, 2026-10-19

Lightweight review release for controlled installation testing after validation.
Not installed or published. Crash-window duplicates remain a documented best-effort
limitation; no permanent plugin history database is maintained.

- Present the fork as Trakt Watch Provider while retaining connection-compatible IDs.
- Preserve a stable receipt namespace through normal OAuth refresh using the
  SDK's existing encrypted credential attributes; malformed scopes fail closed.
- Bound recent terminal outcomes to 4,096 entries and 24 hours, with expired-first
  LRU eviction. Successful use no longer hits a lifetime completion-write ceiling.
- Separate 64 unresolved/in-flight holds; never evict them to permit a retry.
- Return per-event temporary failures without discarding unrelated successes.
- Permit a stable playback-session fallback when no viewing-history ID exists.
- Verify canonical movie and episode identities before item-wide history removal;
  send only the verified canonical ID and preserve multipart protections.
- Save an incomplete high-progress stop through pause with its actual percentage,
  honoring the host's completion decision. Completed scrobble checks stay strict.
- Add opt-in action, completion and history-ID-presence diagnostics, safe rate
  metadata and local/upstream rate-limit distinction.
- Accommodate exact minute normalization when matching a history rejection;
  retain strict identity checks and distinct viewing identities.
- Classify documented sub-1% stop HTTP 422 as a non-retryable rejection.
- Explain missing show identity in export diagnostics without permitting it.
- Add local packaging, checksums, source snapshots and build provenance.
  Build versions default to the manifest version.
- Preserve canonical episode resolution, ambiguity/conflict guards, multipart
  protection, movie scrobbling and declared synchronization capabilities.

No extra history writes or playback events were added for Trakt iOS.
Historical experimental packages remain untouched as rollback artifacts.

Future versions use semantic `major.minor.patch` versions. A version number
does not establish production approval; validation and release status stay
explicit. Plugin/capability IDs must not change during routine naming updates.
