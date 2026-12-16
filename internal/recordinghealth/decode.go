package recordinghealth

import (
	"encoding/binary"
	"math"
)

// vb consumes only canonical unsigned 32-bit base-128 representations.
// Signed fields use the same envelope with a zigzag-mapped payload.
func vb(b []byte) (uint32, []byte, *problem) {
	x, n := binary.Uvarint(b[:min(len(b), 5)])
	if n == 0 && len(b) < 5 {
		return 0, nil, shortFrame
	}
	if n <= 0 || x > math.MaxUint32 || n > 1 && b[n-1] == 0 {
		return 0, nil, badValue
	}
	return uint32(x), b[n:], nil
}

func (s schema) decode(b []byte, prev, last Sample) (Sample, []byte, *problem) {
	key := b[0] == 'I'
	b = b[1:]
	var sample Sample
	enc := s.i
	if !key {
		enc = s.p
	}
	for j, e := range enc {
		if e == "9" {
			continue
		}
		v, rest, issue := vb(b)
		if issue != nil {
			return Sample{}, nil, issue
		}
		b = rest
		if e == "3" && v >= 1<<14 {
			return Sample{}, nil, badValue
		}
		switch j {
		case 0:
			sample.Iteration = v
		case 1:
			if key {
				sample.TimeUS = v
				continue
			}
			delta := int64(v>>1) ^ -int64(v&1)
			t := 2*int64(last.TimeUS) - int64(prev.TimeUS) + delta
			if t < 0 || t > math.MaxUint32 || last.Iteration > math.MaxUint32-uint32(s.step) {
				return Sample{}, nil, badValue
			}
			sample = Sample{last.Iteration + uint32(s.step), uint32(t)}
		}
	}
	return sample, b, nil
}

// Only advance over two unsigned fields and one TAG2_3S32 triple.
// No slow-field meaning is inferred from its framing.
func skipSlow(b []byte) ([]byte, *problem) {
	for range 2 {
		_, rest, issue := vb(b)
		if issue != nil {
			return nil, issue
		}
		b = rest
	}
	if len(b) == 0 {
		return nil, shortFrame
	}
	width := 1 + int(b[0]>>6)
	// The four-bit selector leaves two reserved bits above its first nibble.
	if width == 2 && b[0]&0x30 != 0 {
		return nil, badValue
	}
	if width == 4 {
		for shift := 0; shift < 6; shift += 2 {
			width += int((b[0] >> shift) & 3)
		}
	}
	if len(b) < width {
		return nil, shortFrame
	}
	return b[width:], nil
}
