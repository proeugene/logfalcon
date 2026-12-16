package sync

import (
	"log/slog"
	"time"

	"github.com/proeugene/logfalcon/internal/msp"
)

const (
	// Allow setup and publication overhead plus 20 KiB/s of useful data.
	// This is a policy allowance, not a measured controller throughput.
	copyOverhead     = 10 * time.Minute
	minCopyRate      = 20 * 1024
	maxCopyDuration  = 2 * time.Hour
	maxPhaseDuration = 5 * time.Minute
	maxCopyStall     = 90 * time.Second
)

func copyBudget(size uint32) time.Duration {
	return min(maxCopyDuration, copyOverhead+time.Duration(size)*time.Second/minCopyRate)
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// The MSP deadline rejects late replies and writes. Closing the same port
// attempts to interrupt blocked serial I/O. Only the copy goroutine moves
// the deadline, and it must never revive a timer that already fired.
type serialWatchdog struct {
	client   *msp.Client
	deadline time.Time
	timer    *time.Timer
}

func (o *Orchestrator) watchSerial(client *msp.Client, deadline time.Time) *serialWatchdog {
	client.SetDeadline(deadline)
	return &serialWatchdog{client, deadline, time.AfterFunc(time.Until(deadline), func() {
		// On Linux, closing a descriptor need not interrupt a write already
		// in the kernel. Arm the independent fallback before calling Close.
		if o.OnSerialTimeout != nil {
			o.OnSerialTimeout()
		}
		_ = client.Close()
	})}
}

func (w *serialWatchdog) advance(deadline time.Time) bool {
	if !w.timer.Stop() {
		return false
	}
	now := time.Now()
	if !now.Before(w.deadline) || !now.Before(deadline) {
		return false
	}
	w.deadline = deadline
	w.client.SetDeadline(deadline)
	w.timer.Reset(time.Until(deadline))
	return true
}

// Accumulate only aggregates, even on failed copies with many short replies.
type readMetrics struct {
	attempts, retries, accepted, bytes, short, largest int
	wait, slowest, flush                               time.Duration
}

func (m *readMetrics) record(start time.Time, replyBytes int, requested uint32, valid bool) {
	elapsed := time.Since(start)
	m.wait += elapsed
	m.slowest = max(m.slowest, elapsed)
	if valid {
		m.accepted++
		m.bytes += replyBytes
		m.largest = max(m.largest, replyBytes)
		if uint32(replyBytes) < requested {
			m.short++
		}
	}
}

func (m *readMetrics) log(start time.Time) {
	slog.Info("flash read metrics", "requests", m.attempts, "retries", m.retries,
		"accepted_replies", m.accepted, "accepted_bytes", m.bytes, "short_replies", m.short,
		"max_reply_bytes", m.largest, "request_total_sec", m.wait.Seconds(),
		"max_request_sec", m.slowest.Seconds(), "flush_sec", m.flush.Seconds(),
		"stream_sec", time.Since(start).Seconds())
}
