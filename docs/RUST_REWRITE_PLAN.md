# LogFalcon in Rust — feasibility and decision plan

**Revised proposal · 10 December 2026 · Keep Go for the appliance**

The independent review changes the order of work. First resolve the Go
reliability questions below and measure the same image on the Zero W and
Zero 2 W. Try the smallest targeted Go improvement. Only consider Rust
if a reproducible problem remains and there is a credible reason that
changing the implementation language could solve it. **No Rust work is
scheduled.** The architecture below is a conditional design.

## Before using Go as the reference

These observations concern the current working tree. The two temporary
regression probes used isolated files on Linux. They demonstrate software
behaviour only. None of these issues has been fixed by this proposal.

| Finding and evidence | Proposed acceptance test or decision |
| --- | --- |
| **Unknown controller ID.** The existing [fake-controller test](../internal/sync/transfer_test.go) passes with an oversized UID, identity `unknown` and one opted-in erase command. | Preserve collection. Propose withholding automatic erase unless a fresh valid UID matches the original. Test unavailable, changed and matching identities. This changes current policy and still cannot detect every same-length content change. |
| **Contradictory evidence.** With completion true and attempted false, a temporary test of [Recordings](../internal/web/templates.go) and [Library](../internal/storage/library.go) produced “FC erased” and “Outcome unknown” for the same saved copy. | Give all views one evidence rule. Test conflicting flags, duplicate keys and older manifests. Missing or contradictory proof must never imply confirmed erase. Keep readable originals available for investigation. |
| **Stale completion.** A temporary test ran the [collector CLI](../cmd/logfalcon/main.go) with a rejected config after a prior success. The shared status reader returned the same completed transfer. | Test a new connection through the normal service path. A rejected start must be distinguishable from the prior result without disturbing a live collector. Confirm the dashboard and LED on hardware. |
| **Dry run and cleanup.** The documented dry run prevents controller erase. Separately enabled low-space cleanup can still delete Pi copies. A star does not protect a file. | Decide whether to change the flag or add a separate evaluation mode. Specify cleanup eligibility for uncertain outcomes and how older editors preserve future note fields. Disable both destructive options for baseline work regardless of the flag. |

Capture current behaviour and desired outcomes separately. Keep the cases
as permanent regressions when the fixes are implemented. Resolve the first
three items before treating an image as a field-test reference. Avoid a
general refactor while doing this work.

## What would justify a rewrite?

Go already delivers a single appliance executable, a working simulator and
a substantial regression suite. Its stripped ARM6 build was 9,568,416 bytes
in the [December checks](../DEVELOPMENT_TESTING.md#9-december-2026-hardening-candidate).
Peak RAM use still needs measuring on the Pi. There is no Rust build or
paired hardware comparison yet.

Rust could make invalid state transitions harder to express, reduce peak
memory or simplify bounded parsing. USB throughput, controller firmware,
SD writes and hotspot startup may dominate the pilot's wait. A rewrite also
creates a second release pipeline and a period of maintaining two products.
Choose the workload from measurements. Estimate the largest benefit possible
by measuring the component at the time of the combined appliance peak. If
eliminating its entire cost would barely change pilot experience, stop there.

| Observed constraint | First Go comparison | Possible Rust experiment if the problem persists |
| --- | --- | --- |
| CPU or writes during transfer | Measure per-exchange debug logging versus aggregate metrics, receive-buffer reuse and queued reply bytes. Keep error evidence. | A serial reader or minimal collector if CPU or allocations dominate. |
| High memory during browsing | Measure library enumeration, active downloads, live scan buffers and concurrent requests together. Try a shared budget. | The one operation causing the peak. |
| Expensive recording analysis | Profile supported real files and synthetic boundaries. Bound working memory and compare results. | An offline parser with the same corpus and extraction hashes. |
| Update-time pressure | Measure peak verification and rollback memory and try bounded reads. | An isolated package reader with test keys and no activation. |
| Controller, SD, radio or power limitation | Address the device or OS issue and retest. | None unless new evidence implicates application code. |

These are hypotheses. For example, an 8 MiB copy with full 4 KiB replies
means 2,048 exchanges. Two debug events per exchange would give about 4,096
events before filtering. Measure journal bytes and block writes separately.

### Decision after a justified experiment

| Decision after the prototype | Evidence |
| --- | --- |
| Continue towards a full appliance | All mandatory behaviours pass, the hardware comparison meets the agreed goal, and a credible update and rollback route exists. |
| Keep Rust as an offline tool | Recording analysis benefits, but the appliance shows little gain or deployment is disproportionate. Exchange files, avoiding a mixed-language runtime on the Pi. |
| Stay with Go | Results are inconclusive, the bottleneck is elsewhere, or the team cannot maintain the new build and recovery paths. Keep the reusable fixtures and measurements. |

## 1. Establish a repeatable Go reference

Use the **full hardening candidate** as the reference, including the
simulator, tests and research fixtures. Both the original base `bbfcf6a`
and the older `v0.5.0-beta.1` tag omit features. Before implementation,
record a private source snapshot and hashes, toolchain, configuration and
fixture versions. Exclude local secrets, binaries and personal recordings.
Use the same reference throughout each comparison.

Start from the [pilot guide](guide.html), [project status](../PROJECT_STATUS.md),
[architecture](ARCHITECTURE.md), [update contract](OFFLINE_UPDATES.md) and
[service definitions](../system/). Exercise the Go application as a reference
and write language-independent cases with inputs, user-visible results,
permitted side effects and forbidden outcomes. Consult Go tests for edge cases.
If observed behaviour conflicts with a documented safety rule, record the
discrepancy and resolve it before copying that behaviour.

Keep two compatibility levels explicit.

- **Exact where data matters.** Original and extracted recording bytes,
  checksums, protocol replies, file names and paths used by other services,
  lock semantics, CLI flags, exit outcomes, on-card schemas and interpretation
  of absent fields. Keep old timestamps, unknown outcomes and unrecognised
  metadata intact. Never rewrite an existing card just to open it.
- **Equivalent where presentation varies.** Pilot actions, warnings, LED
  patterns, HTTP routes, status and error meanings, ZIP entries and browser
  workflows. Compare decoded JSON and unzipped contents. Normalise only
  declared differences such as generated IDs, clocks and ZIP timestamps.
  Preserve links between generated IDs, sessions and downloads.

Use the existing artwork, HTML/CSS and browser behaviour where practical.
Extract the user interface from the Go templates and feed it Rust view models.
Keep systemd, udev, shell helpers and pi-gen unless a compatibility test shows
a reason to change them. A fresh implementation can reuse these assets and
the project's own test vectors. Track licences and [fixture provenance](../internal/msp/testdata/README.md).

## 2. Conditional Rust architecture

Use a Cargo workspace with one deployed application, separate process modes
and separate maintainer tools. Begin with modules. Split out libraries when
they have another consumer or need an enforceable dependency boundary.

| Component | Ownership and responsibilities |
| --- | --- |
| Appliance entry point | Preserve the installed command paths, service flags, version and source identity. Dispatch one role per process. Keep the separately installed recovery executable and its existing privilege boundary. |
| Collection | One blocking worker owns the serial port. A protocol module handles bounded MSP framing, retries and identity checks. The workflow owns deadlines, cancellation, transfer locks and the final outcome. |
| Storage and shared state | Directory-relative operations under an opened storage root, session locks, durable publication, metadata, annotations, shared status and crash recovery. Preserve file and directory sync ordering. |
| Recording analysis | Pure bounded parsing of immutable bytes, comparisons, health, capacity estimates and extraction. Shared with the offline inspector. No ability to authorise erase or cleanup. |
| Dashboard | An unprivileged HTTP process with embedded assets, bounded concurrency and streaming downloads. Isolate blocking disk and decoder work from request handling. Retain polling, events, health, captive probes and form protections. |
| Device services | Settings and boot changes share one lock and undo journal. Keep LED ownership, idle shutdown, diagnostic collection and redacted exports separate from the copy process. |
| Update and recovery | Keep package verification and activation separate from the browser. Preserve reviewed package identity, trusted keys, rollback, post-install health and reboot confirmation. |
| Developer tools | Keep the Go simulator, inspector, diagnostics analyser and package builder usable during migration. Retain them as long as they serve the project. Replace a tool only for an independent benefit. Research prototypes stay outside the appliance. |

### Model the difference between a saved copy and an erase result

A proposed Rust API consumes each stage as it advances.

```text
PartialCopy → VerifiedCopy → PublishedCopy
                                  ├─ retained
                                  ├─ erase skipped, reason recorded
                                  └─ erase attempt recorded → confirmed empty or unconfirmed
```

Only the storage layer can construct a published copy, after exact length,
a matching reread, durable file and manifest publication. An erase request
also needs explicit opt-in, a live lock, healthy status, unchanged saved
evidence, a fresh matching controller ID under the proposed policy,
matching flash capacity and used size, controller readiness,
and a run outside dry-run mode. Record the attempt before dispatch.
A lost reply leaves an uncertain outcome even if the saved copy is sound.
A later error must remain visible. Types cannot prove that hardware or
storage stayed unchanged, so retain the live checks.

Do not depend on destructor execution for correctness after process death.
Test forced stops between every durable step. Keep the process-level deadline
fallback for a blocked serial driver and make interrupted work recoverable
from disk by the next process.

### How to test the Go executable independently

Use a repeatable serial peer that can feed the same scripted responses to
the Go CLI through a pseudo-terminal and later to any Rust collector.
The current [simulator](../internal/simulator/simulator.go)
injects its peer into the Go collector in-process. It needs a small adapter
before an external Rust process can use it. Keep fixed protocol vectors as
an independent check so two implementations cannot pass by sharing a mistake.
Capture exit status, requested offsets, status transitions, files and hashes
for each run. Use a fresh storage root and runtime directory for each side.
If a collector prototype is justified, point a test instance of the Go
dashboard at the Rust output. Later repeat with the Rust dashboard reading existing Go sessions when that is available.

## 3. Deployment checks if Rust is justified

| Existing build label | Rust target to evaluate | Where to run it |
| --- | --- | --- |
| `arm6` | `arm-unknown-linux-gnueabihf` | Zero W and Zero 2 W on the same 32-bit image |
| `arm64` | `aarch64-unknown-linux-gnu` | Zero 2 W with a 64-bit OS |
| `amd64` | `x86_64-unknown-linux-gnu` | Lenovo development, CI and Linux tools |

The [Rust target table](https://doc.rust-lang.org/rustc/platform-support.html)
lists ARMv6 hard-float Linux as Tier 2. The [Arm Linux target notes](https://doc.rust-lang.org/rustc/platform-support/arm-linux.html)
describe the architecture and cross-linker requirements. Match the linker,
C library and native dependencies to the Pi image. Record the sysroot, startup objects, loader and required library symbol
versions. Check all linked objects for ARMv6 compatibility and repeat the
installed-binary smoke test after dependency upgrades. An ARMv7 build or a test only on a Zero 2 W can
miss failures on the original Zero W.

Pin the stable compiler and lockfile for the experiment. Build a small
executable with just the dependencies needed for the selected experiment.
Check binary size, dynamic libraries, cold start and device access on a spare
card. Exercise the maintainer tools on macOS if that workflow is retained.
Choose libraries after this test, documenting licences and native requirements.

### The existing updater cannot install an ordinary Rust executable

The current [package verifier](../internal/update/package.go) reads Go build
information, including architecture and the linker values for version and
commit. A valid signature on a Rust binary alone will still fail this check.
The installed worker controls the first upgrade.

1. Use a distinct experimental image on spare cards first. Preserve the
   original Go card and a verified backup. Never run both collectors on the
   same port or let two versions write the same live data.
2. For existing cards, decide between a documented fresh-card migration and
   a transitional Go release. If in-place upgrades are required, first ship
   a Go verifier capable of reading both old packages and a new versioned
   format with independently checked, language-neutral executable identity.
3. Bind version, source revision, target ABI and payload digest to signed
   metadata. Verify the executable identity and ABI before activation and
   compare the running application's identity after restart. Retain the
   existing key policy, anti-downgrade checks and separate recovery worker.
4. Test old Go → transitional Go → Rust, interrupted activation, failed
   health checks, recovery to the previous working version and subsequent
   Rust upgrades. Keep schemas readable by the rollback version. Test newer
   metadata with older readers and writers before allowing a shared card.

## 4. Delivery sequence

| Stage | Deliverable | Decision |
| --- | --- | --- |
| 0. Reference | Snapshot, outcome rules, independent Go test peer and repeatable workloads. Record the reliability cases above and verify their fixes separately. | Can a failed run be distinguished from a saved file and an earlier success? |
| 1. Go baseline | Build and inspect a single identified image. Exercise the [physical checklist](../DEVELOPMENT_TESTING.md#physical-acceptance--exact-image-required) on both boards. Obtain one independent pilot's feedback. | Is there a material product limitation? If no, finish the Go release work. |
| 2. Improved Go | Address only the measured cause and repeat the same trials. | If the requirement is met, stop. If evidence points to a language-sensitive cost, specify a time-limited experiment and review it before writing Rust. |
| 3. Feasibility | Test the deployment matrix and build only the affected operation. For a collector, cover the necessary config subset, protocol vectors, recording bytes, manifest and status. Use isolated storage. Omit erase and cleanup. | Can the prototype meet its contract on the original Zero W with maintainable dependencies? |
| 4. Comparison | Compare the Rust experiment with improved Go under the same load on both boards. | Stop if benefit is negligible, uncertain or limited to a synthetic case. A useful offline tool may be the entire outcome. |
| 5. Conditional production work | Expand card compatibility before touching existing data. Complete storage, recovery, dashboard, recording review, device services, upgrades and packaging. | Require agreed parity, rollback, exact-image acceptance on both boards, independent pilot review and the [release checklist](../RELEASE_CHECKLIST.md). |

**Image construction risk.** This linked checkout has a Git pointer outside
the directory that [the Docker builder](../pi-gen/build.sh) mounts at
`/source`. The builder queries Git inside the container. Check that it can
resolve the actual commit, version and dirty state before the long build.
Docker was unavailable here, so this remains a predicted failure. Prefer a
self-contained verified checkout or validated host metadata. Do not silently
drop untracked inputs or label a modified tree clean.

**Effort context.** The independent review estimated 3–8 person-weeks for
the Go reference and targeted improvements, another 4–10 for Rust feasibility
and 28–59 total through parity, plus 3–8 for comprehensive in-place migration.
The total includes the reference and feasibility work. These are rough
estimates, dependent on hardware access and the scope of migration.

## 5. Minimum comparison suite

| Scenario | Required observation |
| --- | --- |
| Known flash, repeat, then append | Exact file length and SHA-256, unique session per collection, correct reference and new headers, controller data retained. |
| Empty, busy, unsupported or invalid | Distinct results. No false success, invented saved file or erase. Keep iNav, controller SD, ArduPilot and compressed reads outside supported collection. |
| Short reply, bad offset, stall, disconnect or process kill | Bounded retry or failure, partial evidence retained, stale success suppressed, new attempt starts fresh. |
| Low disk, failed sync, corrupt status, changed flash or failed manifest | No unsafe deletion or erase. A failed publication cannot become a completed transfer. |
| Legacy and damaged cards | Read old manifests without inventing retention. Reject ambiguous metadata. Preserve unreadable notes, incomplete journals and existing credentials. |
| Library and Viewer | Match per-page versus cross-page selections, ZIP contents, extraction boundaries, named groups, estimates and unsupported results. A missing end event cannot become confirmed playback. |
| Restart and update failures | Settings undo remains retryable, service locks exclude incompatible operations, LED and dashboard agree, reboot reminders survive until confirmed. |

### How to measure and decide

Keep three labelled results. G0 is the identified Go baseline after the
reliability decisions. G1 is the same candidate with a measured improvement.
R1 exists only if the team authorises a targeted Rust experiment. Compare
G0 with G1 and **R1 with G1**. Give each changed image its own identity.

- On each board match the OS, cable, power, card class, controller data and
  settings. Separate provisioning, normal boot and recovery boot. Alternate
  trial order. Start with five cold boots and ten paired transfers per
  workload. Add pairs near a decision threshold, initially aiming for 30.
  Keep raw observations, paired differences, ranges and uncertainty. Ten
  observations cannot establish reliable tail latency.
- Include small and large dumps, a 1,000-copy library, a download during
  collection and deliberate interruptions. Measure time to dashboard and
  durable save, CPU, energy per operation, block writes and the combined
  memory peak across active services. Sample the services together. Adding
  their individual high-water marks can invent a peak that never occurred.
- Require zero unexplained byte differences, false successes or unintended
  destructive actions. Choose one meaningful improvement and guard against
  regressions on both boards. Record available memory and pilot waiting time
  before agreeing numerical thresholds. An external hardware bottleneck or
  equivalent Go improvement ends the Rust investigation.

The review suggested testing **both 20% and 16 MiB** lower combined peak
memory, or removal of a reproduced resource failure. An energy-led trial
could instead target 10% lower measured energy. A proposed median collection
slowdown limit is the smaller of 5% and three seconds, with no material
increase in stalls or card writes. These examples are provisional. Set
criteria after measuring normal variation and before comparing alternatives.

## Prompt for the next task — establish the Go reference

> Work in an isolated copy of the verified hardening snapshot including
> any subsequent local source changes. Preserve the original checkout. Read the
> project instructions, test record, service definitions and this plan.
> Record hashes, configuration, toolchain and fixture identities. Exclude
> private data. Establish the expected and observed results for the four
> reliability findings above. Keep policy decisions separate from test results.
>
> Use Go and temporary directories to drive the real collector through a
> pseudo-terminal with a scripted peer and independent MSP fixtures. Reject
> every erase request and disable cleanup. Cover repeat, append, changed
> bytes, interruption, malformed metadata and blocked start. Capture requests,
> status transitions, exit results, created files, hashes and manifest facts.
> Verify the outputs independently, including the difference between a saved
> copy and successful completion.
>
> Benchmark serial allocation, journal volume, verification, dashboard and
> Library requests, recording analysis and concurrent downloads. Check the
> linked-worktree build assumptions. Provide a repeatable physical procedure
> and mark unmeasured Pi results pending. Rank observed limits separately
> from hypotheses. Stop for review. Do not change production policy, install
> on live hardware, implement Rust, sign, commit, push or publish.
