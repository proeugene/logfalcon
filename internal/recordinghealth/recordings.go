// Package recordinghealth examines a bounded offline byte slice. It has no appliance dependencies.
package recordinghealth

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
)

const (
	MaxBytes      = 32 << 20
	MaxRecordings = 256
	maxSamples    = 1 << 20
	Preview       = 64
	Product       = "H Product:Blackbox flight data recorder by Nicholas Sherlock\n"
	EndEvent      = "E\xffEnd of log\x00"
)

type Report struct {
	Limited    bool        `json:"-"`
	Bytes      int         `json:"bytes"`
	Recordings []Recording `json:"recordings"`
}

type Recording struct {
	MaxIntervalUS uint32   `json:"-"`
	Header        Header   `json:"-"`
	Gap           string   `json:"-"`
	Offset        int      `json:"offset"`
	Bytes         int      `json:"bytes"`
	State         string   `json:"state"`
	Reason        string   `json:"reason"`
	Samples       int      `json:"samples"`
	Timeline      []Sample `json:"timeline"`
	SpanUS        *uint64  `json:"span_us,omitempty"`
	SHA256        string   `json:"sha256,omitempty"`
	DuplicateOf   int      `json:"duplicate_of,omitempty"`
}

type Sample struct {
	Iteration uint32 `json:"iteration"`
	TimeUS    uint32 `json:"time_us"`
}

// Analyze identifies candidates by exact Product signatures. A signature alone
// never establishes an end boundary or permits a duplicate match.
func Analyze(data []byte) (Report, error) {
	return analyze(data, false, false)
}

// Inspect examines a bounded prefix. Clipped tails cannot attest to an end or interruption.
func Inspect(data []byte, clipped bool) Report {
	out, _ := analyze(data[:min(len(data), InspectBytes)], true, clipped || len(data) > InspectBytes)
	return out
}

const (
	InspectBytes      = 8 << 20
	inspectCandidates = 32
	inspectSamples    = 1 << 18
)

func analyze(data []byte, inspect, clipped bool) (Report, error) {
	if len(data) > MaxBytes {
		return Report{}, errors.New("input exceeds 32 MiB")
	}
	budget := inspectSamples
	out := Report{Limited: clipped, Bytes: len(data), Recordings: []Recording{}}
	first := map[string]int{}
	for start := bytes.Index(data, []byte(Product)); start >= 0; {
		if inspect && len(out.Recordings) == inspectCandidates {
			out.Limited = true
			break
		}
		if len(out.Recordings) == MaxRecordings {
			return Report{}, errors.New("more than 256 recording candidates")
		}
		from := start + len(Product)
		next := bytes.Index(data[from:], []byte(Product))
		limit := len(data)
		if next >= 0 {
			next += from
			limit = next
		}
		r := Recording{Offset: start, Bytes: limit - start, Timeline: []Sample{}}
		sampleLimit := maxSamples
		if inspect {
			sampleLimit = budget
		}
		r.State, r.Reason = r.parse(data[start:limit], sampleLimit, inspect)
		if inspect {
			budget -= r.Samples
			if next < 0 && clipped && (r.State == "ended" || r.State == "interrupted") {
				r.State, r.Reason = "limited", "The read limit prevents checking the rest of this candidate."
			}
		}
		if r.State == "ended" {
			r.SHA256 = fmt.Sprintf("%x", sha256.Sum256(data[start:start+r.Bytes]))
			r.DuplicateOf = first[r.SHA256]
			if r.DuplicateOf == 0 {
				first[r.SHA256] = len(out.Recordings) + 1
			}
		}
		out.Recordings = append(out.Recordings, r)
		start = next
	}
	return out, nil
}

func (r *Recording) parse(data []byte, sampleLimit int, inspect bool) (string, string) {
	var header *Header
	if inspect {
		header = &r.Header
	}
	layout, body, issue := readHeader(data, header)
	if issue != nil {
		return issue.state, issue.reason
	}
	var prev, last Sample
	for len(body) > 0 {
		tag := body[0]
		switch tag {
		case 'E':
			if len(body) < len(EndEvent) && bytes.HasPrefix([]byte(EndEvent), body) {
				return "interrupted", "The end event is truncated."
			}
			if body[1] != 255 {
				return "unsupported", "This event type is outside the supported subset."
			}
			if !bytes.HasPrefix(body, []byte(EndEvent)) || r.Samples == 0 {
				return "malformed", "Invalid or premature end event."
			}
			padding := body[len(EndEvent):]
			for _, b := range padding {
				if b != 0 && b != 255 {
					return "malformed", "Unexpected bytes follow the end event."
				}
			}
			r.Bytes -= len(padding)
			return "ended", "Reached an end event at a decoded frame boundary."
		case 'S':
			if !layout.slow {
				return "unsupported", "This slow frame has no supported layout."
			}
			body, issue = skipSlow(body[1:])
			if issue != nil {
				return issue.state, issue.reason
			}
			continue
		case 'I', 'P':
		case 'G', 'H':
			return "unsupported", "GPS frames are outside the supported subset."
		default:
			return "malformed", "Unexpected byte at a frame boundary."
		}
		if r.Samples == sampleLimit {
			return "limited", "Reached the sample limit."
		}
		key := r.Samples%layout.period == 0
		if key != (tag == 'I') {
			r.Gap = "Frame type differs from the declared cadence."
			return "malformed", "The frame sequence disagrees with the declared intervals."
		}
		var s Sample
		s, body, issue = layout.decode(body, prev, last)
		if issue != nil {
			return issue.state, issue.reason
		}
		if r.Samples > 0 {
			if uint64(s.Iteration) != uint64(last.Iteration)+uint64(layout.step) || s.TimeUS <= last.TimeUS {
				r.Gap = fmt.Sprintf("Expected iteration %d after %d, observed %d. Controller time moved from %d to %d µs.", uint64(last.Iteration)+uint64(layout.step), last.Iteration, s.Iteration, last.TimeUS, s.TimeUS)
				return "malformed", "Iteration gap, clock reset or counter wrap prevents a continuous timeline."
			}
			r.MaxIntervalUS = max(r.MaxIntervalUS, s.TimeUS-last.TimeUS)
			if r.SpanUS == nil {
				r.SpanUS = new(uint64)
			}
			*r.SpanUS = uint64(s.TimeUS - r.Timeline[0].TimeUS)
		}
		if key {
			prev = s
		} else {
			prev = last
		}
		last = s
		r.Samples++
		if len(r.Timeline) < Preview {
			r.Timeline = append(r.Timeline, s)
		} else {
			r.Timeline[Preview-1] = s
		}
	}
	return "interrupted", "No end event was reached before the candidate ran out of bytes."
}
