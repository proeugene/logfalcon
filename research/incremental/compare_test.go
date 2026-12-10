package incremental

import (
	"bytes"
	"testing"
)

func TestCompare(t *testing.T) {
	for _, tc := range []struct {
		name, old, current, oldID, currentID, action, reason string
		saved                                                int
	}{
		{"growth", "abc", "abcde", "a", "a", "append", "prefix-match", 3},
		{"repeat", "abc", "abc", "a", "a", "identical", "unchanged", 3},
		{"rewritten", "abc", "axc", "a", "a", "full", "prefix-changed", 0},
		{"shrink", "abc", "ab", "a", "a", "full", "shorter", 0},
		{"empty now", "abc", "", "a", "a", "full", "shorter", 0},
		{"empty before", "", "x", "a", "a", "full", "empty-base", 0},
		{"different source", "abc", "abcdef", "a", "A", "full", "identity-changed", 0},
		{"no identity", "abc", "abcdef", "", "", "full", "identity-unknown", 0},
		{"missing current identity", "abc", "abc", "a", " ", "full", "identity-unknown", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Compare([]byte(tc.old), []byte(tc.current), tc.oldID, tc.currentID)
			if r.Action != tc.action || r.Reason != tc.reason || r.OldBytes != len(tc.old) || r.CurrentBytes != len(tc.current) || r.HypotheticalSavedBytes != tc.saved || r.HypotheticalTransferBytes != len(tc.current)-tc.saved {
				t.Fatalf("%+v", r)
			}
			if tc.old == "abc" && r.OldSHA256 != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
				t.Fatal(r.OldSHA256)
			}
		})
	}
}

func TestSampledWindowsMissMutation(t *testing.T) {
	old := bytes.Repeat([]byte{0xff}, 65536)
	now := append(bytes.Clone(old), 1, 2)
	now[12345] = 0
	for _, offset := range []int{0, 32768, 61440} {
		if !bytes.Equal(old[offset:offset+4096], now[offset:offset+4096]) {
			t.Fatal("fixture changed")
		}
	}
	if r := Compare(old, now, "a", "a"); r.Reason != "prefix-changed" || r.HypotheticalSavedBytes != 0 {
		t.Fatal(r)
	}
}

func BenchmarkCompare(b *testing.B) {
	old := make([]byte, 4<<20)
	now := make([]byte, 5<<20)
	b.SetBytes(int64(len(old) + len(now)))
	b.ReportAllocs()
	for b.Loop() {
		if Compare(old, now, "a", "a").Action != "append" {
			b.Fatal("unexpected decision")
		}
	}
}

func TestStreamParity(t *testing.T) {
	data := bytes.Repeat([]byte{1, 0, 255}, window)
	for _, n := range []int{0, 1, window - 1, window, window + 1, 2*window + 73} {
		for _, m := range []int{0, 1, window - 1, window, window + 1, 2*window + 73} {
			for _, change := range []int{-1, 0, window - 1, window, n - 1} {
				old, current := data[:n], bytes.Clone(data[:m])
				if change >= 0 && change < m {
					current[change] ^= 1
				}
				a, b := bytes.NewReader(old), bytes.NewReader(current)
				got, err := CompareStreams(a, b, n, m, "id", "id")
				if err != nil || got != Compare(old, current, "id", "id") || a.Len() != 0 || b.Len() != 0 {
					t.Fatalf("n=%d m=%d change=%d got=%+v err=%v", n, m, change, got, err)
				}
			}
		}
	}
	for _, id := range []string{"", " ", "other"} {
		a, b := bytes.NewReader(data), bytes.NewReader(data)
		got, err := CompareStreams(a, b, len(data), len(data), "id", id)
		if err != nil || got != Compare(data, data, "id", id) || a.Len() != 0 || b.Len() != 0 {
			t.Fatal(id, got, err)
		}
	}
}

func TestStreamRejectShortRead(t *testing.T) {
	for _, lens := range [][2]int{{-1, 0}, {0, -1}, {window + 1, window}, {window, window + 1}} {
		a, b := bytes.NewReader(make([]byte, window)), bytes.NewReader(bytes.Repeat([]byte{1}, window))
		if _, err := CompareStreams(a, b, lens[0], lens[1], "id", "id"); err == nil {
			t.Fatal(lens)
		}
	}
}

func BenchmarkCompareStreams(b *testing.B) {
	old, current := make([]byte, 4<<20), make([]byte, 5<<20)
	b.SetBytes(int64(len(old) + len(current)))
	b.ReportAllocs()
	for b.Loop() {
		report, err := CompareStreams(bytes.NewReader(old), bytes.NewReader(current), len(old), len(current), "a", "a")
		if err != nil || report.Action != "append" {
			b.Fatal(report, err)
		}
	}
}
