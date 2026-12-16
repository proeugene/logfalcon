package demo

import (
	"bytes"
	"testing"
)

func TestScenarios(t *testing.T) {
	initial, err := Run("copy")
	if err != nil {
		t.Fatal(err)
	}
	n := initial.Bytes
	if n == 0 {
		t.Fatal("empty example")
	}
	for _, tt := range []struct {
		id                               string
		length, previous, eligible, rows int
	}{
		{"copy", n, 0, 0, 1}, {"repeat", n, n, n, 1}, {"append", 2 * n, n, n, 2}, {"changed", 2 * n, n, 0, 2},
		{"interrupted", n, 0, 0, 0}, {"truncated", n - 13, 0, 0, 1},
	} {
		t.Run(tt.id, func(t *testing.T) {
			r, err := Run(tt.id)
			if err != nil {
				t.Fatal(err)
			}
			if r.Bytes != tt.length || r.PreviousBytes != tt.previous || r.ReusedBytes != tt.eligible || len(r.Recordings) != tt.rows || r.Decision == "" || r.Explanation == "" {
				t.Fatalf("unexpected scenario %s: %d/%d/%d %d", tt.id, r.Bytes, r.PreviousBytes, r.ReusedBytes, len(r.Recordings))
			}
			if tt.id == "interrupted" {
				if r.Success || r.ReadBytes != n/2 || r.Download != nil {
					t.Fatal("interrupted copy was published")
				}
				return
			}
			if !r.Success || r.ReadBytes != tt.length || len(r.Download) != tt.length {
				t.Fatal("must read every byte")
			}
			if tt.previous != 0 && (tt.eligible > 0) != bytes.HasPrefix(r.Download, initial.Download) {
				t.Fatal("incorrect prefix claim")
			}
			for i, row := range r.Recordings {
				if row.Start != i*n || row.Bytes != min(n, r.Bytes-i*n) || row.Complete != (tt.id != "truncated") || row.Samples != 12000 || row.SpanUS != 11999000 {
					t.Fatalf("bad recording %+v", row)
				}
				if (row.MatchesPrevious == 1) != (i == 0 && tt.eligible == n) {
					t.Fatal("match differs from previous recording")
				}
			}
		})
	}
	if _, err := Run("../private.bbl"); err == nil {
		t.Fatal("arbitrary scenario accepted")
	}
}
