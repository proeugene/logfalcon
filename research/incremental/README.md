# Offline incremental copy experiment

**Every run reads the entire current dump.** This experiment checks whether an
older file can provide an exact prefix for reconstructing a second, complete
snapshot. It uses only local files and the Go standard library. It has no
serial, controller, configuration, deletion of recordings or erase path.
The appliance does not call it.

## Try a synthetic pair

**Lenovo Codex container** — from the research checkout root with Go 1.27.4

```sh
d=$(mktemp -d)
printf abc > "$d/old"
printf abcde > "$d/now"
go run ./research/incremental/cmd -dir "$d" \
  -old old -old-id fixture -old-bytes 3 \
  -current now -current-id fixture -current-bytes 5 -out rebuilt
cmp "$d/now" "$d/rebuilt"
```

The JSON result reports `append` and both SHA-256 digests. Comparison reads 3 old
bytes and 5 current bytes. Reconstruction reads 3 old bytes again and 2 current
tail bytes, then writes and rereads all 5 output bytes. Only a
hypothetical source able to prove the prefix could send 2 payload bytes and
save 3. The model excludes proof, handshake and other protocol costs.
`old_bytes` and `current_bytes` count snapshot sizes once, regardless of the
number of file reads. No transport speedup was measured.

For local dumps, supply two **immutable copies** in a private, trusted
directory on a filesystem supporting hard links and directory sync. Give
simple filenames under `-dir`, including a new name for `-out`. Only regular
inputs up to 64 MiB each are accepted. The CLI keeps both handles open and
compares through two 32 KiB buffers. Use
`-old-sha256` and `-current-sha256` for independently recorded hex digests,
and set the expected byte counts when known. Any mismatch stops publication.
Without those checks, an already truncated or corrupt dump can look like a
legitimate snapshot. The CLI checks file identity, size and modification time
around reads, but cannot freeze concurrent writes. Use the same nonblank ID
only for a known common source. Caller-supplied IDs do not authenticate it.

## Decisions

The portable `incremental.Compare(old, current, oldID, currentID)` function
hashes both slices and compares every byte of a candidate prefix. It accepts
opaque binary data, including empty snapshots. It cannot establish why the
bytes changed, validate a recording or distinguish a reset followed by an
identical rewrite.

| Observation | Action | Bytes written to new output |
| --- | --- | --- |
| Known matching IDs, nonempty old dump, exact prefix, growth | `append` | Old dump then current suffix |
| Same conditions, equal length | `identical` | Old dump |
| Missing or different identity, empty base, shrink, or any prefix change | `full` | Entire current dump |

A future transfer shortcut would need a trustworthy proof covering **all**
prior bytes, their exact length and source identity, tied to the same stable
snapshot as the tail. No such controller capability is assumed here.
Matching length, headers or sampled windows alone cannot rule out an
intervening change. A test changes one unsampled byte while three windows
remain identical. The full comparison rejects reuse.

The CLI uses `CompareStreams` with measured lengths. The slice API remains
available to the browser demo. Both use the same decision rules. The streaming
comparison hashes both inputs completely, even after an earlier mismatch,
and rejects short reads. Reconstruction rereads exact ranges through the same
open file handles. The CLI checks input identity, length and modification time
again before publication.

The CLI writes a unique mode-0600 partial file, syncs it, rereads the exact
length and checks SHA-256 against the current snapshot. A hard link publishes
the checked file without replacing an existing path. It removes its temporary
link and syncs the directory. Failed attempts can leave partial evidence.
Failures after linking can leave the final name too. Inspect it before a
retry, use a fresh output name, and keep the original inputs. There is no
resume, automatic cleanup of failed attempts or power-loss guarantee.

## Checks

**Lenovo Codex container** — from the research checkout root

```sh
go test -race -cover ./research/incremental/...
go vet ./research/incremental/...
golangci-lint run ./research/incremental/...
GOOS=js GOARCH=wasm go build ./research/incremental
go test -run '^$' -bench '^BenchmarkCompare' -benchmem -benchtime=3x ./research/incremental
go test -run '^$' -bench '^BenchmarkReconstruct$' -benchmem -benchtime=3x ./research/incremental/cmd
```

On Linux AMD64 with Go 1.27.4, a three-iteration run used a 4 MiB base
and 5 MiB current snapshot. Fixture preparation is outside the timed loop.

| Operation | Allocated bytes per operation | Allocations per operation |
| --- | ---: | ---: |
| Streaming comparison using memory-backed readers | 65,952 | 10 |
| CLI run with files, verification, publication and test output removal | 205,090 | 131 |

These are cumulative Go heap allocations. They vary between runs and exclude
process startup, the OS file cache and peak resident memory. The slice
benchmark assumes both inputs are already in memory. The former CLI allocated
9 MiB just to hold these two inputs.

The tradeoff is another full output-length read from the inputs. In the
append example the CLI reads 9 MiB to compare, rereads 4 MiB of base and
1 MiB of suffix to reconstruct, writes 5 MiB and reads 5 MiB back to verify.
That totals **19 MiB read and 5 MiB written** at the application level.
The operating system may satisfy repeated reads from cache. This experiment
does not measure serial traffic or Pi performance.
