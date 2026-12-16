# Inspect an offline Blackbox dump

Use a stable local copy of a dump and keep the original. This experimental Go
tool runs separately from the appliance. It has no controller access and makes
no collection, verification or erase decisions.

**Lenovo Codex container** (from the repository root, using your own paths)

```sh
go run ./cmd/logfalcon-inspect raw_flash.bbl
go run ./cmd/logfalcon-inspect -json raw_flash.bbl
go run ./cmd/logfalcon-inspect -compare previous.bbl raw_flash.bbl
go run ./cmd/logfalcon-inspect -extract 2 -out recording-2.bbl raw_flash.bbl
```

Numbers start at 1 in file order, including interrupted candidates. All byte
ranges start at zero and exclude the upper bound. The candidate limit is the
next Product marker or EOF. An extract ends immediately after the first full
log-end event including its NUL byte. Padding stays in the original. JSON also
includes available craft, controller time and gyro metadata. The optional
firmware revision is a header declaration, limited to 128 printable ASCII bytes.
Repeated firmware, craft or start-time declarations leave that value unknown.
Treat these details as private.

| Evidence | Interpretation |
| --- | --- |
| `end_marker_found` | A supported initial I sample and one matching end signature with only 00/FF padding after it allow extraction. |
| `missing_end` | The initial sample was readable. The end may be truncated or absent. |
| `header_only` | The inspected prefix contains no apparent frame bytes after the header. |
| `ambiguous_end` | Repeated end signatures or unexpected trailing bytes. |
| `ambiguous_header`, `unsupported_header` | Incomplete, unsupported or conflicting declarations. |
| `unrecognized_body`, `ambiguous_initial_i` | No supported leading I sample, including logs beginning with slow frames. |
| `ambiguous_i_sequence` | A subsequent leading I frame has an invalid or incomplete field layout. |
| `nonmonotonic_i_sequence` | Time or iteration stalled or decreased. Wrap, reset and corruption cannot be distinguished. |

## Compare recordings

Within one dump, `duplicate_of` points to the first earlier matching candidate.
With `-compare previous.bbl`, `match_in_reference` points to the first match in
the previous file. The JSON field `reference_sha256` identifies that entire
file. Only extractable candidates participate. Matches require the same length
and SHA-256 from Product through the end event, including all headers and
frame bytes. Bytes before Product and padding after the event are ignored.
A changed byte prevents a match even when names, timestamps and samples agree.
Absence of a match cannot establish that a flight is new.

## Read sample evidence

`initial_i_sample` gives the first observed loop iteration and controller
clock in microseconds. A single sample cannot establish elapsed time.
`initial_i_span` appears only for two or more consecutive leading I frames
with strictly increasing counters. It gives the sample count and last sample,
plus the differences between endpoints in microseconds and loop iterations.
For example, samples at iterations 2 and 10 with clock readings 300 and 1300
span 8 loop increments and 1000 microseconds. This says nothing about total
flight duration, sample continuity between the endpoints or time in the air.

The `stop` value describes what followed those samples.

| Stop | Meaning |
| --- | --- |
| `end_event` | The end signature immediately followed the sampled sequence. |
| `missing_end` | The candidate ran out of bytes without the end event. |
| `other_frame` | Another frame tag was reached. Its payload was not interpreted. |
| `limit` | The 32-sample inspection budget was reached with another I tag present. |

The inspector never hunts through unparsed data for a later I tag. Many dumps
interleave other frame types and will have no span. A malformed or decreasing
sequence within the sampled frames suppresses the span and blocks extraction.

## Limits and extraction

Only exact Product markers are counted. A damaged marker can hide a recording.
The scanner stops with an error above 256 candidates. Per candidate it retains
at most 64 KiB of header plus 40,993 bytes of lookahead, with 8192-byte header lines.
It expects data version 2 and up to 256 I fields encoded as 0, 1 or 3. It checks
variable-byte widths and the next frame tag when present. Only loop
iteration and controller time are interpreted. Their predictors must both be
zero and the corresponding signed flags must be zero when declared.
Later frames can be corrupt, and embedded signatures can mislead the scanner.
Neither marker evidence nor SHA-256 proves a complete or playable flight.

Extraction rereads the selected range, compares its SHA-256 with the inspection
pass and links a private temporary file into place without overwriting an
existing path. Choose a trusted destination on a filesystem supporting hard
links. FAT destinations fail safely. Review derived files separately in a viewer.

The synthetic tests and independent Go implementation use format facts from
Betaflight 4.5.2 [header and frame writer](https://github.com/betaflight/betaflight/blob/4.5.2/src/main/blackbox/blackbox.c),
[event identifiers](https://github.com/betaflight/betaflight/blob/4.5.2/src/main/blackbox/blackbox.h)
and [field encodings](https://github.com/betaflight/betaflight/blob/4.5.2/src/main/blackbox/blackbox_fielddefs.h).
No firmware implementation or controller capture is included. Physical dumps
and viewer compatibility remain untested.
