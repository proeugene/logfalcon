package recordinghealth

import (
	"bytes"
	"strconv"
	"strings"
)

type problem struct{ state, reason string }

var (
	badHeader   = &problem{"malformed", "Required header fields are missing, conflicting or invalid."}
	otherLayout = &problem{"unsupported", "This version, interval or field layout is outside the supported subset."}
	shortFrame  = &problem{"interrupted", "A frame ended before all fields were available."}
	badValue    = &problem{"malformed", "A field has an invalid width or its value would overflow."}
)

type schema struct {
	step, period int
	i, p         []string
	slow         bool
}

func readHeader(data []byte, header *Header) (schema, []byte, *problem) {
	var s schema
	h := map[string]string{}
	body := data[len(Product):]
	for bytes.HasPrefix(body, []byte("H ")) {
		remaining := MaxHeader - (len(data) - len(body))
		line, _, ok := bytes.Cut(body[:min(len(body), remaining, 8193)], []byte("\n"))
		if !ok {
			if len(body) >= remaining || len(body) > 8192 {
				return s, nil, &problem{"limited", "Header size or line length limit reached."}
			}
			return s, nil, &problem{"interrupted", "The header ends mid-line."}
		}
		body = body[len(line)+1:]
		k, v, ok := strings.Cut(string(line[2:]), ":")
		if !ok || k == "" || strings.TrimSpace(k) != k || bytes.IndexByte(line, 0) >= 0 {
			return s, nil, badHeader
		}
		switch k {
		case "Product":
			return s, nil, badHeader
		case "Data version", "I interval", "P interval", "P ratio", "Field I name", "Field I signed", "Field I predictor", "Field I encoding", "Field P predictor", "Field P encoding", "Field S name", "Field S signed", "Field S predictor", "Field S encoding":
			if _, seen := h[k]; seen || v == "" {
				return s, nil, badHeader
			}
			h[k] = v
		default:
			if header != nil && configKey(k) {
				if _, seen := h[k]; seen {
					h[k] = ""
				} else {
					h[k] = v
				}
			}
			if strings.HasPrefix(k, "Field I ") || strings.HasPrefix(k, "Field P ") || strings.HasPrefix(k, "Field S ") {
				return s, nil, otherLayout
			}
		}
	}
	if header != nil {
		*header = declarations(h)
	}
	if h["Data version"] == "" {
		return s, nil, badHeader
	}
	if h["Data version"] != "2" {
		return s, nil, otherLayout
	}
	interval, step := positive(h["I interval"]), positive(h["P interval"])
	if interval == 0 || step == 0 || interval%step != 0 {
		return s, nil, otherLayout
	}
	s.step, s.period = step, interval/step
	if ratio, ok := h["P ratio"]; ok && positive(ratio) != s.period {
		return s, nil, badHeader
	}
	names := strings.Split(h["Field I name"], ",")
	if len(names) < 2 || len(names) > 256 || names[0] != "loopIteration" || names[1] != "time" {
		return s, nil, otherLayout
	}
	seen := map[string]bool{}
	for _, name := range names {
		if name == "" || seen[name] {
			return s, nil, badHeader
		}
		seen[name] = true
	}
	s.i = strings.Split(h["Field I encoding"], ",")
	s.p = strings.Split(h["Field P encoding"], ",")
	signed := strings.Split(h["Field I signed"], ",")
	ip, pp := strings.Split(h["Field I predictor"], ","), strings.Split(h["Field P predictor"], ",")
	for _, fields := range [][]string{s.i, s.p, signed, ip, pp} {
		if len(fields) != len(names) {
			return s, nil, badHeader
		}
	}
	if s.p[0] != "9" || s.p[1] != "0" || pp[0] != "6" || pp[1] != "2" {
		return s, nil, otherLayout
	}
	for j := range names {
		if j < 2 {
			if signed[j] != "0" || s.i[j] != "1" || ip[j] != "0" {
				return s, nil, otherLayout
			}
			continue
		}
		if (signed[j] != "0" && signed[j] != "1") || !scalar(s.i[j]) || !scalar(s.p[j]) || !predictor(ip[j]) || !predictor(pp[j]) {
			return s, nil, otherLayout
		}
	}
	s.slow = h["Field S name"] == "flightModeFlags,stateFlags,failsafePhase,rxSignalReceived,rxFlightChannelsValid" &&
		h["Field S signed"] == "0,0,0,0,0" && h["Field S encoding"] == "1,1,7,7,7" && h["Field S predictor"] == "0,0,0,0,0"
	count := 0
	for _, key := range []string{"Field S name", "Field S signed", "Field S predictor", "Field S encoding"} {
		if h[key] != "" {
			count++
		}
	}
	if count > 0 && count < 4 {
		return s, nil, badHeader
	}
	if count == 4 && !s.slow {
		return s, nil, otherLayout
	}
	return s, body, nil
}

func positive(v string) int {
	n, err := strconv.ParseUint(v, 10, 16)
	if err != nil || strconv.FormatUint(n, 10) != v {
		return 0
	}
	return int(n)
}
func scalar(v string) bool { return v == "0" || v == "1" || v == "3" }
func predictor(v string) bool {
	n, err := strconv.Atoi(v)
	return err == nil && n >= 0 && n <= 11 && strconv.Itoa(n) == v
}
