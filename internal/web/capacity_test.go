package web

import (
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"

	"github.com/proeugene/logfalcon/internal/recordinghealth"
	"github.com/proeugene/logfalcon/internal/storage"
)

func TestCapacitySnapshot(t *testing.T) {
	var m storage.Manifest
	for _, raw := range []string{`{}`, `{"flash_total_bytes":-1}`, `{"flash_total_bytes":"bad"}`, `{"flash_total_bytes":4294967296}`, `{"flash_total_bytes":9}`} {
		if err := json.Unmarshal([]byte(raw), &m.FC); err != nil {
			t.Fatal(err)
		}
		m.File.Bytes = 10
		if html := capacityHTML(&m, recordinghealth.Report{}, m.ControllerOutcome()); !strings.Contains(html, "no usable flash total") {
			t.Fatal(html)
		}
	}
	m.FC.FlashTotalBytes = 100
	for _, tc := range []struct {
		attempted, completed bool
		want                 string
	}{{false, false, "unconfirmed"}, {true, false, "unconfirmed"}, {true, true, "Erase completed"}} {
		m.EraseAttempted, m.EraseCompleted = tc.attempted, tc.completed
		html := capacityHTML(&m, recordinghealth.Report{}, m.ControllerOutcome())
		if !strings.Contains(html, "10 bytes used · 90 bytes free · 100 bytes total") || !strings.Contains(html, tc.want) {
			t.Fatal(html)
		}
	}
}

func TestCapacityForecast(t *testing.T) {
	const header = recordinghealth.Product + "H Data version:2\nH I interval:1\nH P interval:1\n" +
		"H Field I name:loopIteration,time\nH Field I signed:0,0\nH Field I predictor:0,0\nH Field I encoding:1,1\n" +
		"H Field P predictor:6,2\nH Field P encoding:9,0\n"
	var data []byte
	for i := range 3 {
		data = append(data, header...)
		for j := range 101 {
			data = append(data, 'I')
			data = binary.AppendUvarint(data, uint64(j))
			data = binary.AppendUvarint(data, uint64(i+j*100_000))
		}
		data = append(data, recordinghealth.EndEvent...)
		data = append(data, make([]byte, (i+1)*1000-len(data)%1000)...)
	}
	m := &storage.Manifest{ControllerDataRetained: true}
	m.File.Bytes = int64(len(data))
	m.FC.FlashTotalBytes = storage.FlashCapacity(len(data) + 10000)
	report := recordinghealth.Inspect(data, false)
	if got := capacityHTML(m, report, m.ControllerOutcome()); !strings.Contains(got, "26–90 seconds") {
		t.Fatal(got)
	}
	for name, alter := range map[string]func(*recordinghealth.Report){
		"clipped":     func(r *recordinghealth.Report) { r.Limited = true },
		"short file":  func(r *recordinghealth.Report) { r.Bytes-- },
		"few":         func(r *recordinghealth.Report) { r.Recordings = r.Recordings[:2] },
		"duplicate":   func(r *recordinghealth.Report) { r.Recordings[1].DuplicateOf = 1 },
		"interrupted": func(r *recordinghealth.Report) { r.Recordings[2].State = "interrupted" },
		"layout":      func(r *recordinghealth.Report) { r.Recordings[1].Header.LayoutSHA256[0]++ },
		"changed":     func(r *recordinghealth.Report) { r.Recordings[2].Header.Config["looptime"] = "250" },
		"gap":         func(r *recordinghealth.Report) { r.Recordings[2].MaxIntervalUS++ },
		"short":       func(r *recordinghealth.Report) { *r.Recordings[2].SpanUS = 9999999 },
		"missing":     func(r *recordinghealth.Report) { r.Recordings[2].SpanUS = nil },
	} {
		t.Run(name, func(t *testing.T) {
			r := recordinghealth.Inspect(data, false)
			alter(&r)
			if got := capacityHTML(m, r, m.ControllerOutcome()); !strings.Contains(got, "Remaining recording time unknown") {
				t.Fatal(got)
			}
		})
	}
}
