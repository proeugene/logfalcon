# <img src="docs/assets/favicon.svg" width="32" height="32" alt=""> LogFalcon

**Collect Betaflight Blackbox logs between flights, without a laptop.**

Plug your flight controller into a Raspberry Pi over USB. LogFalcon automatically copies the used portion of its internal flash to the Pi’s microSD card. Join the Pi’s Wi-Fi on your phone to find a flight, add notes or download a `.bbl`. Collection works offline, even with your phone in your pocket. The original stays on the quad by default.

[Set up a Pi](#try-it-on-a-pi) · [Explore the dashboard](#between-flights) · [Pilot guide](https://proeugene.github.io/logfalcon/guide.html) · [Development tools](#try-the-development-tools) · [Inside LogFalcon](#inside-logfalcon)

> **Development preview.** This README describes the unreleased checkout. Library, recording health, flash estimates, the Viewer handover, individual downloads and dashboard diagnostics are experimental here. Features vary by image. Check your installed version against the [release notes](https://github.com/proeugene/logfalcon/releases). For instructions matching this checkout, open [docs/guide.html](docs/guide.html) locally.

![Recordings dashboard showing 128 KB saved, data retained on the controller and the Download saved .bbl and Use Blackbox Viewer buttons](docs/images/dashboard-preview.png)

*The current dashboard after a simulated 128 KB transfer. LogFalcon detected a new recording header and kept the original data on the controller.*

## Between flights

**Check the copy.** Follow [transfer progress](docs/guide.html#dashboard) on your phone or watch the [Pi’s activity light](docs/guide.html#led-reference). A repeating double blink signals completion. Check the controller ID, saved size and retention message on **Recordings**. If a copy is interrupted, keep the controller data and check **Transfer details**. A retry starts a fresh copy.

**See what changed.** One copy can hold several flights. If you fly again without clearing the flash, the next copy may include all the earlier flights. LogFalcon compares it with a retained reference from the same controller and can flag identical data or new recording headers. **Channel details** lists the filtered and unfiltered gyro axes declared for each recording.

**Find a flight later.** In **Recording details**, nickname a quad, title the copy and note what you changed. Give copies from different quads the same flying session name to group them even when the Pi’s clock is wrong. In [Library](docs/guide.html#library), browse your fleet, search notes, star favourites and filter by quad, collection date, firmware, status or session. Collection time and controller start times are shown separately when available.

**Check recording health.** A successful copy can contain an interrupted recording. The optional [recording check](docs/guide.html#recording-health) scans up to 8 MiB for end markers, repeated data and possible gaps. It reports sample spans, gyro, motor and eRPM fields, and selected configuration changes where supported. Comparable recordings can give a rough estimate of recording time left **at collection**. Check the controller for current space and open the file to confirm playback.

### Download and review

| What you want | Where to find it |
| --- | --- |
| One whole flash copy | Choose **Download saved .bbl**. Expand **Transfer evidence and actions** for the checksum and downloadable manifest. |
| Several copies with notes | Export a ZIP with original logs, manifests, controller names and notes. **Recordings** selects within one page. **Library** can keep up to 100 selections across pages and filters in one tab. |
| Individual recordings | Choose **Use Blackbox Viewer**. When LogFalcon can verify the whole file and identify every recording boundary, download one recording or a ZIP of selected recordings. Keep the original either way. |

Wait for downloads to finish before leaving the hotspot. Unzip archives, then choose the file in the [Betaflight App’s Blackbox Viewer](https://app.betaflight.com/). Opening the app link sends no file. Use an installed viewer offline or reconnect to the internet. [Download instructions](docs/guide.html#download-logs) · [Optional sharing and check limits](docs/BLACKBOX_VIEWER.md)

## Try it on a Pi

You’ll need a Pi Zero W or Zero 2 W, a 16 GB or larger microSD card, a 5 V supply, a USB OTG adapter, a data cable and a Betaflight controller that records to **internal SPI flash**. iNav copying is disabled. Controller-side SD cards and ArduPilot are unsupported. [Compatibility](docs/FC_COMPATIBILITY_ANALYSIS.md) · [Field test record](DEVELOPMENT_TESTING.md) · [Roadmap](https://proeugene.github.io/logfalcon/roadmap.html)

1. Choose a version on [GitHub Releases](https://github.com/proeugene/logfalcon/releases). Under **Assets**, look for an SD card image ending in `.img.xz`. Verify its SHA-256 before flashing a spare card. If your version has no image, [build one from its source](DEVELOPMENT_TESTING.md#exact-image-baseline-and-comparison).
2. Fresh images from this checkout leave SSH off. If you need administrator access, [set up SSH before first boot](docs/guide.html#ssh-setup). Power the Pi through **PWR IN** and join `LogFalcon-<device ID>` with the temporary password `fpvpilot`, or use your configured details.
3. Open `http://log.falcon` or `http://192.168.4.1`. If **Set up Wi-Fi** appears, set a private password and the correct country or choose **Skip for now**. Anyone on the hotspot can change settings and delete recordings.
4. Before connecting a controller, check that `erase_after_sync` and `storage_pressure_cleanup` are both `false`. These are the defaults on a new installation. Upgrades preserve existing settings. [Pilot setup guide](https://proeugene.github.io/logfalcon/guide.html#setup)
5. Stop recording and plug the controller into the Pi’s **USB / OTG data port**. Keep it connected through verification. When **Copy completed.** appears, check that the controller retained its data and choose **Download saved .bbl**. [First transfer](docs/guide.html#first-sync)

## Look after the Pi

- **[Storage and erase](docs/guide.html#storage).** Check free space and back up whole copies before using **Delete from Pi**. Deleting a copy removes all its flights and notes from the Pi. Optional low-space cleanup can remove older copies, including favourites. Controller erasure is a separate option. If its outcome is uncertain, preserve the saved copy and check controller storage directly.
- **[Settings and recovery](docs/guide.html#configuration).** Change the Wi-Fi name, password and country in **Settings**, then reconnect. Recover Wi-Fi with `logfalcon-config.txt` on the boot partition. Administrators can adjust the storage reserve and enable idle shutdown.
- **[Offline updates](docs/guide.html#updates).** Download a matching signed `.lfu` package when online. Review and install it over the hotspot under **Updates**. Keep power connected, check the installed version and arrange a clean reboot when prompted. The update preserves settings and recordings.
- **[Diagnostics](docs/guide.html#diagnostics).** Open **Settings → Appliance diagnostics** for transfer status, storage, temperature when available and recent warnings. Download a support report or retrieve the separate boot export from the card. Review either file before sharing. [Troubleshooting](docs/guide.html#troubleshooting)

## Try the development tools

The [local simulator](cmd/logfalcon-sim/README.md) runs the real collector and
dashboard with a synthetic controller. Reproduce a good copy, a retry or a
disconnect without hardware. The [experimental offline inspector](cmd/logfalcon-inspect/README.md)
can examine a downloaded dump and extract supported candidate recordings to
new files. Keep the original dump. The [offline diagnostics tool](cmd/logfalcon-diagnose/README.md)
explains a saved status or boot export and suggests a next check. These tools
run separately from the appliance.

The [archive and incremental copy experiments](docs/ENHANCEMENTS.md) also run offline and leave the Pi’s collection process unchanged.

## Inside LogFalcon

One Go binary runs the USB copier, web dashboard and status LED as separate Linux services. Restart the dashboard during a transfer and the copy carries on. When the dashboard comes back, it reads the latest progress from the same status file as the LED. [Architecture](docs/ARCHITECTURE.md#one-binary-separate-processes)

The copier counts the incoming bytes and compares their SHA-256 with a reread of the saved file. If you enable erasure, it saves the file and manifest to disk, then checks controller identity, readiness and flash sizes again. If the controller ID is missing or has changed, the flash sizes have changed or the controller is no longer ready, LogFalcon keeps the copy and skips erasure. [Copy and recovery design](docs/ARCHITECTURE.md#copy-and-recovery-ordering) · [Test this behaviour](internal/sync/transfer_test.go)

With Go 1.27, run `make build` for a native binary or `make test` for the race-enabled suite. The tests run without a Pi. [Contributing](CONTRIBUTING.md) · [Protocol fixtures](internal/msp/testdata/README.md) · [AI-assisted development](docs/AI_ASSISTED_DEVELOPMENT.md) · [Signed offline updates](docs/OFFLINE_UPDATES.md)

Maintained by [Eugene Prokudin](https://github.com/proeugene). [Issues](https://github.com/proeugene/logfalcon/issues) · [MIT licence](LICENSE) · [Provenance](docs/PROVENANCE.md)
