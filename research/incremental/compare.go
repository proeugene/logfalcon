// Package incremental compares complete offline snapshots. It has no device I/O.
package incremental

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
)

// Report counts input bytes once per snapshot, regardless of local hashing,
// comparison or output verification passes. All hypothetical counts exclude
// proof and protocol overhead.
type Report struct {
	Action                    string `json:"action"`
	Reason                    string `json:"reason"`
	OldBytes                  int    `json:"old_bytes"`
	CurrentBytes              int    `json:"current_bytes"`
	HypotheticalTransferBytes int    `json:"hypothetical_transfer_bytes"`
	HypotheticalSavedBytes    int    `json:"hypothetical_saved_bytes"`
	OldSHA256                 string `json:"old_sha256"`
	CurrentSHA256             string `json:"current_sha256"`
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Compare requires immutable inputs and exact, nonblank source identifiers
// for reuse. Even an identical result costs a full read of the current dump.
// The caller must independently check any known lengths and trusted hashes.
func Compare(old, current []byte, oldID, currentID string) Report {
	return decide(len(old), len(current), oldID, currentID, digest(old), digest(current), bytes.HasPrefix(current, old))
}

const window = 32 << 10

// CompareStreams reads both immutable snapshots up to their declared lengths.
// The caller must establish those lengths and check input stability. Short
// reads fail, even after a mismatch has ruled out all prefix reuse.
func CompareStreams(old, current io.Reader, oldBytes, currentBytes int, oldID, currentID string) (Report, error) {
	if oldBytes < 0 || currentBytes < 0 {
		return Report{}, errors.New("negative snapshot length")
	}
	a, b := make([]byte, window), make([]byte, window)
	ah, bh := sha256.New(), sha256.New()
	match := true
	for left, right := oldBytes, currentBytes; left > 0 || right > 0; {
		x, y := a[:min(left, window)], b[:min(right, window)]
		if _, err := io.ReadFull(old, x); err != nil {
			return Report{}, err
		}
		if _, err := io.ReadFull(current, y); err != nil {
			return Report{}, err
		}
		_, _ = ah.Write(x)
		_, _ = bh.Write(y)
		if !bytes.HasPrefix(y, x) {
			match = false
		}
		left -= len(x)
		right -= len(y)
	}
	return decide(oldBytes, currentBytes, oldID, currentID, hex.EncodeToString(ah.Sum(nil)), hex.EncodeToString(bh.Sum(nil)), match), nil
}

func decide(oldBytes, currentBytes int, oldID, currentID, oldDigest, currentDigest string, match bool) Report {
	r := Report{
		Action: "full", OldBytes: oldBytes, CurrentBytes: currentBytes,
		OldSHA256: oldDigest, CurrentSHA256: currentDigest,
		HypotheticalTransferBytes: currentBytes,
	}
	switch {
	case strings.TrimSpace(oldID) == "" || strings.TrimSpace(currentID) == "":
		r.Reason = "identity-unknown"
	case oldID != currentID:
		r.Reason = "identity-changed"
	case oldBytes == 0:
		r.Reason = "empty-base"
	case currentBytes < oldBytes:
		r.Reason = "shorter"
	case !match:
		r.Reason = "prefix-changed"
	default:
		r.HypotheticalSavedBytes = oldBytes
		r.HypotheticalTransferBytes -= oldBytes
		if currentBytes == oldBytes {
			r.Action, r.Reason = "identical", "unchanged"
		} else {
			r.Action, r.Reason = "append", "prefix-match"
		}
	}
	return r
}
