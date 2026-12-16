package recordings

import "encoding/binary"

// DemoRecording returns an authored synthetic stream. Seeds 1–3 have equal lengths.
func DemoRecording(seed int) []byte {
	b := []byte(product +
		"H Data version:2\nH I interval:32\nH P interval:1\nH P ratio:32\n" +
		"H Field I name:loopIteration,time,gyroADC[0],gyroADC[1],gyroADC[2]\n" +
		"H Field I signed:0,0,1,1,1\nH Field I predictor:0,0,0,0,0\nH Field I encoding:1,1,0,0,0\n" +
		"H Field P predictor:6,2,3,3,3\nH Field P encoding:9,0,0,0,0\n")
	for i := 0; i < 12000; i++ {
		if i%32 == 0 {
			b = binary.AppendUvarint(append(b, 'I'), uint64(i))
			b = binary.AppendUvarint(b, 3000000+uint64(i)*1000+uint64(byte(seed)))
		} else {
			b = append(b, 'P')
			if i%32 == 1 {
				b = binary.AppendVarint(b, 1000)
			} else {
				b = append(b, 0)
			}
		}
		b = append(b, 0, 0, 0)
	}
	return append(b, end...)
}

// Demo contains one ended recording, its duplicate and a different interrupted recording.
func Demo() []byte {
	a, b := DemoRecording(1), DemoRecording(2)
	return append(append(a, a...), b[:len(b)-len(end)]...)
}
