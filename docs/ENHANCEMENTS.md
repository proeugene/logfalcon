# Experimental LogFalcon enhancements

The hardening candidate includes the dashboard enhancements and separate
research tools described below. It has no release tag or accepted SD image. See the [engineering evidence](../DEVELOPMENT_TESTING.md) for what
has actually run. Existing cards and previously built simulator executables
do not acquire these changes automatically.

## Find a flying session

1. Open **Library**. The fleet cards show the controller identity, latest
   known collection date, firmware where available, copy count and bytes of
   available raw logs. Tap a controller to narrow the history. A nickname
   belongs to the existing controller directory, which uses a shortened UID.
   Check the full identifier when similar aircraft share a nickname.
2. **Recording details** lets you add a title, notes and an optional flying
   session name. Reuse a name across aircraft to keep those copies together.
   Choose the name in the **Flying session** filter or tap it on a copy.
   This works even if the Pi clock was unset. The date headings reflect the
   collection clock. Controller recording starts are shown separately.
3. Search across titles, notes, flying sessions, aircraft, IDs and collection
   dates. Filter by quad, date, firmware or status. **Favourite** is a star
   for finding a copy again. It does not exclude a copy from deletion or
   opted-in storage cleanup. The hotspot remains the trust boundary.
4. Select up to 100 copies across pages and filters, then **Download ZIP**.
   Selections persist in the browser tab while the server token is unchanged
   and session storage works. **Clear selection** also clears hidden choices.
   If an earlier selection disappears, clear the list and reselect. The ZIP
   includes raw files, manifests, controller names and pilot annotations.
   Review identifying details and notes before sharing it.

A matching dump has the same whole-file length and SHA-256 in eligible
manifests, with a matching on-disk size. The library does not rehash files.
Two different dumps can share recordings. Missing files, ambiguous outcomes
and absent clocks are reported separately. Firmware means the version
reported at collection, which can differ from a historical recording header.
Older manifests can lack this version. Existing files need no migration.
An older application that rewrites notes can discard the new optional fields.

Search visits at most 8,192 directory entries and 2,048 session directories
with up to 128 KiB per manifest and 16 MiB of manifest data in a scan.
A partial result is labelled. It can omit newer copies because enumeration
happens before sorting. The paged **Recordings** view remains available.
A second concurrent library scan receives a retry response.

## Read the recording health report

Open **Recording health** from the library or recording details. The advisory
page only reads a saved file. It cannot trigger collection, erasure or cleanup.
A completed USB transfer may contain an interrupted recording.

| Evidence | Interpretation |
| --- | --- |
| Ended | The supported frame sequence reached a structural end event. |
| Interrupted | A supported candidate ran out of bytes. The cause is unknown. |
| Malformed or possible gap | A header, frame, iteration or clock contradicted the supported layout. |
| Unsupported | The decoder does not understand the version, field encoding or event. |
| Limited | A processing limit prevented a full assessment. |
| Observed span | Difference between controller sample times in the decoded sequence. Airborne duration remains unknown. |

The channel list identifies declared gyro axes and motor and eRPM indices.
Missing names and unreadable declarations are distinct. No sensor quality,
telemetry function, flight safety or playability conclusion follows. A
configuration comparison uses values shared with the last indexed header of
the named retained reference from the same controller. New sidecars also
bind that reference to the digest recorded in its manifest. Old comparisons
can lack this safeguard. The page does not rehash the reference.

One scan can run at a time. It reads the first 8 MiB, considers up to 32
candidates and decodes up to 262,144 main samples in total. The reference
header limit is 64 KiB. Longer logs can have later recordings outside the
window. See [supported formats and limitations](../research/recordings/README.md).
Keep the original download for independent inspection.

## Storage experiments

Both experiments operate on immutable local copies. Neither runs on the Pi
during collection. Every sync still reads the entire used flash area.

- [Incremental reconstruction](../research/incremental/README.md) uses two
  32 KiB buffers to compare the entire prefix. It trades extra file reads for
  lower allocation. A real transfer shortcut would require reliable evidence
  for every reused byte and a stable controller snapshot.
- [Archive](../research/archive/README.md) shares identical 64 KiB blocks.
  Verify and restore to fresh files. Compaction creates a second verified
  archive from selected entries. A corrupt shared block can affect multiple
  copies. A unique file can take more space once metadata is included.
  Keep independent originals. The format has no authenticity or recovery
  guarantee.

## Pi startup and resource changes

The radio initialisation and hostapd ordering remain intact. Configuration
application and shared runtime setup remain prerequisites for the web
process. The web listener binds all IPv4 addresses and no longer explicitly
waits for the general network target. Other units may still impose an
indirect wait. Linux [dnsmasq dynamic binding](https://thekelleys.org.uk/dnsmasq/docs/dnsmasq-man.html)
follows the address on the configured WLAN interface when networkd adds it.
Fresh image builds check dnsmasq syntax. The signed application update does
not replace an existing card's dnsmasq configuration.

The web server retains at most one idle gzip encoder, avoids loading whole
sessions for a health count and pauses dashboard polling in hidden tabs.
Validating and saving unchanged notes, favourites or names skips the rewrite.
The image builder removes regenerable APT indexes at final export, after
package installation. A maintainer using APT on that image will need to
refresh package indexes first. Package copyright files, the reusable base,
diagnostic retention, copy durability and recovery settings are preserved.

Measure both Pi models before judging startup or energy use. Include cold
boot, first successful association, DHCP and DNS, dashboard availability,
copy under load, a Wi-Fi restart, idle memory and physical card writes.
Compare image sizes only after building and inspecting the exact image.
