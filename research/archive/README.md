# Offline snapshot archive experiment

How much space could we save **after reading every byte of every dump**?
This Go tool packs local files into a new archive. It shares identical 64 KiB
blocks across and within snapshots, including exact short final blocks. Every
input keeps its own position, name, byte count and SHA-256, even on a repeat.
The archive preserves opaque bytes, including empty files, partial recordings
and interrupted tails. It cannot tell whether an input was already damaged.
Compare the reported lengths and digests against independent records.

The tool never contacts a controller, changes collection, authorizes erase,
or deletes originals. Keep independent copies. This experimental format
has no migration, repair or power-loss guarantee.

## Try it

**Lenovo Codex container** — from the checkout root, with Go 1.27.4

```sh
d=$(mktemp -d)
head -c 131209 /dev/urandom > "$d/first"
cat "$d/first" "$d/first" > "$d/longer"
go run ./research/archive/cmd -dir "$d" pack all.lfa first first longer
go run ./research/archive/cmd -dir "$d" verify all.lfa
go run ./research/archive/cmd -dir "$d" restore all.lfa copy 3
cmp "$d/longer" "$d/copy"
go run ./research/archive/cmd -dir "$d" compact all.lfa kept.lfa 3 1
go run ./research/archive/cmd -dir "$d" restore kept.lfa again 2
cmp "$d/first" "$d/again"
```

Use a private, trusted directory and immutable regular files. Pass simple
filenames directly under that directory. Operations use an open directory
handle and reject symlinks and existing output names. Snapshots are numbered
from **1** in input order. Restore always needs a new explicit filename.
Compact takes distinct indices in the desired output order, verifies the
entire source, then writes and verifies a fresh archive containing only
the selected snapshots and their reachable blocks. The source stays in
place. Keeping every snapshot saves no space. Budget for both archives
and any restored files. No in-place garbage collection occurs.

New files are written under random mode-0600 partial names, synced and
reread before publication by hard link. The temporary link is removed on
success and the directory synced. Use a filesystem supporting those
operations. Failure may leave a partial file or, after linking, a final
name. Inspect both and retry with a fresh name. File identity, length
and modification checks cannot freeze concurrent writes.

## Measurements

**Lenovo Codex container** — reproduce the synthetic checks from the checkout root

```sh
go test -v -run '^TestMeasurements$' ./research/archive
go test -race -cover ./research/archive/...
go vet ./research/archive/...
golangci-lint run ./research/archive/...
```

The test uses deterministic pseudorandom bytes. Base is 4 MiB + 137 bytes.
Long adds 1 MiB. Changed flips one byte of Long. Short keeps its first
3 MiB + 89 bytes. Each row packs a fresh archive. All figures are bytes.

| Inputs | Logical | Unique payload | Metadata | Stored | Saved |
| --- | ---: | ---: | ---: | ---: | ---: |
| Base | 4,194,441 | 4,194,441 | 4,537 | 4,198,978 | −4,537 |
| Base twice | 8,388,882 | 4,194,441 | 9,011 | 4,203,452 | 4,185,430 |
| Base + Long | 9,437,458 | 5,243,154 | 10,085 | 5,253,239 | 4,184,219 |
| Long + Changed | 10,486,034 | 5,308,553 | 11,159 | 5,319,712 | 5,166,322 |
| Long + Short | 8,388,834 | 5,243,106 | 9,014 | 5,252,120 | 3,136,714 |

Saved equals the sum of input lengths minus actual archive file length.
Metadata includes the entire index and trailer. The comparison excludes
filesystem allocation, original files, temporary files and directory entries.
Retaining the originals consumes additional space. No transfer, Pi or SD
card performance was measured.

## Design and limits

[Incremental copying](../incremental/README.md) compares a complete prefix
from a known common source and writes a standalone file. This experiment
reuses matching blocks anywhere after full reads, even after earlier bytes
change or a snapshot shrinks. Matching content establishes no device or
flight identity. Appending replaces the previous partial block, so the growth
example shares exactly 4 MiB. Insertions can shift every subsequent block.
Smaller blocks would reduce boundary waste and increase index size. Shared
data also concentrates risk. Damage to one block can affect many snapshots.
Verification fails closed for the whole archive, even on selective restore.

Version 1 stores unique blocks in first-seen order, then a compact Go JSON
index, its eight-byte big-endian length and the index SHA-256. Each ordered
block list and snapshot size determine the offsets and final block length.
Verification checks the index checksum and encoding, bounds, exact file
length, every referenced block digest and every reconstructed snapshot
digest. These checks detect corruption. Anyone able to rewrite the archive
can replace the checksums too. Names and data are unencrypted.

The implementation streams payloads with a 64 KiB buffer and keeps the
bounded index and block map in memory. Limits are 256 inputs, 64 MiB each,
1 GiB logical total, 255 bytes per filename and 2 MiB of index. Verification
reads the full logical contents, including repeats. Compaction and restore
read the selected bytes again and check the saved output before publication.
