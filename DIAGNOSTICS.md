Current 0.3.0 review-build behavior is documented in [RELEASE-REVIEW.md](RELEASE-REVIEW.md). The historical implementation notes below describe earlier builds. The optional tracing configuration key remains unchanged.

# Trakt Test playback diagnostics

The initial diagnostic phase added observation only. Version 0.2.0-test.3
adds canonical episode resolution before scrobble POSTs, as described in
[SCROBBLE-TEST3.md](SCROBBLE-TEST3.md). Existing diagnostic stages and privacy
constraints remain in place. No deployment is included.

## Destination and host evidence

Use the Silo server's stderr, collected by its Docker logging driver. Do not
write diagnostics into `SILO_PLUGIN_CACHE_DIR` or the installation directory.
Confirm the deployed image revision and logging driver before enabling this.

The inspected upstream host revision is
[`35ef973bc64af293aff76bcd49fa2dcab82a7f74`](https://github.com/Silo-Server/silo-server/blob/35ef973bc64af293aff76bcd49fa2dcab82a7f74/internal/pluginhost/host.go).
`Host.Start` assigns `Stderr: os.Stderr` and `SyncStderr: os.Stderr` to
go-plugin. This is source evidence, not confirmation of the deployed revision.
The Silo UI's log routing has not been established.

The pinned SDK v0.21.0 exposes `runtime.ServeConfig.Logger` (`hclog.Logger`).
Its `ServeManifestWithOptions` helper does not expose a logger option, and the
watch-sync contract has no logging RPC. go-plugin v1.7.0's `logStderr` parses
`@level`, `@message`, and a fixed-microsecond `@timestamp`; ordinary slog JSON
has different keys and can be treated as debug output. New diagnostic records
use that compatible shape. Existing warning logging remains unchanged.

## Enablement and fields

The optional installation-wide `diagnostics` entry contains a boolean
`playback` field. Its admin form shows **Enable playback diagnostics** under
**Trakt Test diagnostics**. It defaults to disabled. The runtime accepts:

```json
{"key":"diagnostics","value":{"playback":true}}
```

This is a `ConfigEntry` in `Runtime.Configure`, not a connection setting or an
environment variable. `SILO_TRAKT_TEST_DIAGNOSTICS` is no longer read. Missing
entries, missing fields and `false` disable tracing; invalid types, unknown
diagnostic fields and duplicate entries are rejected without changing state.
The code additionally requires capability ID `trakt-test`.

The pinned SDK v0.21.0's `ServeManifestWithOptions` installs a no-op Configure
handler. This build uses the supported `runtime.Serve` and
`DefaultPluginSetWithWatchSyncDeviceAuthorization` APIs with a custom Runtime
server. Manifest checksum loading, device authorization registration and the
SDK's `runtimedefault.Server` host-broker binding are preserved.

At the inspected host revision, [Host.Start](https://github.com/Silo-Server/silo-server/blob/35ef973bc64af293aff76bcd49fa2dcab82a7f74/internal/pluginhost/host.go)
checks the live manifest, delivers installation configuration through
`Runtime.Configure`, and only then publishes the instance. A configuration
error aborts that launch. [Saving global configuration](https://github.com/Silo-Server/silo-server/blob/35ef973bc64af293aff76bcd49fa2dcab82a7f74/internal/plugins/service_admin_config.go)
validates and persists an entry for one installation, stops that installation,
and notifies lifecycle hooks. Residents relaunch through reconciliation;
non-residents launch on next use. Saving this setting therefore interrupts the
test plugin, without requiring a Silo or Docker restart. This lifecycle is
source-verified for the pinned revision; the deployed host remains unverified.

Repeated enablement within a process retains its correlation key and emits no
new enabled marker. Disabling clears the diagnostic state; re-enabling creates
a fresh key. Atomic state access permits concurrent RPCs and configuration
without a data race. Configuration changes during an RPC can leave partial
traces; they do not cancel playback work.

The enablement marker has `stage=enabled`, `schema=1`, and `plugin=trakt-test`.
Playback records cover:

- `incoming`: media type/presence, episode and series numeric Trakt/TVDB/TMDB
  IDs, identifier validity/presence, IMDb presence, numbering, progress inputs,
  and completion state.
- `resolution_cache`: hit, miss, wait, or bypass. Cache hits issue no lookup.
- `http_attempt` and `http_outcome`: fixed route class, HTTP status, fault code,
  and parsed pagination numbers/validity. Attempts include in-place 429 retries;
  outcome describes the whole call, including encoding or pacing failures.
  Status zero means no HTTP response, not proof that delivery did not occur.
- `lookup_candidates`, `lookup_show`, `lookup_episode`: candidate counts and
  projected numeric identities, limited to two candidates per lookup.
- `selected`: computed progress and the episode identifiers actually selected
  for the POST, separately from incoming IDs.
- `returned_identity`: numeric show/episode identities and numbering when the
  request returned without a fault. Partial decode identities are not emitted.
  Presence flags describe the existing parser's objects; absent numeric fields
  retain its zero defaults. This does not assert correct identity or a history
  write. The existing parser does not capture Trakt's action or history ID.
- `identity_validation`: existing outcome enum, 0 unverifiable, 1 verified,
  2 mismatch. This is separate from acknowledgment.
- `result`: final event status and fault code. `batch_fault` means the host
  must disregard individual results, including any earlier successful write.

Event and session IDs are HMAC-SHA256 correlations with a random process-local
key and separate domains. No credentials enter these hashes. They persist
within the process and change on restart. Event IDs are only guaranteed unique
within a connection by the SDK; do not infer account identity from a hash.

No titles, paths/URLs, raw event/session/history IDs, arbitrary external-ID
strings, raw request/response bodies, error text, fault messages, headers,
tokens, client identifiers, secrets, or configuration are logged. Only the
listed pagination headers are projected as integers and validity booleans.
Invalid numeric IDs become `invalid`; IMDb is presence-only. Non-finite
progress values become `non_finite` in diagnostics without modifying requests.

These records reveal viewing metadata. Limit access to existing Docker log
operators, confirm bounded driver retention, enable only for the investigation,
and review before sharing. Log delivery is best effort; stderr backpressure can
add latency, and a missing record does not prove an event was never delivered.

## Future operator use — not performed

Deployment and configuration changes need separate authorization. The installed
test artifact must contain this implementation and advertise
`silo.watchprovider.trakt.test` / `trakt-test`. Verify the running host revision
and log destination before using the setting.

Once separately authorized, save `diagnostics` with `{"playback":true}` for
only the Trakt Test installation. Verify its enabled marker after the test
plugin launches. To disable, save `{"playback":false}` for the same entry;
the host reloads only that installation. Preserve the existing `app` entry.
No container environment change is needed. Leave the original Trakt
installation unchanged.

Diagnostics observe normal scrobbles. Real playback can write Trakt history;
local validation uses mocks. No deployment, host configuration save, restart,
or live playback trial was performed as part of this implementation.

## Local validation

The added mock tests compare diagnostics on/off requests and responses across
start/pause/stop; exercise HTTP errors, malformed successes, transport ambiguity,
lookup retries/cache hits, input rejection and batch faults; verify HMAC scope,
host-compatible JSON, allowlisted fields, and private-string exclusion.
The existing suite remains the authority for scrobble behavior.

Configuration tests cover default-off behavior, enable/disable/re-enable,
repeated configuration, omitted entries, invalid values, duplicate entries,
manifest schema/form declarations, and concurrent logging/configuration under
the race detector.
