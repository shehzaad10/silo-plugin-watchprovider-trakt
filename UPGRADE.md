# Trakt Watch Provider 0.3.0 upgrade review

**Deployment requires separate approval.** The lightweight package is intended
for controlled installation testing after validation. These instructions describe an approved in-place upgrade;
no installation or account operation was performed during preparation.

| Field | Value |
| --- | --- |
| Visible name | Trakt Watch Provider |
| Review build version | 0.3.0 |
| Plugin ID | silo.watchprovider.trakt.test |
| Capability ID | trakt-test |
| SDK dependency | v0.21.0 |
| API contract | watch_sync_provider.v1 / silo_api_version v1 |

The `.test` suffix is an opaque compatibility identifier, not the visible name.
Silo keys a community provider by `plugin:<installation id>:<capability id>`.
Connection tokens use that key as authenticated associated data. A separate
installation or changed capability does not inherit authentication, cursors,
export receipts, list agreements or configuration. Reusing the original
first-party ID does not migrate anything; current Silo refuses to register
`silo.watchprovider.trakt`.

Source: [provider architecture](https://github.com/Silo-Server/silo-server/blob/365e3d436fc2fac8e8b3f4f6d42111ff1baeb48b/docs/architecture/watch-provider-plugins.md),
[key derivation](https://github.com/Silo-Server/silo-server/blob/365e3d436fc2fac8e8b3f4f6d42111ff1baeb48b/internal/watchsync/first_party.go).

## Future installation procedure

1. Review RELEASE-REVIEW.md, test evidence and checksums. Select the ZIP matching
   the Silo process architecture, not the client device.
2. Preserve Test 7 as rollback. The preserved Linux AMD64 ZIP is
   `dist/trakt-test-v0.2.0-test.7-linux-amd64.zip`, SHA-256
   `753a13d7225e1f726f85d221711b4ded8441a40ce4221eaab444ff58e86210aa`.
3. After separate deployment approval, replace/update the **existing
   installation**, not install another connected plugin. Verify installation,
   plugin and capability IDs remain unchanged. The pinned installer preserves
   `existing.ID`. Check the running Silo version and its available UI first.
4. Preserve app settings and credentials. No reconnect is expected with the
   same app and provider key. This is source-derived; no running-server upgrade
   or token persistence was tested.
5. Preserve the current watched-export setting. Do not enable it to refresh
   Trakt iOS or bulk-replay existing history after an upgrade.
6. Validate through a separately approved genuine playback observation. A
   replacement restarts the plugin process and loses its receipts; unresolved
   earlier deliveries must not be assumed safe to retry. Inspect unresolved earlier deliveries before replacement; a new process cannot recover their evidence.

ZIPs contain only root `plugin` (0755) and `manifest.json` (0644). Manifest
checksum means executable SHA-256, not archive hash. Format and replacement
behavior were checked against the pinned public
[installer](https://github.com/Silo-Server/silo-server/blob/365e3d436fc2fac8e8b3f4f6d42111ff1baeb48b/internal/plugins/installer.go).

## Coexistence and rollback

Artifacts can coexist on disk. A second active installation has another key
and may become another writer; it is not an authentication migration strategy.
Do not enable two connected copies for the same account.

Rollback would replace the same installation with the preserved Test 7 ZIP,
subject to that Silo version's downgrade policy. No automatic downgrade or
reconnect is promised. The SDK credential contract and configuration keys are
unchanged. Future token
refreshes return a compatible optional encrypted credential attribute,
trakt_viewing_scope_v1, to preserve the receipt namespace. The plugin never
writes production credentials directly. Older binaries ignore this field and
can drop it on refresh; rollback does not preserve replay protection.
Upgrade and rollback both lose process-local receipts and cannot undo remote
duplicates. Do not uninstall Test 7 or edit database rows for this procedure.

The lightweight package is in `dist/trakt-0.3.0-lightweight-review/`. All earlier
packages remain unchanged. Confirmed outcomes expire after 24 hours and use a
4,096-entry LRU bound. The separate 64-entry uncertainty/in-flight budget is
process-wide. Do not restart to clear an uncertainty hold: accepted writes might
remain pending in Silo. See [LIGHTWEIGHT-REVIEW.md](LIGHTWEIGHT-REVIEW.md).

After approval, keep removals off initially. Check existing connections and all
12 settings before a genuine playback observation. Enabling watched export can
send historical pending items; review that backlog separately. Confirm imports
first on a fresh install. Silo restores matched watched state/latest timestamps,
not every historical rewatch. No real upgrade or rollback was exercised here.
