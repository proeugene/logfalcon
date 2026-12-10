package blackbox

import (
	"bytes"
	"encoding/binary"
)

// Sample reports only the first two unsigned values of a leading I frame.
// Other values are checked for framing, without applying predictors.
type Sample struct {
	Iteration uint32 `json:"iteration"`
	TimeUS    uint32 `json:"time_us"`
}

func validEncoding(enc []byte, fields int) bool {
	if fields < 2 || fields > 256 || len(enc) != fields*2-1 || !bytes.HasPrefix(enc, []byte("1,1")) {
		return false
	}
	for i, v := range enc {
		if i%2 == 1 && v != ',' || i%2 == 0 && v != '0' && v != '1' && v != '3' {
			return false
		}
	}
	return true
}

func validPredictor(line []byte, fields int) bool {
	values := bytes.Split(line, []byte(","))
	if len(values) != fields || fields < 2 || string(values[0]) != "0" || string(values[1]) != "0" {
		return false
	}
	for _, value := range values {
		if len(value) == 0 || len(value) > 2 || len(bytes.Trim(value, "0123456789")) != 0 {
			return false
		}
	}
	return true
}

// A maximum-sized sample has one tag and 256 five-byte variable integers.
// Include one more byte so a prefix cutoff cannot masquerade as the end.
const (
	sampleLimit     = 32
	sampleLookahead = sampleLimit*(1+256*5) + 1
)

// SampleSpan covers only adjacent leading I frames. Iterations counts loop
// increments between the observed endpoints, not the number of logged frames.
type SampleSpan struct {
	Count      int    `json:"count"`
	Last       Sample `json:"last"`
	ElapsedUS  uint32 `json:"elapsed_us"`
	Iterations uint32 `json:"iterations"`
	Stop       string `json:"stop"`
}

func validSigned(line []byte, fields int) bool {
	if line == nil {
		return true
	}
	if len(line) != fields*2-1 || !bytes.HasPrefix(line, []byte("0,0")) {
		return false
	}
	for i, v := range line {
		if i%2 == 1 && v != ',' || i%2 == 0 && v != '0' && v != '1' {
			return false
		}
	}
	return true
}

func decodeI(body, encoding []byte) (Sample, []byte, bool) {
	var sample Sample
	b := body[1:]
	for i := 0; i < len(encoding); i += 2 {
		v, n := binary.Uvarint(b)
		if n <= 0 || n > 5 || v > 1<<32-1 || n > 1 && b[n-1] == 0 || encoding[i] == '3' && v >= 1<<14 {
			return Sample{}, nil, false
		}
		switch i {
		case 0:
			sample.Iteration = uint32(v)
		case 2:
			sample.TimeUS = uint32(v)
		}
		b = b[n:]
	}
	if len(b) > 0 && bytes.IndexByte([]byte("IPSEGH"), b[0]) < 0 {
		return Sample{}, nil, false
	}
	return sample, b, true
}

func (c *candidate) readSamples(body, encoding []byte) string {
	var last Sample
	count := 0
	for len(body) > 0 && body[0] == 'I' && count < sampleLimit {
		s, rest, ok := decodeI(body, encoding)
		if !ok {
			if count == 0 {
				return "ambiguous_initial_i"
			}
			return "ambiguous_i_sequence"
		}
		if count == 0 {
			c.Sample = &s
		} else if s.Iteration <= last.Iteration || s.TimeUS <= last.TimeUS {
			// Wrap, reset and damaged fields are indistinguishable here.
			return "nonmonotonic_i_sequence"
		}
		last = s
		body = rest
		count++
	}
	if count < 2 {
		return ""
	}
	stop := "other_frame"
	switch {
	case len(body) == 0 && c.EndEvents == 0:
		stop = "missing_end"
	case len(body) == 0:
		stop = "end_event"
	case body[0] == 'I':
		stop = "limit"
	}
	c.Span = &SampleSpan{Count: count, Last: last, ElapsedUS: last.TimeUS - c.Sample.TimeUS, Iterations: last.Iteration - c.Sample.Iteration, Stop: stop}
	return ""
}
