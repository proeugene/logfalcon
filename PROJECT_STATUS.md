# LogFalcon project status

**10 December 2026 · Unreleased development candidate**

The pilot workflows and reliability changes are implemented and have passed
local software checks. **The next milestone is to build and inspect one SD
image, then test that exact image on both Pi Zero W and Pi Zero 2 W.** Neither
board has completed physical acceptance for this candidate.

The [three reliability findings](docs/RUST_REWRITE_PLAN.md#before-using-go-as-the-reference)
now have fixes and [regression tests](DEVELOPMENT_TESTING.md#10-december-2026-reliability-regressions)
for controller identity, conflicting erase evidence and stale completion after
configuration rejection.

This snapshot covers the hardening candidate developed from `bbfcf6a`.
There is no candidate image or release tag. Existing cards do not acquire
these changes automatically.

[Changelog](CHANGELOG.md#unreleased) · [Roadmap](docs/roadmap.html) ·
[Pilot guide](docs/guide.html) · [Published releases](https://github.com/proeugene/logfalcon/releases)

## What’s implemented

| Area | Current behaviour |
| --- | --- |
| Collection | Connecting a Betaflight controller starts a full copy of used internal SPI flash. The Pi checks the byte count, rereads the saved file and publishes the file and manifest. The dashboard and ACT light share transfer status. |
| Retention and recovery | Controller erase and low-space cleanup default to off. Optional erase requires a confirmed save and fresh controller checks. Partial files remain available for investigation. Reconnecting starts a new copy. |
| Library and exports | Compare copies, identify new headers, add notes and nicknames, group flying sessions and filter favourites. Export up to 100 whole copies across Library pages with notes and manifests. |
| Recording review | Check supported recordings for gaps, channel declarations and configuration changes. Save individual recordings when boundaries are verified. Open downloads manually in Betaflight. Sample spans and historical flash estimates cannot establish flight duration or current free space. |
| Appliance management | Configure Wi-Fi in the browser or from the boot partition, recover interrupted changes, set optional idle shutdown and download diagnostics. Signed offline updates include package review, rollback and reboot confirmation. |
| Documentation and tools | The README, homepage, pilot guide and roadmap cover the new workflows with simulated screenshots. The simulator, log inspector and diagnostic analyser run separately from the appliance. |

Fresh images retain UK defaults and extra diagnostic logging. Set the Wi-Fi
country for the operating location and choose a private hotspot password.
SSH is off by default on fresh images. Upgrades preserve existing credentials,
settings, erase and cleanup choices, and installed signing keys. See
[upgrade and trust guidance](docs/OFFLINE_UPDATES.md#release-and-field-trust).

## What has been verified

The [9 December test record](DEVELOPMENT_TESTING.md#9-december-2026-hardening-candidate)
covers Linux AMD64 on Lenovo with Go 1.27.4. These results apply to the
development checkout.

- The race suite passed with **78.3% statement coverage**, including Linux
  installer integration. Vet, both lint configurations, ShellCheck and
  actionlint passed. Separate 20-second fuzz runs exercised the MSP and
  recording decoders.
- Native and Linux AMD64, ARM6 and ARM64 builds passed. Native Linux and
  ARM6 vulnerability scans found no reachable issues. GO-2026-5024 affected
  an unused Windows package.
- Simulated transfers and temporary files exercised interrupted copies,
  storage pressure, stale status, settings recovery and update rollback.
  Chromium checks covered synthetic downloads, ZIP contents and diagnostics.
  Local website checks covered links and layouts from 320 to 1440 CSS pixels.
- A local benchmark with 1,000 synthetic manifests measured a median of
  10.6 ms for a dashboard refresh and health check with cache reuse, versus
  100.8 ms with forced eviction. Pi timings, memory use and power draw remain
  unmeasured for this candidate.

**Earlier field evidence.** On 11 November a pilot opened a real 8 MiB
DARKSTAR20 log in Blackbox Explorer and reported losing Wi-Fi after unplugging
the controller. The cause remains unknown. That run used an earlier image.
The [test record](DEVELOPMENT_TESTING.md) retains the original observations.

## What remains before a beta decision

1. **Finish privileged Linux checks.** Run the worker and service-account
   lock test as root and verify that upgrades restore root ownership of
   legacy executables. The local run used an unprivileged account.
2. **Build the candidate image.** Docker was unavailable on the Lenovo
   container. Build from a recorded revision, inspect the image, verify
   installed versions, packages and signing keys, and retain its SHA-256.
3. **Test both Pi models on spare cards.** Keep erase and cleanup off.
   Check fresh setup, SSH opt-in, Wi-Fi after unplugging, LED indications,
   repeat and interrupted copies, power recovery and idle shutdown. Measure
   resource use and transfer times. Check phone downloads, diagnostics,
   extracted bytes and playback against real logs.
4. **Exercise upgrades and recovery.** Test older installations, signed
   updates, interrupted activation, rollback and reboot confirmation.
   Check credentials, country, application settings and recordings afterwards.
5. **Get one independent pilot’s feedback.** Record the unaided setup,
   collection, Viewer and update experience alongside the hardware results.
   Review outstanding issues and the [release checklist](RELEASE_CHECKLIST.md)
   before choosing a version or publishing.

## Scope and limits

Betaflight internal SPI flash remains the collection target. iNav copying
is disabled. Controller-side SD cards, ArduPilot and compressed flash reads
are unsupported. [Incremental reconstruction and archive deduplication](research/README.md)
remain offline experiments. A saved-copy checksum confirms consistency with
the received bytes. Playback still needs a viewer.

[Architecture](docs/ARCHITECTURE.md) · [Compatibility](docs/FC_COMPATIBILITY_ANALYSIS.md) ·
[Provenance](docs/PROVENANCE.md) · [AI assistance](docs/AI_ASSISTED_DEVELOPMENT.md)
