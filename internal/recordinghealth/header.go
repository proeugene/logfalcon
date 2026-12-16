package recordinghealth

import (
	"bytes"
	"crypto/sha256"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const MaxHeader = 64 << 10

// Header records declarations only. A nil Fields means the list was unreadable.
type Header struct {
	LayoutSHA256 [sha256.Size]byte
	Fields       *Fields
	Config       map[string]string
}

type Fields struct {
	Filtered, Unfiltered uint8
	Motors, RPM          []int
}

// ReferenceHeader accepts only an exact marker at the supplied offset.
func ReferenceHeader(data []byte) Header {
	var h Header
	if bytes.HasPrefix(data, []byte(Product)) {
		_, _, _ = readHeader(data, &h)
	}
	return h
}

// Only display selected bounded, printable declarations. Header text is untrusted.
func configKey(k string) bool {
	switch k {
	case "Firmware revision", "Data version", "I interval", "P interval", "P ratio", "looptime", "pid_process_denom", "gyro_sync_denom", "gyro_lpf1_static_hz", "gyro_lpf2_static_hz", "dterm_lpf1_static_hz", "dterm_lpf2_static_hz", "rollPID", "pitchPID", "yawPID", "motor_pwm_protocol", "motor_poles", "dshot_bidir", "debug_mode", "rc_rates", "rates":
		return true
	}
	return false
}

func declarations(values map[string]string) Header {
	h := Header{Config: map[string]string{}}
	// Compare every supported frame declaration, including long field lists.
	// readHeader rejects embedded NUL bytes, so separators are unambiguous.
	var layout strings.Builder
	for _, k := range slices.Sorted(maps.Keys(values)) {
		v := values[k]
		if strings.HasPrefix(k, "Field ") {
			layout.WriteString(k + "\x00" + v + "\x00")
		}
		if configKey(k) && len(v) <= 96 && strings.TrimSpace(v) != "" && strings.IndexFunc(v, func(r rune) bool { return r < ' ' || r > '~' }) < 0 {
			h.Config[k] = v
		}
	}
	h.LayoutSHA256 = sha256.Sum256([]byte(layout.String()))
	h.Fields = fields(values["Field I name"])
	return h
}

var validName = regexp.MustCompile(`^[A-Za-z_][A-Za-z_0-9]*(\[(0|[1-9][0-9]*)\])?$`)

func fields(list string) *Fields {
	if list != "loopIteration,time" && !strings.HasPrefix(list, "loopIteration,time,") {
		return nil
	}
	f := new(Fields)
	seen := map[string]bool{}
	for name := range strings.SplitSeq(list, ",") {
		if len(seen) >= 256 || seen[name] || !validName.MatchString(name) {
			return nil
		}
		seen[name] = true
		base, index, _ := strings.Cut(name, "[")
		switch base {
		case "gyroADC", "gyroUnfilt", "motor", "eRPM":
		default:
			continue
		}
		n, err := strconv.Atoi(strings.TrimSuffix(index, "]"))
		if err != nil || n > 31 {
			return nil
		}
		switch base {
		case "gyroADC", "gyroUnfilt":
			if n > 2 {
				return nil
			}
			if base == "gyroADC" {
				f.Filtered |= 1 << n
			} else {
				f.Unfiltered |= 1 << n
			}
		case "motor":
			f.Motors = append(f.Motors, n)
		case "eRPM":
			f.RPM = append(f.RPM, n)
		}
	}
	return f
}
