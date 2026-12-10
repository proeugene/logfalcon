# Offline application updates

A signed `.lfu` package updates the Go application and the system files listed in
[the package definition](../internal/update/package.go). Raspberry Pi OS is updated separately.

## Install an update over the hotspot

Download the architecture-specific `.lfu` file while online. Join the Pi’s Wi-Fi,
open `http://192.168.4.1` and select **Updates**. Choose your file and select
**Upload and review**. On **Review update**, check the target version before
choosing **Install update**.
Keep power connected, reconnect if necessary and wait for the installed version
and confirmed application update. The status then asks for a controlled reboot
to activate boot-only integration changes. After reboot, the worker clears that
reminder only when the boot ID changed and the installed application's version,
commit and readiness pass its health check. A dropped connection or successful
upload is not proof of installation. Reload an old cached form after a
restart/CSRF rejection. Finish the confirmed reboot before uploading another
update. A queued request cannot replace an outstanding reboot reminder. If
the previous version queued an installation without a package digest, upload
the package and review it again.

Packages use the installed application/OS ABI: arm6 for a 32-bit image, including
a Zero 2 W running that image; arm64 for a 64-bit OS; amd64 for Linux AMD64.
The binary's ELF machine, Go build ABI, version and source commit must agree
with signed metadata. Wrong architectures, downgrades and ambiguous prerelease
ordering are rejected. Within the same numeric version, only prerelease to final
is accepted; moving between prereleases requires a higher numeric version.

## Package and privilege boundary

Format 1 is a complete ZIP release, not a delta. Limits: 32 MiB upload, 64 MiB
expanded data, 64 entries and 64 KiB manifest. The manifest signs version, full
commit, architecture, format, base contract, migration number, file lengths and
SHA-256 hashes. An Ed25519 signature authenticates the manifest. Bundled hashes
alone are not trust. Unexpected paths/files, duplicate ZIP entries, symlinks,
invalid keys and incomplete payloads are rejected without activation.

The web process takes the upload lock before parsing the form, checks its CSRF
token before staging file bytes and streams one upload directly to the inbox.
Review and installation refer to the SHA-256 of the complete archive. A
different package from the same commit needs a new review. The worker compares
the queued digest with the exact in-memory snapshot it verifies and installs.
This protects against stale approvals. The Ed25519 signature remains the
source of package authenticity.

The web process remains bbsyncer. It writes only the bounded inbox; root-owned
public keys live in /usr/share/logfalcon/update-keys. A fixed systemd path/service
runs /opt/logfalcon/updater --update-worker as a separately constrained process.
It snapshots and re-verifies web-owned input before using it. It never executes
an uploaded script during validation or accepts arbitrary installation paths.
Release-owned integration scripts are installed only after signature verification.

Activation holds the existing cross-process transfer/shutdown lock. A queued update waits while a copy owns that lock; lock contention never overwrites a recovery journal. The durable
root-owned state and previous asset copies live under
/var/lib/logfalcon-update/state. Previous assets are backed up before publishing
the activation journal. New journals include a SHA-256 covering the ordered
destinations, prior presence and backup contents. Recovery checks the entire
inventory before restoring files. A legacy journal lacks that digest, so its
required files, historical policy layout and backup indexes must be unambiguous.
Missing or conflicting evidence leaves recovery pending for inspection.
Each replacement is fsynced and atomically renamed.
The old recovery executable is retained until the new web application is healthy.
A restart reads pending activation state and restores previous assets before
accepting another update; copies reject pending recovery. Health confirmation is
bounded and must match version/commit and application readiness. Failed recovery
remains pending and retryable. A successful rollback reports restoration, not
new-release success. Configuration and saved logs are never replaced by a package.

Activation and rollback reload systemd unit definitions and udev rules, restart
journald and the LED service if they are running, then restart the web service.
Failure of any of these operations prevents confirmation and invokes rollback;
failed rollback retains the journal for another recovery attempt. Reloading udev
does not retrigger a controller already attached. Application health confirms the
web version, commit and readiness, not a successful physical FC copy or Wi-Fi test.

Boot-only setup/identity/network services, the diagnostics timer, and the update
path/worker themselves are deliberately not restarted during their own update.
Their new definitions take effect on the next boot. `RebootRequired` and the
status message expose that boundary; the updater does not reboot automatically.
An unavailable boot ID or failed post-reboot health check leaves the reminder
in place. The boot worker can check application health while the collector
uses USB. Only a queued installation or pending activation recovery takes the
shared transfer lock.

The polkit policy now uses the same installed name as fresh images and both
installers: `/etc/polkit-1/rules.d/50-logfalcon-hostapd.rules`. The obsolete
`50-logfalcon.rules` created by earlier candidate workers is backed up, durably
removed and included in the rollback journal. Recovery restores the exact previous
layout, including a previously absent policy, rather than leaving a second allow
rule active after an update.

These changes apply when the **revised worker executes the transaction**. An
older worker installing the first revised release still uses its old embedded
destination map and restart sequence. Rebooting starts the revised executable but
does not retroactively migrate that transaction's policy paths. For an existing
candidate with the older worker, use the verified source-bootstrap route below
first. The revised installers install the canonical policy, remove the obsolete
copy and install the revised worker; reboot before using later signed packages.
Do not treat a single old-worker update and reboot as evidence that this policy
migration ran. Bootstrap remains a separate administrator operation, without the
dashboard worker's transactional rollback guarantee.

Only one previous application is retained. These filesystem/process tests cannot
establish SD-card power-loss behaviour. On a damaged filesystem, restore the spare
card or recover the root-owned previous assets offline. Do not delete a pending
journal to force activation. Run the updater service again after correcting the
underlying storage/service failure. Journal exports already include logfalcon*
services; errors contain metadata, never credentials. Review diagnostics before sharing.

## Direct-upgrade evidence and limits

Inventory was made from local tags through v.0.4.8-rc1 and test baseline 66b21ff.
Tags v0.1.0–v0.2.1 are Python-era; Go starts at v0.3.0. The early v0.1.0–v0.1.2
layout used /opt/bbsyncer, /etc/bbsyncer and /mnt/bbsyncer-logs; later layouts use
logfalcon paths. The tags listed here predate the dashboard uploader.

| Historical installation | Implemented route | Evidence / remaining limitation |
|---|---|---|
| Complete Go/TOML, standard Bookworm/systemd layout, v0.3.0 onwards | One-time verified source installer bootstrap, then latest signed package | Actual tag config fixtures for v0.3.0, v0.3.8, v0.4.0, v0.4.6, v0.4.7-rc1 and v.0.4.8-rc1; local installer upgrade fixture; no exact old-image acceptance |
| Python-era v0.2.0 | Config fixture only; runtime migration unsupported automatically | Original TOML parser preservation is tested; Python services/venv and rollback are not validated |
| Earlier Python/bbsyncer layouts, missing/corrupt config, divergent service layout, custom status_path or non-Bookworm base | Stop and recover/migrate explicitly | No automatic path claim; preserve logs/config offline and use a spare current image if needed |
| Go installation with the uploader and a trusted signing key | Direct latest package, including cumulative key delegation | Signature, real executable metadata, migration/config preservation and failure fixtures; physical systemd/image upgrade still unverified |

Migration contract 1 retains configuration bytes. Every supported prior Go
configuration loads into the current schema without rewriting its values. In
particular, old explicit erase_after_sync=true and storage_pressure_cleanup=true
remain true. Set both to false before a field test to retain the original and saved copies.
erase_after_sync, storage_pressure_cleanup, flash_read_compression, credentials
and storage_path must be explicit. Missing values, malformed TOML, inconsistent
hostapd credentials or enabled unsupported compression block activation. Resolve
them as an operator decision; the updater never substitutes launch defaults.

Retain migration contract 1 and its original-tag fixtures cumulatively in future
releases. Add a new migration number and retained fixture only for an actual schema
change, and extend the fixed recovery implementation before claiming it supported.
No universal upgrade compatibility is established by these fixtures.

### Published asset inventory

The GitHub releases API was read on 21 October 2026, separately from the local
tag inventory. [Release collection](https://github.com/proeugene/logfalcon/releases).

| Published release group | Assets observed |
|---|---|
| v.0.4.8-rc1 | Prerelease entry, no uploaded assets |
| v0.3.7–v0.4.6 | Dated logfalcon.img.xz image and Linux arm6/arm64/amd64 binaries |
| v0.3.4–v0.3.6 | Dated logfalcon.img.xz image only |
| v0.1.0–v0.1.2 | Dated bbsyncer.img.xz image only |

Other local tags in this range were not entries in that API response. These
published releases had no signed update files or complete current integration
asset/checksum/bootstrap bundle. They cannot be treated as a source for fallback
assets. For example, v0.4.6 lists 2026-03-11-logfalcon.img.xz (466,467,332 bytes,
GitHub digest sha256:feda15861f43727d4f4a68f4f10b23a57c137e6840343cb30856ff10620179fd).
The layout inventory comes from the tagged installer and image sources. The
[roadmap](https://proeugene.github.io/logfalcon/roadmap.html) covers testing upgrades on spare cards.

## One-time bootstrap

Use this procedure to upgrade a standard Go installation without reflashing.

Perform this on a spare card first. The source installer bootstrap is an
administrator operation, separate from transactional dashboard package activation.
It is not a power-cut-safe migration of arbitrary legacy installations.

1. Obtain the chosen release's source archive, matching installed-ABI binary,
   checksums and public keys over HTTPS. Confirm the archive/binary SHA-256 and
   public-key fingerprint through an independently trusted maintainer channel.
   A checksum downloaded beside an artifact is only transport integrity.
2. Verify checksums as the ordinary user before extracting or running anything.
   Extract the verified source archive into a new directory, place the verified
   binary at bin/logfalcon-arm6, bin/logfalcon-arm64 or bin/logfalcon-amd64, and
   confirm the public keys in update-keys belong to that same reviewed release.
3. Preserve a copy of /etc/logfalcon, the boot config and logs. Stop active use;
   unplug the controller. Run the verified binary's --version and
   --check-upgrade-config. The source installer repeats config validation and
   takes the transfer lock and, where present, the upload lock through installation.
   It refuses a pending update, reboot confirmation or settings recovery.
   On older cards it repairs ownership of the application directory and
   disables the obsolete firstboot service so it cannot rewrite hotspot settings.
4. Run sudo bash install.sh from that verified release directory, then reboot.
   It preserves existing names/passwords/country/debug/application config; it
   creates no identity.pending marker for an upgrade. Do not use a script or
   integration fallback from main.
5. Confirm the existing Wi-Fi, saved logs and installed version. The uploader is
   then available for later direct packages. Retain the spare card and backup.

The HTTPS release installer follows the same preflight/preservation rules and
verifies downloaded assets against release checksums before machine changes.
For first trust, pin the independently verified source/bootstrap route above.
Both installers reject missing Go executables instead of guessing a Python migration.

## Release and field trust

Fresh images and installers from this checkout provision release keys only.
The default package tool uses the release keys in `update-keys/`. The explicit
`-profile field` option selects `update-keys/field/` for field package creation,
verification and rotation. Each profile has its own optional rotation.json.
The signer, delegated IDs and packaged key filenames must belong to one profile.
The new remote installer rejects older asset lists containing field keys.
Use matching, reviewed release assets throughout.

**Existing cards retain their installed roots.** Upgrades add keys and do not
revoke a previously trusted field signer. This includes cards that receive a
release package over Wi-Fi. The installers warn on existing field keys.
For release-only trust, preserve recordings, notes and configuration, provision
a fresh, verified release card and check the installed public-key fingerprints.
Keep the original card available for recovery. Do not copy its old trust store.
A field-only card cannot authenticate a release-only package without an
independently trusted provisioning step.

## Maintainer signing setup

Use a secure maintainer machine. Generate and retain a secret outside the repo:

~~~sh
umask 077
openssl rand -hex 32 > /secure/location/logfalcon-release.seed
UPDATE_SIGNING_SEED="$(cat /secure/location/logfalcon-release.seed)"   go run ./cmd/update-package -public-key update-keys/release-2026.pub
~~~

Commit only release-2026.pub and review its fingerprint. Put the 64-character
seed in the repository Actions secret UPDATE_SIGNING_SEED and set the repository
Actions variable UPDATE_SIGNING_KEY_ID to release-2026. Restrict tag/release
workflow execution to trusted maintainers. Never expose the secret to PR jobs,
enable shell tracing, print it, or include it in an artifact.

Tag releases build/sign/self-verify one package per ABI from the same commit as
the binaries and integration assets. Missing seed, key ID, public key, package
or image fails the workflow; unsigned packages are not published. The image and
both installer paths provision the trusted public keys.

For a local maintainer build (replace the version/commit with the exact release):

~~~sh
UPDATE_SIGNING_SEED="$(cat /secure/location/logfalcon-release.seed)"  go run ./cmd/update-package -binary bin/logfalcon-arm6  -version v0.5.0 -commit FULL_40_CHARACTER_COMMIT -arch arm6  -key-id release-2026 -out logfalcon-v0.5.0-arm6.lfu
go run ./cmd/update-package -verify logfalcon-v0.5.0-arm6.lfu -arch arm6
~~~

### Rotation without intermediate installations

Generate a new seed and public key outside the repo as above. While the old key
is still trusted, create a public delegation certificate with the old seed:

~~~sh
UPDATE_SIGNING_SEED="$(cat /secure/location/OLD.seed)"  go run ./cmd/update-package -certify update-keys/release-2027.pub  -key-id release-2027 -signed-by release-2026 > /tmp/delegation.json
~~~

Append that public object to the JSON array update-keys/rotation.json, preserving
all earlier certificates, and commit the new public key/cumulative array. Switch
the CI secret and key ID to the new seed/ID. The latest package carries the
cumulative signed chain, so an original-trust appliance can skip the rotation
release. Tests exercise that direct jump and reject forged delegation.

This is planned key rotation, not automatic revocation of compromised trust
anchors. Remove a compromised anchor through an independently authenticated
administrator recovery/update of the trust store, and reassess the supported
upgrade matrix. Do not claim that a certificate signed by a compromised key
revokes that key.
