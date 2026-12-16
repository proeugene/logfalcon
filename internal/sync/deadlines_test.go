package sync

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/proeugene/logfalcon/internal/config"
	"github.com/proeugene/logfalcon/internal/led"
	"github.com/proeugene/logfalcon/internal/msp"
	"github.com/proeugene/logfalcon/internal/storage"
	goSerial "go.bug.st/serial"
)

// Delay only the first read of each reply, so fragmentation doesn't multiply
// latency. The remaining wire protocol and all file operations are real.
type timedPeer struct {
	*wirePeer
	delay func(code uint16) time.Duration
	pause time.Duration
}

func (p *timedPeer) Write(b []byte) (int, error) {
	d := msp.NewFrameDecoder()
	d.Feed(b)
	p.pause = p.delay(d.Frames[0].Code)
	return p.wirePeer.Write(b)
}

func (p *timedPeer) Read(b []byte) (int, error) {
	time.Sleep(p.pause)
	p.pause = 0
	return p.wirePeer.Read(b)
}

func TestCopyDeadlines(t *testing.T) {
	const size = 64 * 1024
	for _, tc := range []struct {
		name, fault            string
		delay, preflight, poll time.Duration
		result                 SyncResult
		erases                 int
	}{
		{"progress past ten minutes", "", 4700 * time.Millisecond, 0, 0, ResultSuccess, 1},
		{"absolute limit despite progress", "", 4800 * time.Millisecond, 0, 0, ResultError, 0},
		{"rejections do not renew stall window", "wrong-address", 31 * time.Second, 0, 0, ResultError, 0},
		{"late preflight cannot erase", "", 4700 * time.Millisecond, 2 * time.Second, 0, ResultError, 0},
		{"on time erase gets separate confirmation window", "", 4700 * time.Millisecond, 0, 3 * time.Second, ResultSuccess, 1},
		{"late empty reply cannot confirm", "", 0, 0, 5 * time.Second, ResultError, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				o, p := transferFixture(t, size, tc.fault)
				o.Config.EraseAfterSync = true
				o.Config.EraseTimeoutSec = 5
				o.Config.SerialTimeout = 60
				port := &timedPeer{wirePeer: p, delay: func(code uint16) time.Duration {
					switch {
					case code == msp.MSPDataflashRead:
						if s := GetStatus(); s.State != "syncing" {
							t.Errorf("stale status: %+v", s)
						}
						return tc.delay
					case code == msp.MSPDataflashSummary && p.eraseCount > 0:
						return tc.poll
					case code == msp.MSPDataflashSummary && p.requests > 0:
						return tc.preflight
					}
					return 0
				}}
				o.OpenPort = func(string, *goSerial.Mode) (goSerial.Port, error) { return port, nil }
				start := time.Now()
				got := o.Run("fake")
				s := GetStatus()
				if got != tc.result || p.eraseCount != tc.erases || (got == ResultError && s.State != "error") {
					t.Fatalf("result=%v erases=%d status=%+v", got, p.eraseCount, s)
				}
				if got == ResultSuccess && time.Since(start) <= 10*time.Minute {
					t.Fatal("old cutoff not exercised")
				}
				if tc.fault != "" && p.requests != 3 {
					t.Fatalf("stall retried %d times", p.requests)
				}
				if got == ResultError && tc.erases == 0 && tc.preflight == 0 {
					sessions, err := storage.ListSessions(o.Config.StoragePath)
					if err != nil || len(sessions) > 0 || s.SavedCopy != nil {
						t.Fatalf("expired stream published: %+v %v", sessions, err)
					}
				}
			})
		})
	}
}

func TestCopyBudgetAndServiceLimit(t *testing.T) {
	if copyBudget(0) != 10*time.Minute || copyBudget(maxFlashUsedSize) < time.Hour || copyBudget(maxFlashUsedSize) > maxCopyDuration || copyBudget(^uint32(0)) != maxCopyDuration {
		t.Fatal("unsafe copy budget")
	}
	unit, err := os.ReadFile("../../system/logfalcon@.service")
	if err != nil || !bytes.Contains(unit, []byte("\nTimeoutStartSec=131min\n")) || maxCopyDuration+600*time.Second >= 131*time.Minute {
		t.Fatalf("service must outlast copy and erase: %v", err)
	}
}

func TestWatchdogInterruptsBlockedWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := &Orchestrator{}
		p := &blockedReadinessPort{closed: make(chan struct{})}
		c := msp.NewClient(p, time.Second)
		start := time.Now()
		w := o.watchSerial(c, start.Add(maxCopyStall))
		defer w.timer.Stop()
		if c.SendFlashReadRequest(0, 512, false) == nil || time.Since(start) != maxCopyStall || w.advance(time.Now().Add(time.Minute)) {
			t.Fatal("blocked write escaped watchdog")
		}
	})
}

func TestExpiredCopyCannotDispatchErase(t *testing.T) {
	o, p := transferFixture(t, 4096, "")
	w := o.watchSerial(msp.NewClient(p, time.Second), time.Now().Add(-time.Second))
	defer w.timer.Stop()
	if o.waitForErase(w, 32*1024*1024) || p.eraseCount != 0 {
		t.Fatal("expired copy sent erase")
	}
}

func TestReadMetrics(t *testing.T) {
	o, p := transferFixture(t, 1024, "")
	p.fault = "wrong-address"
	port := &timedPeer{wirePeer: p, delay: func(code uint16) time.Duration {
		if code == msp.MSPDataflashRead && p.requests == 1 {
			p.fault = ""
		}
		return 0
	}}
	o.OpenPort = func(string, *goSerial.Mode) (goSerial.Port, error) { return port, nil }
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	if o.Run("fake") != ResultSuccess {
		t.Fatal(GetStatus())
	}
	out := logs.String()
	for _, field := range []string{"requests=3 retries=1 accepted_replies=2 accepted_bytes=1024 short_replies=1 max_reply_bytes=512", "request_total_sec=", "max_request_sec=", "flush_sec=", "stream_sec="} {
		if !strings.Contains(out, field) {
			t.Fatalf("missing metrics %q in %s", field, out)
		}
	}
}

// Includes synthetic MSP framing, 512-byte replies, hashing and local fsync.
// This does not measure USB latency or an appliance's SD card.
func BenchmarkCopyStream(b *testing.B) {
	const size = 1 << 20
	cfg := config.Default()
	o := Orchestrator{Config: cfg, LED: led.NewWithBackend(silentLED{})}
	peer := &wirePeer{data: make([]byte, size)}
	client := msp.NewClient(peer, time.Second)
	client.FCVariant = msp.BTFLVariant
	path := filepath.Join(b.TempDir(), "raw_flash.bbl.partial")
	old := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	defer slog.SetDefault(old)
	ConfigureStatus("")
	b.SetBytes(size)
	b.ReportAllocs()
	for b.Loop() {
		writer, err := storage.NewStreamWriter(path)
		if err != nil {
			b.Fatal(err)
		}
		if o.readFlash(client, writer, size, time.Now().Add(copyBudget(size))) != nil {
			b.Fatal(GetStatus())
		}
	}
}

func TestFreshnessTracksUpdatesAcrossLongTransfers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o, _ := transferFixture(t, 1, "")
		if err := BeginTransfer("fake"); err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= 15; i++ {
			time.Sleep(time.Minute)
			SetStatusSync("syncing", i, "copy", uint32(i), 100, 1, 100-i)
			if got := ReadStatus(o.Config.StatusPath); got.State != "syncing" {
				t.Fatalf("progressing copy interrupted at minute %d: %+v", i, got)
			}
		}
		SetStatus("erasing", 0, "erase")
		time.Sleep(600 * time.Second)
		if got := GetStatus(); got.State != "erasing" {
			t.Fatalf("maximum erase window interrupted: %+v", got)
		}
		time.Sleep(61 * time.Second)
		if got := GetStatus(); got.State != "interrupted" {
			t.Fatalf("stale status still active: %+v", got)
		}
	})
}

type stuckPort struct {
	goSerial.Port
	release chan struct{}
}

func (p *stuckPort) Write([]byte) (int, error) { <-p.release; return 0, os.ErrClosed }
func (p *stuckPort) Close() error              { <-p.release; return nil }

func TestDeadlineFallbackIndependentOfPortClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		armed := make(chan struct{})
		o := Orchestrator{OnSerialTimeout: func() { close(armed) }}
		p := &stuckPort{release: make(chan struct{})}
		c := msp.NewClient(p, time.Second)
		start := time.Now()
		w := o.watchSerial(c, start.Add(maxCopyStall))
		defer w.timer.Stop()
		go func() { _ = c.SendFlashReadRequest(0, 512, false) }()
		select {
		case <-armed:
			if time.Since(start) != maxCopyStall {
				t.Error("unexpected timeout")
			}
		case <-time.After(maxCopyStall + time.Second):
			t.Error("fallback blocked by driver")
		}
		close(p.release)
	})
}
