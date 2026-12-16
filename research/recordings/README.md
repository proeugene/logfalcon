# Offline recording timeline experiment

This Go package examines an immutable byte slice. Its CLI reads a regular
file or generates a synthetic dump and writes JSON to stdout. Neither uses
the appliance, serial port, storage service or network. No file is extracted,
modified or deleted. Keep the original dump and treat any output as private.

**Lenovo Codex container** — from the isolated research checkout root

```sh
go run ./research/recordings/cmd -demo
go run ./research/recordings/cmd /path/to/a/stable-copy.bbl
```

`recordings.Analyze(data)` returns a report and an error. A file with no
exact Product marker yields an empty list. The demo uses three candidates.
The first two have identical bytes, the third lacks its end event. Each
contains 12,000 synthetic samples spanning 11,999,000 microseconds.
`DemoRecording(1)`, `DemoRecording(2)` and `DemoRecording(3)` produce distinct
equal-length streams. Removing the final 13 bytes drops just the end event.

The CLI and demo use the shared [timeline parser](../../internal/recordinghealth).
The dashboard's experimental recording health page uses a smaller read-only
budget of 8 MiB, 32 candidates and 262,144 main samples across all candidates.
Only one dashboard scan runs at once. A clipped final candidate cannot be
classified as ended or interrupted from that read limit. The page also checks
declared fields and compares selected printable header values with the last
indexed header of the saved reference when available. These declarations do
not establish sensor function. No appliance process imports this research package.

## Reading the evidence

Candidates start at exact Product markers and extend to the next marker
or EOF. A damaged marker can hide a candidate and an embedded marker can
split one. Offsets start at zero. For an ended recording, `bytes` covers
Product through the terminating NUL, excluding any subsequent 00/FF padding.
For all other states it covers the entire candidate, including unparsed bytes.

| State | Interpretation |
| --- | --- |
| `ended` | The parser walked the supported frames to an end event at a frame boundary. Only padding followed. |
| `interrupted` | The bytes ran out before the parser reached a full end event. The cause is unknown. |
| `unsupported` | Version, cadence, field layout, GPS frame or other event exceeds this subset. |
| `malformed` | A declaration, frame or boundary violates the subset's assumptions. Valid resets or wraps can also land here. |
| `limited` | The header or sample budget was reached. |

Only ended candidates get a SHA-256 digest and participate in duplicate
matching. `duplicate_of` refers to the first earlier digest match, numbered
from one including all candidates. A digest describes bytes and cannot
identify a unique flight. No result establishes playability, completeness,
time airborne or copy integrity.

`samples` counts the continuous decoded prefix, even on an interrupted or
unsupported candidate. `timeline` holds at most the first 63 samples and the
last decoded sample. The final pair in a long preview may be far apart.
`span_us` is the difference between the last and first controller clocks
and appears only with at least two decoded samples. A plausible but erroneous
timestamp or missing bytes can escape structural checks. There is no search
for a later frame after a decoding failure.

## Supported data version 2 subset

* LF-terminated Product and header lines. Require I and P intervals with a
  positive integral ratio, at most 65535 each, and agreement with P ratio
  when declared. Require I names, signed flags, I/P predictors and I/P
  encodings of equal length. The first two fields are unsigned
  `loopIteration,time` with I predictors 0,0 and encodings 1,1.
* An I frame supplies absolute iteration and time, resetting both predictor
  history slots. P predictors are 6,2 with encodings 9,0. Infer iteration
  using the P interval. Add the signed zigzag second difference to twice
  the preceding time minus the one before it. Require strict time growth,
  32-bit bounds, scheduled keyframes and exact iteration steps.
* Other main fields have their widths checked only. Supported encodings are
  signed and unsigned variable bytes and negative 14-bit values (0, 1, 3).
  The parser checks canonical widths and predictor IDs, without interpreting
  sensor data. A declared five-field S layout with encodings 1,1,7,7,7
  can be skipped by consuming two variable integers and the tagged triple.
  Partial S declarations, conflicting Product lines and nonzero reserved
  bits in the four-bit triple selector are rejected.
* The only accepted event is E, byte 255, `End of log` and a NUL, following
  at least one main sample. Other events stop parsing. Many ordinary logs
  use grouped main fields or additional events and will be unsupported.

Inputs over 32 MiB or 256 candidates fail the entire call. Each candidate
has a 64 KiB header budget, 8192 bytes per line excluding LF, 256 main fields
and 1,048,576 main samples. The CLI checks size, identity and modification
time around reads. Use a private stable file because those checks cannot
exclude concurrent changes. The browser and CLI can hold multiple input
copies while loading.

## Coverage roadmap

1. Build a permissioned corpus with firmware revision, declared field sets,
   capture provenance and an independent viewer trace. Include ordinary
   mixed-frame files, multiple recordings, damaged headers and interrupted
   tails. Compare exact offsets, sample counts, clocks and stopping reasons.
2. Extend framing with isolated, bounded decoders for grouped main fields,
   then event variants and GPS/home frames. For each encoding, test all
   selectors, independent vectors, every truncation point and marker-like
   payloads. Preserve unsupported results until a layout is understood.
3. Model pauses, resumes, skipped frames and wraps as separate timeline
   segments. Require independent evidence before joining segments. Validate
   resource use on large files and review licensing before any integration.

The implementation and fixtures are independently authored from Betaflight
4.5.2 format facts in the [frame writer](https://github.com/betaflight/betaflight/blob/4.5.2/src/main/blackbox/blackbox.c),
[field definitions](https://github.com/betaflight/betaflight/blob/4.5.2/src/main/blackbox/blackbox_fielddefs.h),
[encoding descriptions](https://github.com/betaflight/betaflight/blob/4.5.2/src/main/blackbox/blackbox_encoding.c)
and [event IDs](https://github.com/betaflight/betaflight/blob/4.5.2/src/main/blackbox/blackbox.h).
No upstream implementation or controller capture is bundled. All checks
here are synthetic. Physical recordings and viewer compatibility remain untested.

**Lenovo Codex container** — from the isolated research checkout root

```sh
go test -race -cover ./internal/recordinghealth ./research/recordings/...
go vet ./research/recordings/...
golangci-lint run ./research/recordings/...
GOOS=js GOARCH=wasm go build ./research/recordings/...
go test -run '^$' -fuzz FuzzAnalyze -fuzztime 4s -parallel 2 ./research/recordings
```
