package blackbox

import (
	"encoding/binary"
	"strings"
	"testing"
	"testing/iotest"
)

func inspectData(t *testing.T, data string) Report {
	t.Helper()
	r, err := Inspect(iotest.OneByteReader(strings.NewReader(data)))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

const nextSample = "I\x0a\x94\x0a\x02\x00" // iteration 10, time 1300
const twoSamples = header + sample + nextSample

func TestSampleSpan(t *testing.T) {
	for _, tc := range []struct{ suffix, stop string }{
		{endEvent, "end_event"},
		{"", "missing_end"},
		{"P\x00" + sample + endEvent, "other_frame"},
	} {
		c := inspectData(t, twoSamples+tc.suffix).Recordings[0]
		want := SampleSpan{Count: 2, Last: Sample{10, 1300}, ElapsedUS: 1000, Iterations: 8, Stop: tc.stop}
		if c.Span == nil || *c.Span != want || c.Sample == nil || *c.Sample != (Sample{2, 300}) {
			t.Fatalf("want %+v, got %+v", want, c)
		}
		if (tc.suffix == "") != (c.ExtractSHA256 == "") {
			t.Fatal("incorrect eligibility", c)
		}
	}
	// Stopping at a different frame type must never resynchronize by scanning
	// through unparsed fields for a byte that happens to look like an I tag.
	c := inspectData(t, header+sample+"P"+nextSample+endEvent).Recordings[0]
	if c.Span != nil || c.Sample == nil {
		t.Fatal(c)
	}
}

func TestBoundedSampleSpan(t *testing.T) {
	var b strings.Builder
	b.WriteString(header)
	for i := 0; i < sampleLimit+3; i++ {
		b.WriteByte('I')
		for _, v := range []uint64{uint64(i), uint64(i) * 1000, 1<<32 - 1, 16383} {
			b.Write(binary.AppendUvarint(nil, v))
		}
	}
	b.WriteString(endEvent)
	c := inspectData(t, b.String()).Recordings[0]
	if c.Span == nil || c.Span.Count != sampleLimit || c.Span.Stop != "limit" || c.Span.ElapsedUS != (sampleLimit-1)*1000 || c.ExtractSHA256 != digest(b.String()) {
		t.Fatal(c)
	}
}

func TestAmbiguousSamplesAreWithheld(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{sample + sample, "nonmonotonic_i_sequence"},
		{nextSample + sample, "nonmonotonic_i_sequence"},
		{sample + "I\x03\x01\x00\x00", "nonmonotonic_i_sequence"},
		{sample + "I\x01\x94\x0a\x00\x00", "nonmonotonic_i_sequence"},
		{"I\x01\xff\xff\xff\xff\x0f\x00\x00" + sample, "nonmonotonic_i_sequence"},
		{sample + "I", "ambiguous_i_sequence"},
		{sample + nextSample + "I\x80", "ambiguous_i_sequence"},
		{sample + nextSample + "?", "ambiguous_i_sequence"},
	} {
		c := inspectData(t, header+tc.body+endEvent).Recordings[0]
		if c.Evidence != tc.want || c.Span != nil || c.ExtractSHA256 != "" || c.DuplicateOf != 0 {
			t.Fatalf("want %s, got %+v", tc.want, c)
		}
	}
}

func TestDeclaredMetadata(t *testing.T) {
	const meta = "H Firmware revision:Betaflight Synthetic\nH Craft name:Sample\nH Log start datetime:2025-01-03T12:00:00Z\n"
	c := inspectData(t, header+meta+"H Field I signed:0,0,1,0\n"+sample+endEvent).Recordings[0]
	if c.Firmware != "Betaflight Synthetic" || c.Header.CraftName != "Sample" || c.Header.StartTime == "" || c.ExtractSHA256 == "" {
		t.Fatal(c)
	}
	c = inspectData(t, header+meta+meta+sample+endEvent).Recordings[0]
	if c.Firmware != "" || c.Header.CraftName != "" || c.Header.StartTime != "" {
		t.Fatal("duplicate declarations accepted", c)
	}
	for _, bad := range []string{"foo\x1b[2J", strings.Repeat("A", 129)} {
		c = inspectData(t, header+"H Firmware revision:"+bad+"\n"+sample+endEvent).Recordings[0]
		if c.Firmware != "" {
			t.Fatal("untrusted text retained")
		}
	}
	for _, bad := range []string{"1,0,0,0", "0,0", "0,0,2,0", "0,0,0,0\nH Field I signed:0,0,0,0"} {
		c = inspectData(t, header+"H Field I signed:"+bad+"\n"+sample+endEvent).Recordings[0]
		if c.Evidence != "ambiguous_header" || c.Sample != nil {
			t.Fatal(c)
		}
	}
}

func TestCompareRecordings(t *testing.T) {
	// The one-byte change in a gyro value leaves iteration and time untouched.
	changed := strings.Replace(record, "\x01\x00", "\x02\x00", 1)
	baseline := inspectData(t, "prefix"+header+record+"\xff"+record)
	current := inspectData(t, changed+record+"\xff\x00"+record+header+sample+record)
	current.Compare(baseline)
	if current.ReferenceSHA256 != baseline.SHA256 {
		t.Fatal("reference identity missing")
	}
	for i, c := range current.Recordings {
		if c.DuplicateOf != []int{0, 0, 2, 0, 2}[i] || c.MatchInReference != []int{0, 2, 2, 0, 2}[i] {
			t.Fatal(i, c)
		}
	}
	current.Compare(inspectData(t, changed))
	for i, c := range current.Recordings {
		if c.MatchInReference != []int{1, 0, 0, 0, 0}[i] {
			t.Fatal("stale comparison", i, c)
		}
	}
}
