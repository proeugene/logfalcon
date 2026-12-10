package recordings

import (
	"bytes"
	"strings"
	"testing"

	"github.com/proeugene/logfalcon/internal/recordinghealth"
)

const header = product + "H Data version:2\nH I interval:6\nH P interval:2\nH P ratio:3\n" +
	"H Field I name:loopIteration,time\nH Field I signed:0,0\nH Field I predictor:0,0\nH Field I encoding:1,1\n" +
	"H Field P predictor:6,2\nH Field P encoding:9,0\n"

// Absolute (0,100), +10, second difference -2, absolute (6,130),
// +11 after prediction history resets. No use of the demo encoder.
const frames = "I\x00\x64P\x14P\x03I\x06\x82\x01P\x16"

func one(t *testing.T, data string) Recording {
	t.Helper()
	report, err := Analyze([]byte(data))
	if err != nil || len(report.Recordings) != 1 {
		t.Fatalf("unexpected result %+v %v", report, err)
	}
	return report.Recordings[0]
}

func TestTimeline(t *testing.T) {
	r := one(t, header+frames+end)
	want := []Sample{{Iteration: 0, TimeUS: 100}, {Iteration: 2, TimeUS: 110}, {Iteration: 4, TimeUS: 118}, {Iteration: 6, TimeUS: 130}, {Iteration: 8, TimeUS: 141}}
	if r.State != "ended" || r.Samples != 5 || len(r.Timeline) != 5 || r.SpanUS == nil || *r.SpanUS != 41 {
		t.Fatalf("%+v", r)
	}
	for i, s := range want {
		if s != r.Timeline[i] {
			t.Fatalf("sample %d = %+v", i, r.Timeline[i])
		}
	}
	r = one(t, header+frames[:3]+end)
	if r.SpanUS != nil || r.Samples != 1 {
		t.Fatalf("%+v", r)
	}
}

func TestDemo(t *testing.T) {
	a, b, c := DemoRecording(1), DemoRecording(2), DemoRecording(3)
	if len(a) != len(b) || len(a) != len(c) || bytes.Equal(a, b) || bytes.Equal(b, c) || bytes.Equal(a, c) {
		t.Fatal("expected three distinct equal-length examples")
	}
	raw := append([]byte("leading"), Demo()...)
	before := bytes.Clone(raw)
	report, err := Analyze(raw)
	if err != nil || len(report.Recordings) != 3 || !bytes.Equal(before, raw) {
		t.Fatal(err)
	}
	for i, r := range report.Recordings {
		if r.Offset != 7+i*len(a) || r.Samples != 12000 || len(r.Timeline) != recordinghealth.Preview || r.Timeline[recordinghealth.Preview-1].Iteration != 11999 || r.SpanUS == nil || *r.SpanUS != 11999000 {
			t.Fatalf("%d: %+v", i, r)
		}
		if i < 2 && (r.State != "ended" || r.DuplicateOf != i || r.Bytes != len(a)) {
			t.Fatalf("bad duplicate %+v", r)
		}
		if i == 2 && (r.State != "interrupted" || r.DuplicateOf != 0 || r.SHA256 != "") {
			t.Fatalf("bad tail %+v", r)
		}
	}
}

func TestCandidateBoundaries(t *testing.T) {
	stream := header + frames + end
	changed := header + strings.Replace(frames, "\x64", "\x63", 1) + end
	report, err := Analyze([]byte(stream + "\x00\xff" + changed + stream))
	if err != nil || len(report.Recordings) != 3 {
		t.Fatal(err)
	}
	a, b, c := report.Recordings[0], report.Recordings[1], report.Recordings[2]
	if a.Bytes != len(stream) || a.SHA256 == "" || b.DuplicateOf != 0 || c.DuplicateOf != 1 || a.SHA256 != c.SHA256 {
		t.Fatalf("%+v", report)
	}
	for i := 0; i < len(stream); i++ {
		report, err := Analyze([]byte(stream[:i]))
		if err != nil {
			t.Fatal(err)
		}
		if len(report.Recordings) > 0 && report.Recordings[0].State == "ended" {
			t.Fatalf("false end at %d", i)
		}
	}
}

func TestFrameFailures(t *testing.T) {
	for _, tc := range []struct{ body, state string }{
		{"", "interrupted"}, {frames, "interrupted"}, {frames + "P\x80", "interrupted"},
		{frames + "E\xffEnd", "interrupted"}, {frames + end + end, "malformed"}, {frames + end + "x", "malformed"},
		{"I" + end, "malformed"}, {end, "malformed"}, {"P\x02" + end, "malformed"},
		{"I\x80\x00\x01", "malformed"}, {"I\xff\xff\xff\xff\x10\x00", "malformed"},
		{"I\x00\xff\xff\xff\xff\x0fP\x02", "malformed"}, {"I\x00\x01P\x00", "malformed"},
		{"I\x00\x01I\x02\x02", "malformed"}, {strings.Replace(frames, "I\x06", "I\x07", 1), "malformed"},
		{frames + "S" + end, "unsupported"}, {frames + "G" + end, "unsupported"}, {frames + "E\x01" + end, "unsupported"},
	} {
		r := one(t, header+tc.body)
		if r.State != tc.state || r.SHA256 != "" || r.DuplicateOf != 0 {
			t.Errorf("%q: %+v", tc.body, r)
		}
	}
}

func TestHeaderFailures(t *testing.T) {
	for _, tc := range []struct{ old, value, state string }{
		{"version:2", "version:1", "unsupported"}, {"version:2", "version:2\nH Data version:2", "malformed"},
		{"interval:2", "interval:4", "unsupported"}, {"ratio:3", "ratio:4", "malformed"},
		{"signed:0,0", "signed:0", "malformed"}, {"encoding:9,0", "encoding:9,1", "unsupported"},
		{"predictor:6,2", "predictor:6,3", "unsupported"}, {"loopIteration,time", "time,loopIteration", "unsupported"},
		{"version:2", "version:2\nH Extra:" + strings.Repeat("x", 8192), "limited"},
	} {
		r := one(t, strings.Replace(header, tc.old, tc.value, 1)+frames+end)
		if r.State != tc.state {
			t.Errorf("%q: %+v", tc.old, r)
		}
	}
}

func TestSlow(t *testing.T) {
	h := header + "H Field S name:flightModeFlags,stateFlags,failsafePhase,rxSignalReceived,rxFlightChannelsValid\n" +
		"H Field S signed:0,0,0,0,0\nH Field S encoding:1,1,7,7,7\nH Field S predictor:0,0,0,0,0\n"
	for _, tag := range []byte{0x52, 0x62, 0x72} {
		r := one(t, h+"S\x00\x00"+string(tag)+"\x11"+frames+end)
		if r.State != "malformed" || r.SHA256 != "" {
			t.Fatal(r)
		}
	}
	for _, triple := range []string{"\x00", "\x42\x11", "\x88\x01\x01", "\xc0\x20\x00\x00", "\xff" + strings.Repeat("x", 12)} {
		slow := "S\x00\x00" + triple
		r := one(t, h+slow+frames[:3]+slow+frames[3:]+end)
		if r.State != "ended" || r.Samples != 5 {
			t.Fatal(r)
		}
		r = one(t, h+slow[:len(slow)-1])
		if r.State != "interrupted" {
			t.Fatal(r)
		}
	}
}

func TestLimits(t *testing.T) {
	if _, err := Analyze(make([]byte, MaxBytes+1)); err == nil {
		t.Fatal("accepted oversized input")
	}
	if _, err := Analyze(bytes.Repeat([]byte(product), recordinghealth.MaxRecordings+1)); err == nil {
		t.Fatal("accepted excess candidates")
	}
	if r, err := Analyze(nil); err != nil || len(r.Recordings) != 0 {
		t.Fatal(r, err)
	}
}

func FuzzAnalyze(f *testing.F) {
	f.Add([]byte(frames + end))
	f.Add([]byte("H Data version:2\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 1<<16 {
			return
		}
		data := append([]byte(header), b...)
		report, err := Analyze(data)
		if err != nil {
			return
		}
		for _, r := range report.Recordings {
			if len(r.Timeline) > recordinghealth.Preview || r.Offset+r.Bytes > len(data) || (r.SpanUS != nil) != (r.Samples >= 2) || (r.SHA256 != "") != (r.State == "ended") {
				t.Fatal(r)
			}
		}
	})
}

func TestConflictingOrIncompleteHeader(t *testing.T) {
	for _, extra := range []string{"H Product:other\n", "H Field S name:x\n", "H Field S signed:0\nH Field S encoding:1\nH Field S predictor:0\n"} {
		r := one(t, header+extra+frames+end)
		if r.State != "malformed" || r.SHA256 != "" {
			t.Fatal(r)
		}
	}
	r := one(t, header+"H Field S name:x\nH Field S signed:0\nH Field S encoding:1\nH Field S predictor:0\n"+frames+end)
	if r.State != "unsupported" || r.SHA256 != "" {
		t.Fatal(r)
	}
}
