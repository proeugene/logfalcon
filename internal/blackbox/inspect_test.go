package blackbox

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

const header = product + "H Data version:2\nH Field I name:loopIteration,time,gyroADC[0],vbatLatest\nH Field I predictor:0,0,0,9\nH Field I encoding:1,1,0,3\n"
const sample = "I\x02\xac\x02\x01\x00"
const record = header + sample + endEvent

func digest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func TestStreaming(t *testing.T) {
	large := header + sample + "P" + strings.Repeat("EH", 70000) + endEvent
	dump := "xx" + record + "\x00\xff" + large
	for _, r := range []io.Reader{strings.NewReader(dump), iotest.OneByteReader(strings.NewReader(dump))} {
		got, err := Inspect(r)
		if err != nil || len(got.Recordings) != 2 || got.SHA256 != digest(dump) || got.Bytes != int64(len(dump)) {
			t.Fatalf("%+v %v", got, err)
		}
		for i, c := range got.Recordings {
			offset := []int64{2, 4 + int64(len(record))}[i]
			data := []string{record, large}[i]
			if c.Header.Offset != offset || c.End != offset+int64(len(data)) || c.Number != i+1 || c.Limit != []int64{4 + int64(len(record)), int64(len(dump))}[i] || c.Evidence != "end_marker_found" || c.EndEvents != 1 || c.ExtractSHA256 != digest(data) || c.Sample == nil || *c.Sample != (Sample{2, 300}) || c.Header.Gyro.Filtered != 1 {
				t.Fatalf("%+v", c)
			}
		}
	}
}

func TestWithheld(t *testing.T) {
	for _, tc := range []struct{ data, want string }{
		{product, "header_only"}, {header + endEvent, "header_only"}, {header + "\xff\x00", "header_only"},
		{header + sample, "missing_end"}, {header + sample + "P\x01" + endEvent[:10], "missing_end"},
		{record + "\x80", "ambiguous_end"}, {record + "\xfe", "ambiguous_end"}, {record + "\ufffd", "ambiguous_end"},
		{record + endEvent, "ambiguous_end"}, {record + "extra", "ambiguous_end"},
		{header + "H broken", "ambiguous_header"}, {header + "H Extra:" + strings.Repeat("x", 8193) + "\n" + sample + endEvent, "ambiguous_header"},
		{header + strings.Repeat("H X:Y\n", 12000) + sample + endEvent, "ambiguous_header"},
		{header + "H Field I name:loopIteration,time\n" + sample + endEvent, "ambiguous_header"},
		{header + "H Field I encoding:1,1,0,3\n" + sample + endEvent, "ambiguous_header"},
		{header + "H Field I predictor:0,0,0,9\n" + sample + endEvent, "ambiguous_header"},
		{strings.Replace(record, "version:2", "version:3", 1), "unsupported_header"},
		{strings.Replace(record, "0,0,0,9", "0,1,0,9", 1), "ambiguous_header"},
		{strings.Replace(record, "1,1,0,3", "1,1,0,8", 1), "ambiguous_header"},
		{header + "Sxx" + endEvent, "unrecognized_body"},
		{header + "I\x80" + endEvent, "ambiguous_initial_i"},
		{header + "I\x80\x00\x00\x00\x00" + endEvent, "ambiguous_initial_i"},
		{header + "I\xff\xff\xff\xff\x10\x00\x00\x00" + endEvent, "ambiguous_initial_i"},
		{header + "I\x01\x01\x01\x80\x80\x01" + endEvent, "ambiguous_initial_i"},
		{header + sample + "?" + endEvent, "ambiguous_initial_i"},
	} {
		got, err := Inspect(strings.NewReader(tc.data))
		if err != nil || len(got.Recordings) != 1 || got.Recordings[0].Evidence != tc.want || got.Recordings[0].ExtractSHA256 != "" {
			t.Errorf("expected %s, got %+v %v", tc.want, got, err)
		}
		if err := got.Extract(strings.NewReader(tc.data), 1, ""); err == nil {
			t.Error("unsafe extraction")
		}
	}
}

func TestLimits(t *testing.T) {
	got, err := Inspect(strings.NewReader("junk" + product[:20]))
	if err != nil || len(got.Recordings) != 0 {
		t.Fatal(got, err)
	}
	if _, err := Inspect(strings.NewReader(strings.Repeat(product, 257))); err == nil {
		t.Fatal("header cap ignored")
	}
	bad := errors.New("read failed")
	if _, err := Inspect(io.MultiReader(strings.NewReader(record), iotest.ErrReader(bad))); !errors.Is(err, bad) {
		t.Fatal(err)
	}
}

func TestExtract(t *testing.T) {
	dump := record + "\xff" + header + "I\x03\x04\x05\x06" + endEvent + "\xff"
	r := strings.NewReader(dump)
	report, err := Inspect(r)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	dest := filepath.Join(dir, "derived.bbl")
	changed := bytes.NewReader(bytes.Replace([]byte(dump), []byte("\x03"), []byte("\x07"), 1))
	for _, src := range []io.ReaderAt{changed, strings.NewReader("")} {
		if err := report.Extract(src, 2, dest); err == nil {
			t.Fatal("accepted changed input")
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatal("left partial output", files, err)
	}
	if err := report.Extract(r, 3, dest); err == nil {
		t.Fatal("accepted unknown index")
	}
	if err := report.Extract(r, 2, dest); err != nil {
		t.Fatal(err)
	}
	if err := report.Extract(r, 1, dest); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "link")
	if err := os.Symlink(dest, alias); err != nil {
		t.Fatal(err)
	}
	if err := report.Extract(r, 1, alias); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	data, err := os.ReadFile(dest)
	if err != nil || string(data) != dump[len(record)+1:len(dump)-1] {
		t.Fatal("wrong recording", err)
	}
}
