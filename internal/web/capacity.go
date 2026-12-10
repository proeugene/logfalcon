package web

import (
	"fmt"
	"maps"
	"strings"

	"github.com/proeugene/logfalcon/internal/recordinghealth"
	"github.com/proeugene/logfalcon/internal/storage"
)

func capacityHTML(m *storage.Manifest, report recordinghealth.Report, result storage.ControllerOutcome) string {
	const start = `<section class="panel form-panel"><h2>Controller flash at collection</h2>`
	const end = `<p>Historical snapshot only. Later recording or erasure changes the available space.</p></section>`
	if m == nil || m.File.Bytes <= 0 || int64(m.FC.FlashTotalBytes) < m.File.Bytes {
		return start + "<p>Capacity and remaining recording time unknown. This copy has no usable flash total.</p>" + end
	}
	total, used := int64(m.FC.FlashTotalBytes), m.File.Bytes
	free := total - used
	var b strings.Builder
	b.WriteString(start)
	fmt.Fprintf(&b, "<p>%d bytes used · %d bytes free · %d bytes total</p>", used, free, total)
	switch {
	case result == storage.OutcomeUnknown:
		b.WriteString("<p>Controller outcome unknown. Remaining recording time unknown.</p>")
	case result == storage.OutcomeErased:
		b.WriteString("<p>Erase completed after this snapshot. Remaining recording time unknown.</p>")
	case result != storage.OutcomeRetained:
		b.WriteString("<p>Retention after collection is unconfirmed. Remaining recording time unknown.</p>")
	case free == 0:
		b.WriteString("<p>The controller reported no free space.</p>")
	default:
		low, high, ok := recordingRange(used, free, report)
		if !ok {
			b.WriteString("<p>Remaining recording time unknown. A full scan and three distinct, comparable recordings ending cleanly in this file, each spanning at least 10 seconds, are needed.</p>")
		} else {
			fmt.Fprintf(&b, "<p><strong>Estimated recording time remaining at collection was %d–%d seconds.</strong> Based on the fastest and slowest byte rates across the last three recordings in this file, allowing a 10–20%% margin on free space. Settings and activity can change the rate. Actual recording time may fall outside this range. This does not predict flight duration.</p>", low, high)
		}
	}
	b.WriteString(end)
	return b.String()
}

// Use only the latest consecutive candidates in file order. Never skip a
// damaged tail or substitute an older rate for a clipped inspection.
func recordingRange(used, free int64, report recordinghealth.Report) (int64, int64, bool) {
	n := len(report.Recordings)
	if report.Limited || int64(report.Bytes) != used || n < 3 {
		return 0, 0, false
	}
	recent := report.Recordings[n-3:]
	var slow, fast float64
	for i, r := range recent {
		if r.State != "ended" || r.DuplicateOf != 0 || r.Gap != "" || r.Bytes <= 0 ||
			r.SpanUS == nil || *r.SpanUS < 10_000_000 || r.Samples < 101 ||
			r.MaxIntervalUS == 0 || r.MaxIntervalUS > 100_000 ||
			uint64(r.MaxIntervalUS)*uint64(r.Samples-1) > 4*(*r.SpanUS) ||
			r.Header.LayoutSHA256 != recent[0].Header.LayoutSHA256 || !maps.Equal(r.Header.Config, recent[0].Header.Config) {
			return 0, 0, false
		}
		// Count padding up to the next header as occupied space too.
		end := report.Bytes
		if i+1 < len(recent) {
			end = recent[i+1].Offset
		}
		if r.Offset < 0 || end-r.Offset < r.Bytes {
			return 0, 0, false
		}
		rate := float64(end-r.Offset) * 1e6 / float64(*r.SpanUS)
		if i == 0 || rate < slow {
			slow = rate
		}
		fast = max(fast, rate)
	}
	budget := float64(free)
	return int64(budget * 0.8 / fast), int64(budget * 0.9 / slow), true
}
