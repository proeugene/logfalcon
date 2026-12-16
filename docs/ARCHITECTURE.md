# How LogFalcon works

LogFalcon collects a controller's SPI-flash dump between flights. Pi Zero W and
Pi Zero 2 W are equal evaluation targets for offline Betaflight collection.
Each needs its own physical acceptance results; build support is not hardware
proof. Linux AMD64 is also a build target. iNav copying is blocked.

## One binary, separate processes

| Process | Responsibility | Privilege |
|---|---|---|
| `logfalcon@tty*.service` | udev starts one USB copy; exits with its outcome | `bbsyncer`, serial access |
| `logfalcon-web.service` | saved sessions, downloads, settings, status | `bbsyncer`, bind port 80 |
| `logfalcon-ready-led.service` | sole running owner of the Pi ACT LED | root, sysfs |
| config apply / diagnostics | apply boot settings; export bounded journal tails | root services |

The copy process atomically publishes boot/PID/transfer-scoped JSON in `/run`.
Web and LED processes read that file rather than separate Go globals. A missing
file means waiting, a stale active writer means interrupted, and unreadable
status means completion is unconfirmed. A failed publication aborts copying or
prevents erase and makes the process fail. The writer and reader enforce the
same 16 KiB limit. When a serial connection fails configuration validation,
cannot acquire the lock or cannot start status publication, the collector
tries to mark the previous successful or empty result as stale in a sibling
.rejected file. The marker identifies just that transfer and
leaves active and subsequent copies alone. Before configuration validation,
the collector uses the default status path. For a custom `status_path`,
set `LOGFALCON_STARTUP_STATUS_PATH` to that same absolute path in the serial
service environment so a rejected configuration can invalidate prior success.
The collector never trusts a path from rejected configuration. If the
runtime directory cannot be written, even the rejection marker can fail. Check the journal
when the display does not respond to a new connection. Tests: [shared status](../internal/sync/status_test.go)
and [transfer failures](../internal/sync/transfer_test.go).

Packages follow the data flow: `config` validates settings, `fc` identifies the
controller, `msp` handles framing/serial requests, `sync` controls ordering,
`storage` owns files/manifests, and `web` exposes the saved results. `led` and
`diagnostics` observe outcomes. `settings` coordinates browser and boot changes.
Start at [main.go](../cmd/logfalcon/main.go) and [Orchestrator.Run](../internal/sync/orchestrator.go).

## Copy and recovery ordering

1. Validate configuration and acquire the cross-process transfer lock. Reject
   overlapping copies and copies after an idle shutdown has been scheduled.
2. Publish a new transfer identity, open USB, identify Betaflight and confirm
   SPI flash support, readiness and used size.
3. Check storage reserve. Opt-in cleanup removes old published sessions with a
   matching controller directory, manifest and expected file length. Partial
   copies, unreadable manifests, length mismatches and unrelated directories
   are left for inspection. Before cleanup, require healthy status publication
   and enough estimated space from eligible logs. Exclude busy downloads,
   hard links and unallocated blocks. Recheck each candidate under lock and
   stop if free space cannot be confirmed or grows too little. Other writers
   can still consume space after a deletion. Create a unique session directory and write
   `raw_flash.bbl.partial` with bounded requests and timeouts.
4. Flush and fsync; require the exact byte count and compare the received stream
   hash with a reread of the saved file. This checks saved-copy consistency,
   not an independent controller checksum or valid blackbox structure.
5. Rename to `raw_flash.bbl`, sync directory entries, then durably write the
   manifest. If erasure is enabled, ask the controller for a fresh flash summary.
   A busy controller, changed used size or capacity, or unreadable summary
   prevents the erase. Require a fresh valid controller UID matching the one
   read at detection. An unknown or changed identity still allows a saved
   copy, but blocks automatic erasure. Check the visible file identity, size and modification
   time and match the manifest to the saved digest and controller again.
   This catches truncation and replacement. It cannot detect every in-place
   change or prevent a hardware failure after verification.
   Stop recording before collection. The summary cannot freeze subsequent writes
   or detect a same-length change on the controller.
   Record erase attempted before sending it; record completion only after the
   controller reports ready and empty with the same nonzero capacity. Dry run always skips erasure.

Recordings, Library, capacity estimates and transfer status use the same
controller outcome rules. Confirmation requires an attempted and completed
erase with no retention claim. Conflicting flags give an unknown outcome.
Duplicate manifest keys invalidate the evidence. The original recording
remains available for inspection.

USB/storage errors retain partial evidence, report failure and leave flash
untouched. A power cut may lose recent events; filesystem sync reduces exposure
but does not prove an SD card's power-loss behaviour. Recovery starts a new copy,
not a resume from a partial file. See [storage](../internal/storage),
[wire-level orchestration tests](../internal/sync/transfer_test.go) and
[physical acceptance](../DEVELOPMENT_TESTING.md).

The copy clock starts at the beginning of the run. The allowance is ten minutes
plus one second per 20 KiB reported, capped at two hours. Setup and publication
each have a five-minute ceiling within that budget. During copying, only a valid
reply written to the stream renews the 90-second stall timer. A single aggregate
journal entry reports requests, retries, short replies, accepted bytes, reply
latency and flush time. The allowance is a policy choice awaiting Pi measurements.

An opted-in erase must be dispatched within the publication deadline. Confirmation
has its configured 1–600 second window from dispatch. Loss of confirmation after
dispatch leaves the controller state uncertain. On timeout the collector attempts
to close the port. The production process gives cleanup five seconds before a
forced failure exit if still stuck. Buffered bytes can be lost on forced exit,
and an uninterruptible kernel wait can delay exit. The outer systemd limit is
131 minutes. See [deadline tests](../internal/sync/deadlines_test.go).

Controller startup uses bounded, read-only MSP readiness probes instead of an
unconditional USB settling sleep. Full compatibility/storage checks still follow
the probe. Structured checkpoints identify settings readiness, HTTP listening,
controller readiness, copying, verification, publication and completion. Boot ID
and uptime relate those events within a boot; external timing is still needed
for the interval from power application through firmware/kernel startup.

Copying still waits for successful boot configuration and any pending recovery.
An unchanged, previously confirmed boot input validates the application config
and idempotently starts hostapd instead of restarting a healthy AP. New inputs,
legacy markers and recovery retain confirmed restart semantics. Optional
diagnostic lifecycle recording no longer orders copy/web startup, while bounded
journal export remains asynchronous. No hardware timing improvement is claimed.

## Development tools and evidence

The [simulator](../cmd/logfalcon-sim/README.md) uses a fake serial peer, a
temporary storage root and a restricted dashboard. Its controller refuses
erase commands. The storage-pressure scenario overrides the collector's
free-space reading for one run. Production uses filesystem measurements.
The controls retain the last inspected report in memory, clear the displayed
result when a run starts and never use an earlier success to explain a failed
start. No real upload, configuration, annotation or delete routes are enabled.

The [offline inspector](../cmd/logfalcon-inspect/README.md) compares eligible
recording byte ranges by length and SHA-256. It reads a bounded initial sequence
of I frames. The elapsed sample span cannot establish full flight duration.
The [diagnostic analyzer](../cmd/logfalcon-diagnose/README.md) uses fixed text
and explicitly distinguishes historical journal evidence from a live observation.
Neither tool participates in collection, deletion or erase authorization.

Settings recovery validates all three backup records before restoring any file.
An invalid or ambiguous journal blocks new settings and stays in place for
repair. A previously absent marker differs from a present, empty file. See
[recovery tests](../internal/settings/recovery_test.go).

## Configuration and trust boundaries

The appliance trusts devices on its Wi-Fi. HTTP has **no login or TLS**. Connected
clients can download/delete saved sessions and change hotspot settings. CSRF
tokens guard mutations, but do not authenticate a pilot. Use a private password;
do not expose port 80 to another network. The HTTP host must be a numeric
address, localhost, log.falcon, logfalcon, logfalcon.local or the device
hostname (including its single-label mDNS form). Only the listed captive
portal probes accept unrelated hosts on GET and HEAD. The production UI
refuses framing. The simulator permits its own same-origin controls.
The event stream admits eight clients and reconnects after two minutes. Fresh images from this checkout disable SSH
and discard the randomly generated administrator password. The operator can
supply a password hash and SSH marker before first boot. Older cards keep their
existing login settings. See the [guide](guide.html#ssh-setup).

The dashboard sorts directory names by timestamp and controller, then opens
metadata for 25 recordings plus one lookahead, skipping unreadable manifests.
An optional 100-row view supports larger ZIP selections. Navigation uses an
exclusive cursor, so deleting an anchor does not invalidate the next page.
Selection is local to the page. Directory enumeration still scales with the
library. The JSON sessions endpoint and cleanup retain full scans. A health count
walks readable manifests in directory batches without opening pilot notes or
logs. It retains a count for ten seconds and shares invalidation with the
sessions cache. An already populated sessions cache supplies its own count.
A newly observed terminal copy invalidates both caches. Refreshing a dashboard
fragment reads the page directly without repeatedly invalidating the count.

Pilot titles, notes, favourites and flying session names are optional `pilot-notes.json` sidecars within each saved
session. Controller nicknames live in `pilot-controller.json` within the existing
controller UID directory and apply to its recordings. They do not change the
controller, Wi-Fi, `.bbl` or manifest. Annotation reads/writes use storage-rooted
handles, bounded text and atomic publication. Missing files mean unlabelled;
unreadable files are preserved and editing is blocked until storage is repaired.
Connected clients can read/edit these annotations too. Session deletion also
deletes its notes; controller nicknames remain for subsequent copies.

The dashboard labels collection time separately from optional per-recording
controller start times. Bounded header parsing retains valid timestamps with
their original timezone offsets and dump byte offsets; missing, malformed and
year-zero values remain unknown. This metadata does not verify a recording or
change copy verification or erase decisions. A flash copy may contain several
flights; retained controller data may appear in later copies. Notes are pilot
observations. The collector does no frame decoding or flight splitting. A separate, explicit
[recording health request](ENHANCEMENTS.md) decodes a supported subset of a saved file.
The [Blackbox Viewer handover](BLACKBOX_VIEWER.md) and recording health page
share one scan slot with individual downloads and selected-recording ZIPs.
Each extraction reads a bounded, pinned snapshot, verifies its manifest
digest, decodes every boundary and matches the user's offsets and digests
against that same buffer. A single extraction download may retain an 8 MiB
snapshot, releasing the scan slot before streaming so another client can
check recording health. The ZIP route accepts a CSRF-protected POST.
Neither route writes files. Ordinary whole-file downloads keep their
existing size checks, range support and independent streaming path.

The collector saves the optional pre-copy flash total already returned by
the controller. The web service calculates a historical estimate only on a
fully verified, retained dump with comparable recordings. The estimate
does not affect a collector decision. The diagnostic page combines current
measurements with a bounded read of the latest FAT boot export. Only fixed
findings and formatted measurements enter the downloadable JSON summary.

The collector also reads each main-frame field list for filtered and unfiltered
gyro axes. A reference file keyed by the full controller UID points to a
confirmed retained copy. Matching size and digest identifies a repeat. For a
longer dump, the writer snapshots its running SHA-256 at the reference length.
A matching prefix and a readable header starting in the added bytes identify
an appended recording header. A changed prefix or ambiguous header leaves
the addition unconfirmed. The collector retires the reference before sending
an erase command.

Each new session can have a small `capture-check.json` containing its comparison,
reference identity, header offsets and gyro masks. New comparisons also save
the historical reference digest. Existing sidecars may lack it. The collector writes it after
the normal transfer outcome. The web service reads it alongside that session’s
manifest and keeps the original BBL download available if the check is missing.

Individual BBL attachment names use a safe craft name when available and a
stable collection identifier derived from the complete session identity. Clock
repetition does not merge collection identities. Legacy sessions fall back to a
bounded first-header read or a generic name. On-card names, download URLs and ZIP
session folders retain their existing layout; original BBL bytes are unchanged.

Downloads, session deletion and copy publication use directory handles anchored
within storage (`os.Root`). The writer locks its session directory through
verification, manifest publication and any controller erase. A delete request
for that session returns HTTP 409 while the writer holds the lock. Symlinked
sessions/files are rejected; rooted operations constrain path changes during
use. Manual deletion and cleanup require a version-one manifest, matching
controller directory, expected filename, positive matching file length and a
well-formed digest. They do not rehash the recording. Both refuse partial or
unexpected directory entries and remove only known files under the session lock.
Pilot note writes share that lock. Use a dedicated storage directory.
Local administrators and anyone able to modify the SD card remain trusted.
Tests: [containment](../internal/web/containment_test.go).

The web account can write `/etc/logfalcon`, restart only hostapd, and start one
fixed shutdown service through polkit. Executables and policies remain root
owned. Browser and boot updates share a lock and a durable undo journal. Failure
restores the original files and restarts hostapd; interrupted or failed recovery
is retried before another update. The boot hash is recorded only after a
confirmed restart. A failed boot apply blocks the web and copy services.
Tests: [transactions](../internal/settings/transaction_test.go).

Idle shutdown defaults off. Active copies and in-progress user requests prevent
it; completed/error results can become idle. Polls and captive probes do not
extend the timer. A transfer lock and `/run` reservation exclude a copy starting
while shutdown is queued. See [activity tests](../internal/web/activity_test.go).

Diagnostics default on, record metadata rather than payloads/passwords, and
export bounded redacted tails onto the boot partition for Mac retrieval. Review
them before sharing: controller IDs, addresses and usage times can be identifying.

## Deliberate trade-offs

A single Go binary avoids an application runtime or frontend build on a small
Pi. Standard HTTP downloads and embedded HTML keep the UI small. Compression was
removed following provenance review; uncompressed transfers reduce protocol and
licensing uncertainty. System services still provide Wi-Fi, USB, permissions and
journals, so a successful Go build is not an appliance acceptance test.

See [AI-assisted development](AI_ASSISTED_DEVELOPMENT.md),
[compatibility evidence](FC_COMPATIBILITY_ANALYSIS.md) and
[release gates](../RELEASE_CHECKLIST.md).

## Dashboard and website visuals

The [Go page shell](../internal/web/design.go) embeds the [Field Kit stylesheet](../internal/web/field-kit.css)
in each dashboard page. The Pi serves the [Peregrine logo and favicon](../internal/web/assets)
from the binary, so both work offline. The public homepage and pilot guide share
[the site stylesheet](styles.css), with [guide-specific rules](guide.css) for longer instructions.

Edit the SVGs in `internal/web/assets/`, then run `go generate ./internal/web`
from the repository root to refresh the copies in `docs/assets/`. The README,
homepage and pilot guide all display [the same dashboard screenshot](images/dashboard-preview.png),
captured from a local server using a simulated transfer.

## Device setup and signed offline update

A fresh-install-only identity.pending marker makes the boot configuration
transaction generate and persist a random device identity and unique default SSID
on the installed appliance. The shared image contains no generated identity.
Explicit names and all upgraded installations are preserved. Optional setup/skip
is stored through the existing settings lock and undo journal, with a modest
default-password reminder. Passwords remain literal and are never rendered back
to the browser. Reconnection and the effective settings page confirm application.

The dashboard polls shared status and fetches a saved-session fragment once per
new completed transfer. New cards are inserted without replacing existing
controls/details/download anchors. Copy-only and dry-run manifests explicitly record data
retention. A failed pre-erase check leaves the saved copy without a confirmed
controller outcome. Older manifests without outcome flags remain unconfirmed.
Saved-file consistency remains distinct from a controller checksum.

Shared status identifies the exact saved session, controller UID, byte count and
retention/erase outcome only after durable publication of the corresponding
manifest facts. The completion action downloads that session's BBL. The
download handler checks the open file's length against the saved manifest
when present, including for range requests. Known
failure codes select concise recovery guidance. An older status without this
metadata keeps the generic result. A saved copy accompanying a later error does
not turn that error into a completed operation.

The additional privileged process is the fixed logfalcon-update.service, driven
by logfalcon-update.path and enabled at boot for recovery. It re-verifies signed
complete payloads, excludes transfer/shutdown, journals asset backups, activates
atomically per file, checks the new application identity/health and restores the
previous assets after failure/interruption. The recovery executable stays old
until health confirmation. It never rewrites application/Wi-Fi configuration.
The web process remains unprivileged; no new login/guest model is introduced.
See [format, trust rotation and historical support](OFFLINE_UPDATES.md).

## Library and advisory checks

The [library](../internal/web/library.go) scans on explicit request. It
retains bounded summaries, then sorts and filters them. Edits reuse the
annotation lock and atomic writer. Starring and note edits each preserve
the other fields. A nickname write locks the controller directory.
The library selection belongs to one browser tab. No search index is
persisted on the SD card. The status poll never invokes the library or
the [recording decoder](../internal/recordinghealth/).

The simulator allows library browsing, recording health and read-only
recording exports. It refuses favourite and editor mutations and omits
appliance diagnostics. The [archive](../research/archive/) and
[incremental reconstruction](../research/incremental/) tools are separate
executables. No package under research is in the appliance dependency graph.

## Selected recording export

The dashboard submits up to 100 selected session identifiers to the CSRF-protected
`POST /download-selected` route. One such export can run at a time. The combined manifest limit is 16 MiB.
For larger sets the pilot can select fewer sessions per export.
The server validates manifests, file availability
and lengths, and annotation readability before starting a ZIP. It holds rooted
file handles and streams original `.bbl` bytes, original manifests, annotation
snapshots and controller names under controller/session directories. Duplicate
selections are removed; user titles do not become archive paths. Missing optional
annotations export as empty metadata. No source files or erase settings change.

ZIPs use stored entries to avoid compression work on the Pi. They are streamed
without an archive-sized memory buffer or temporary ZIP. Active exports count as
activity for idle shutdown. A write/read failure aborts the response without
finalising a misleadingly complete archive. Long downloads renew the write
deadline, while stalled connections still time out. HTTP disconnects and disk
failures remain reasons to retry; browser download completion is not inferred
from requesting an export.
