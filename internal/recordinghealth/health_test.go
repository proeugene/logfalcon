package recordinghealth

import (
	"bytes"
	"strings"
	"testing"
)

const sampleHeader = Product + "H Data version:2\nH I interval:1\nH P interval:1\n" +
	"H Field I name:loopIteration,time\nH Field I signed:0,0\nH Field I predictor:0,0\nH Field I encoding:1,1\n" +
	"H Field P predictor:6,2\nH Field P encoding:9,0\n"

func TestAdvisoryTimeline(t *testing.T) {
	for _, tc := range []struct {
		body, state  string
		clipped, gap bool
	}{
		{"I\x00\x01I\x01\x09" + EndEvent, "ended", false, false},
		{"I\x00\x01I\x01\x09" + EndEvent, "limited", true, false},
		{"I\x00\x01I\x01\x09", "limited", true, false},
		{"I\x00\x01I\x01\x09", "interrupted", false, false},
		{"I\x00\x01I\x02\x09", "malformed", false, true},
		{"I\x00\x01I\x01\x01", "malformed", false, true},
		{"I\x00\x01P", "malformed", false, true},
		{"I\x00\x01G", "unsupported", false, false},
	} {
		r := Inspect([]byte(sampleHeader+tc.body), tc.clipped).Recordings[0]
		if r.State != tc.state || (r.Gap != "") != tc.gap || (r.SHA256 != "") != (tc.state == "ended") {
			t.Fatalf("%+v: %+v", tc, r)
		}
		if r.Samples == 2 && (r.SpanUS == nil || *r.SpanUS != 8 || r.MaxIntervalUS != 8) {
			t.Fatalf("wrong observed span: %+v", r)
		}
	}
}

func TestDeclarationsIndependentOfFrameSupport(t *testing.T) {
	prefix := Product + "H Data version:3\nH looptime:125\nH debug_mode:4\nH debug_mode:5\nH password:secret\nH Field I name:loopIteration,time,"
	h := Inspect([]byte(prefix+"gyroADC[0],gyroUnfilt[2],motor[3],eRPM[2]\n"), false).Recordings[0]
	f := h.Header.Fields
	if h.State != "unsupported" || f == nil || f.Filtered != 1 || f.Unfiltered != 4 || len(f.Motors) != 1 || f.Motors[0] != 3 || len(f.RPM) != 1 || f.RPM[0] != 2 || len(h.Header.Config) != 2 || h.Header.Config["looptime"] != "125" {
		t.Fatalf("%+v", h)
	}
	for _, tail := range []string{"gyroADC[0]", "motor[0],motor[0]\n", "gyroADC[3]\n", "eRPM[9999999999999999999]\n", "motor[1]\nH Field I name:loopIteration,time\n", "gyroADC[0]\nH large:" + strings.Repeat("x", 8192)} {
		if ReferenceHeader([]byte(prefix+tail)).Fields != nil {
			t.Fatalf("uncertain fields accepted: %.80q", tail)
		}
	}
	if ReferenceHeader([]byte("x"+prefix)).Config != nil {
		t.Fatal("read past wrong offset")
	}
}

func TestInspectionLimits(t *testing.T) {
	r := Inspect(bytes.Repeat([]byte(Product), inspectCandidates+1), false)
	if !r.Limited || len(r.Recordings) != inspectCandidates {
		t.Fatal("candidate limit")
	}
	if r = Inspect(make([]byte, InspectBytes+1), false); !r.Limited || r.Bytes != InspectBytes {
		t.Fatal("byte limit")
	}
	data := strings.Replace(sampleHeader, "I interval:1", "I interval:65535", 1)
	// Each candidate uses one absolute frame followed by predictable +1 ticks.
	data += "I\x00\x01P\x02" + strings.Repeat("P\x00", 65533) + EndEvent
	r = Inspect([]byte(strings.Repeat(data, 5)), false)
	total := 0
	for _, c := range r.Recordings {
		total += c.Samples
	}
	if total != inspectSamples || r.Recordings[4].State != "limited" || r.Recordings[4].SHA256 != "" {
		t.Fatalf("sample budget %d", total)
	}
}
