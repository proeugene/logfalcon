// Package demo connects the offline experiments to a fixed synthetic dataset.
// Nothing here opens a device, accepts an uploaded file or writes appliance state.
package demo

import (
	"errors"

	"github.com/proeugene/logfalcon/research/incremental"
	"github.com/proeugene/logfalcon/research/recordings"
)

type Result struct {
	ID            string `json:"id"`
	Bytes         int    `json:"bytes"`
	ReadBytes     int    `json:"readBytes"`
	PreviousBytes int    `json:"previousBytes"`
	ReusedBytes   int    `json:"reusedBytes"`
	Decision      string `json:"decision"`
	Explanation   string `json:"explanation"`
	Success       bool   `json:"success"`
	Recordings    []Row  `json:"recordings"`
	Download      []byte `json:"-"`
}

type Row struct {
	Number          int    `json:"number"`
	Start           int    `json:"start"`
	Bytes           int    `json:"bytes"`
	Samples         int    `json:"samples"`
	SpanUS          uint64 `json:"spanUS"`
	Complete        bool   `json:"complete"`
	DuplicateOf     int    `json:"duplicateOf"`
	MatchesPrevious int    `json:"matchesPrevious"`
	Reason          string `json:"reason"`
}

// Run is a stateless scenario replay. Every result uses fresh buffers so a
// browser download or a previous scenario cannot modify the next run.
func Run(id string) (Result, error) {
	var prior, source []byte
	switch id {
	case "copy", "interrupted":
		source = recordings.DemoRecording(1)
	case "append", "repeat", "changed":
		prior = recordings.DemoRecording(1)
		seed := 1
		if id == "changed" {
			seed = 3
		}
		source = recordings.DemoRecording(seed)
		if id != "repeat" {
			source = append(source, recordings.DemoRecording(2)...)
		}
	case "truncated":
		raw := recordings.DemoRecording(2)
		// Remove the synthetic E log-end event, including its NUL terminator.
		source = raw[:len(raw)-len("E\xffEnd of log\x00")]
	default:
		return Result{}, errors.New("unknown demo scenario")
	}
	result := Result{ID: id, Bytes: len(source), PreviousBytes: len(prior), Recordings: []Row{}}
	if id == "interrupted" {
		result.ReadBytes = len(source) / 2
		result.Decision = "Copy interrupted"
		result.Explanation = "The simulated connection stopped halfway. No complete copy is available. Retry from the beginning."
		return result, nil
	}
	const device = "synthetic-01"
	plan := incremental.Compare(prior, source, device, device)
	result.ReadBytes = plan.CurrentBytes
	result.ReusedBytes = plan.HypotheticalSavedBytes
	switch plan.Action {
	case "identical":
		result.Decision = "Identical bytes"
		result.Explanation = "Every byte matches the previous dump. A trusted proof of unchanged data would be needed to skip the read."
	case "append":
		result.Decision = "Earlier bytes match"
		result.Explanation = "The previous dump matches the start of this one. Reading only the added bytes would require a trusted proof of that match."
	case "full":
		result.Decision = "Full copy"
		result.Explanation = "There is no previous dump to compare. Every source byte was read."
		if len(prior) > 0 {
			result.Explanation = "The earlier bytes changed. Reusing them would produce a different recording, so the entire dump is needed."
		}
	default:
		return Result{}, errors.New("unexpected comparison decision")
	}
	earlier := map[string]int{}
	if len(prior) > 0 {
		reference, err := recordings.Analyze(prior)
		if err != nil {
			return Result{}, err
		}
		for i, r := range reference.Recordings {
			if r.State == "ended" && r.SHA256 != "" && earlier[r.SHA256] == 0 {
				earlier[r.SHA256] = i + 1
			}
		}
	}
	inspected, err := recordings.Analyze(source)
	if err != nil {
		return Result{}, err
	}
	for i, r := range inspected.Recordings {
		row := Row{Number: i + 1, Start: r.Offset, Bytes: r.Bytes, Samples: r.Samples, Complete: r.State == "ended", DuplicateOf: r.DuplicateOf, Reason: r.Reason}
		if row.Complete {
			row.MatchesPrevious = earlier[r.SHA256]
		}
		if r.SpanUS != nil {
			row.SpanUS = *r.SpanUS
		}
		result.Recordings = append(result.Recordings, row)
	}
	if id == "truncated" {
		result.Decision = "End marker missing"
		result.Explanation = "All available bytes were copied. The recording has no recognized ending, so keep the original and check it in a viewer."
	}
	result.Success = true
	result.Download = source
	return result, nil
}
