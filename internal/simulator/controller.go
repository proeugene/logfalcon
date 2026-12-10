// Package simulator runs the collector against an in-memory MSP peer.
// The synthetic data exercises transfer and metadata handling only.
package simulator

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/proeugene/logfalcon/internal/msp"
	"go.bug.st/serial"
)

type scenario struct{ ID, Label, Detail string }

var scenarios = []scenario{
	{"copy", "Copy a recording", "Copy 64 KiB. Run twice to compare identical recordings."},
	{"viewer", "Try Blackbox Viewer handover", "Copy three synthetic recordings. Open Use Blackbox Viewer to try individual downloads, a selected ZIP and the historical flash estimate."},
	{"append", "Add a second recording", "Copy the same 64 KiB plus a second header. Run after a successful single recording."},
	{"duplicate", "Repeat a recording in one dump", "Copy two byte-identical recordings. Look for the duplicate in the inspection."},
	{"truncated", "Recording missing its end", "Copy all reported bytes successfully but omit the recording end marker. Compare the transfer result with the inspection."},
	{"low-space", "Insufficient storage", "Report zero free space to the collector without filling the disk. Existing copies stay intact."},
	{"retry", "Recover after a bad reply", "At 32 KiB, send one incorrect offset. The collector should retry and finish."},
	{"disconnect", "Disconnect halfway", "Drop the link at 32 KiB. The incomplete file should remain unpublished."},
	{"wrong-address", "Reject repeated bad replies", "Return the wrong offset at 32 KiB on every retry."},
	{"empty", "Empty flash", "Report a ready controller with no recorded data."},
	{"busy", "Flash busy", "Report storage that is still in use."},
	{"sd-card", "SD card recording", "Report a controller configured to record on an SD card."},
	{"inav", "Unsupported firmware", "Identify as iNav. The collector should refuse the copy."},
}

func validScenario(id string) bool {
	for _, s := range scenarios {
		if s.ID == id {
			return true
		}
	}
	return false
}

const recordingSize = 64 * 1024

func recording(start string) []byte {
	data := bytes.Repeat([]byte{0xff}, recordingSize)
	copy(data, "H Product:Blackbox flight data recorder by Nicholas Sherlock\n"+
		"H Data version:2\nH Firmware revision:Betaflight 4.5.2 (synthetic)\nH Craft name:Demo Falcon Synthetic\nH Log start datetime:"+start+"\n"+
		"H I interval:8\nH P interval:8\nH P ratio:1\nH looptime:125\n"+
		"H Field I signed:0,0,1,1,1,1,1,1\nH Field P predictor:6,2,1,1,1,1,1,1\nH Field P encoding:9,0,0,0,0,0,0,0\n"+
		"H Field I name:loopIteration,time,gyroADC[0],gyroADC[1],gyroADC[2],gyroUnfilt[0],gyroUnfilt[1],gyroUnfilt[2]\n"+
		"H Field I predictor:0,0,0,0,0,0,0,0\nH Field I encoding:1,1,0,0,0,0,0,0\n"+
		"I\x02\xac\x02\x00\x00\x00\x00\x00\x00"+
		"I\x0a\x94\x0a\x00\x00\x00\x00\x00\x00E\xffEnd of log\x00")
	return data
}

// Use the same supported field layout as recording, with enough samples to
// demonstrate the historical estimate. Signal values are synthetic zeros.
func viewerDump() []byte {
	var out []byte
	for i := range 3 {
		sample := recording(fmt.Sprintf("2026-05-01T10:%02d:00.000+01:00", i))
		header, _, _ := bytes.Cut(sample, []byte("\nI"))
		out = append(out, header...)
		out = append(out, '\n')
		for j := range 10001 {
			out = binary.AppendUvarint(append(out, 'I'), uint64(j*8))
			out = binary.AppendUvarint(out, uint64(j*1000+300+i))
			out = append(out, 0, 0, 0, 0, 0, 0)
		}
		out = append(out, "E\xffEnd of log\x00"...)
	}
	return out
}

// Only the serial operations used by the real MSP client are implemented.
// There is no underlying device and no erase command.
type controller struct {
	serial.Port
	scenario      string
	data, pending []byte
	delay         time.Duration
	injections    int
}

func newController(id string, delay time.Duration) *controller {
	c := &controller{scenario: id, delay: delay}
	if id != "empty" {
		c.data = recording("2026-05-01T10:00:00.000+01:00")
	}
	switch id {
	case "viewer":
		c.data = viewerDump()
	case "duplicate":
		c.data = append(c.data, c.data...)
	case "truncated":
		// The controller reports only the bytes preceding the missing end event.
		c.data, _, _ = bytes.Cut(c.data, []byte("E\xffEnd of log\x00"))
	case "append":
		c.data = append(c.data, recording("2026-05-01T10:08:00.000+01:00")...)
	}
	return c
}

func (*controller) SetReadTimeout(time.Duration) error { return nil }
func (*controller) Close() error                       { return nil }
func (c *controller) Read(dst []byte) (int, error) {
	if len(c.pending) == 0 {
		return 0, io.ErrUnexpectedEOF
	}
	// Fragment replies to exercise the frame decoder across serial reads.
	n := copy(dst, c.pending[:min(233, len(c.pending))])
	c.pending = c.pending[n:]
	return n, nil
}

func (c *controller) Write(packet []byte) (int, error) {
	d := msp.NewFrameDecoder()
	d.Feed(packet)
	if len(d.Frames) != 1 {
		return 0, errors.New("invalid MSP request")
	}
	f := d.Frames[0]
	var payload []byte
	switch f.Code {
	case msp.MSPAPIVersion:
		payload = []byte{0, 1, 46}
	case msp.MSPFCVariant:
		payload = []byte("BTFL")
		if c.scenario == "inav" {
			payload = []byte("INAV")
		}
	case msp.MSPFCVersion:
		payload = []byte{4, 5, 2}
	case msp.MSPUID:
		payload = []byte("SIMULATOR001")
	case msp.MSPBlackboxConfig:
		payload = []byte{1, 1, 1, 1, 0, 0, 0}
		if c.scenario == "sd-card" {
			payload[1] = msp.BlackboxDeviceSDCard
		}
	case msp.MSPDataflashSummary:
		payload = make([]byte, 13)
		payload[0] = 3
		if c.scenario == "busy" {
			payload[0] = 2
		}
		binary.LittleEndian.PutUint32(payload[1:], 16)
		binary.LittleEndian.PutUint32(payload[5:], 1024*1024)
		binary.LittleEndian.PutUint32(payload[9:], uint32(len(c.data)))
	case msp.MSPDataflashRead:
		var err error
		payload, err = c.flashRead(f.Payload)
		if err != nil {
			return 0, err
		}
	default:
		return 0, fmt.Errorf("simulator refuses MSP command %d", f.Code)
	}
	c.pending = msp.EncodeV2(f.Code, payload)
	c.pending[2] = '>'
	return len(packet), nil
}

func (c *controller) flashRead(request []byte) ([]byte, error) {
	if len(request) < 6 {
		return nil, io.ErrUnexpectedEOF
	}
	addr := binary.LittleEndian.Uint32(request)
	size := int(binary.LittleEndian.Uint16(request[4:]))
	if size == 0 || uint64(addr)+uint64(size) > uint64(len(c.data)) {
		return nil, errors.New("invalid simulated flash range")
	}
	time.Sleep(c.delay)
	size = min(size, 512)
	raw := c.data[int(addr) : int(addr)+size]
	if addr >= recordingSize/2 {
		switch {
		case c.scenario == "disconnect":
			return nil, io.ErrClosedPipe
		case c.scenario == "wrong-address", c.scenario == "retry" && c.injections == 0:
			addr++
			c.injections++
		}
	}
	reply := make([]byte, 7+size)
	binary.LittleEndian.PutUint32(reply, addr)
	binary.LittleEndian.PutUint16(reply[4:], uint16(size))
	copy(reply[7:], raw)
	return reply, nil
}
