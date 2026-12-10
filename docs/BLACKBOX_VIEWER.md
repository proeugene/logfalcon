# Blackbox Viewer handover

This experimental workflow is part of the unreleased hardening candidate.
The `v0.5.0-beta.1` image does not include it.

## From a saved copy to Betaflight

1. After a completed copy choose **Use Blackbox Viewer**. You can also start from the Library, recording details or recording health.
2. Choose **Download original** and keep that file. It contains the whole saved flash dump, including padding and any other recordings. Wait for the download to finish before leaving LogFalcon Wi-Fi.
3. If available, expand **Choose individual recordings**. The last recording in file order appears first. This order cannot establish flight times. Download a single `.bbl` or tick several and choose **Download selected ZIP**. Unzip before opening a recording.
4. Use an installed viewer offline or reconnect to the internet and choose **Open Betaflight App**. Select **Blackbox Viewer** and choose the downloaded file. Look in Files → Downloads on iPhone or iPad, or Downloads on Android and desktop. Use a normal browser if the hotspot sign-in window interferes.

Betaflight's [Blackbox Explorer project](https://github.com/betaflight/blackbox-log-viewer) directs users to the maintained **Blackbox Viewer** tab in the [Betaflight App](https://app.betaflight.com/). The [2026.6 release notes](https://github.com/betaflight/betaflight.com/blob/master/docs/wiki/release/Betaflight-2026-6-Release-Notes.md) describe the integration. A previously installed standalone Explorer may also be useful where it supports the file. LogFalcon includes no third-party viewer or graphing engine.

## Privacy and optional sharing

The external link opens the app home page with no session parameters or referrer. It sends no recording. The handover page uses local assets and makes no automatic request to Betaflight. Its only saved preference is the device instructions you last expanded, in local browser storage when available. The downloads work without JavaScript.

**Prepare to share** can appear in a secure browser context with the necessary APIs. It downloads a bounded copy into browser memory, checks length and SHA-256 and asks the browser whether it can share that file. A separate **Share .bbl…** tap opens the system chooser. Choose a trusted destination. A log can contain identifying information. The browser may reject the file type or offer no suitable destination. The Pi's ordinary HTTP hotspot generally lacks [Web Share](https://developer.mozilla.org/en-US/docs/Web/API/Navigator/share). Use the download and file picker there.

## Interpreting the evidence

- Selection needs a complete saved Betaflight internal-flash file, a matching version 1 manifest, size and SHA-256, and supported frames from offset zero through every end event. Each single download and ZIP request checks the selection again. Extraction omits only the padding after each end event. No extracted copies are stored on the Pi.
- Checks cover at most 8 MiB, 32 candidates and 262,144 main samples per dump. Unsupported layouts and events, GPS frames, interruptions and ambiguous boundaries can prevent extraction even when another viewer can open the original. Keep the whole file. A checksum mismatch calls for investigation. Preserve the controller data.
- The recording check reports declared filtered and unfiltered gyro axes, motor and eRPM index coverage, detected gaps and end evidence. A declared channel can still contain unusable samples. Playback and flight duration remain unverified.
- Flash totals come from the controller's existing summary before collection. The optional time range needs confirmed retention, no erase attempt and a fully checked file. The last three recordings must be distinct with matching frame declarations and selected configuration, each spanning at least ten seconds and 101 samples. A gap above 100 ms or four times the mean interval disqualifies the estimate.
- Observed byte rates include padding. The lower estimate uses 80% of the free space at the fastest observed rate, the upper uses 90% at the slowest. Both round down to seconds. These margins are experimental assumptions. Later activity, different settings and changing compression rates can put actual time outside this range. The snapshot cannot tell you how much space is available now.

## Offline diagnostics

On the appliance, open **Settings → Appliance diagnostics**. The latest transfer status, available storage, temperature when readable and web service uptime are separate from evidence in the latest saved boot export. Historical USB, power or storage warnings can guide checks. An unplug can be normal. A missing export or missing warning leaves the history uncertain.

**Download report** generates a small JSON summary with fixed findings and measurements. It excludes raw logs, file paths, controller IDs, credentials and recording contents. Review it before sharing. The simulator does not expose appliance diagnostics.

## Verification still needed

Try the [viewer scenario](../cmd/logfalcon-sim/README.md) for a synthetic handover. Use real recordings and the exact candidate image to check playback in Betaflight, phone file selection, hotspot behaviour, memory use and forecast accuracy. All estimates are advisory. None of the viewer, diagnostic or forecast results authorises erasure or changes collection policy.
