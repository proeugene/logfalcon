// Package blackbox inspects offline dumps. Its evidence is never a copy or
// erase precondition. Byte signatures can occur inside undecoded frame data.
package blackbox

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"

	"github.com/proeugene/logfalcon/internal/storage"
)

const (
	product     = "H Product:Blackbox flight data recorder by Nicholas Sherlock\n"
	endEvent    = "E\xffEnd of log\x00"
	maxHeaders  = 256
	headerLimit = 64 << 10
)

type Report struct {
	ReferenceSHA256 string      `json:"reference_sha256,omitempty"`
	Bytes           int64       `json:"bytes"`
	SHA256          string      `json:"sha256"`
	Recordings      []Recording `json:"recordings"`
}

type Recording struct {
	Firmware         string                  `json:"firmware,omitempty"`
	Span             *SampleSpan             `json:"initial_i_span,omitempty"`
	DuplicateOf      int                     `json:"duplicate_of,omitempty"`
	MatchInReference int                     `json:"match_in_reference,omitempty"`
	Number           int                     `json:"number"`
	Header           storage.RecordingHeader `json:"header"`
	Limit            int64                   `json:"limit_exclusive"` // next Product marker or EOF
	EndEvents        int                     `json:"end_events"`
	End              int64                   `json:"first_end_exclusive,omitempty"`
	Evidence         string                  `json:"evidence"`
	Sample           *Sample                 `json:"initial_i_sample,omitempty"`
	ExtractSHA256    string                  `json:"extract_sha256,omitempty"`
}

type candidate struct {
	Recording
	prefix       []byte
	digest       hash.Hash
	trailingData bool
}

// split streams ordinary spans and whole markers. Keep a possible partial
// marker across reads, including when the underlying reader returns one byte.
func split(data []byte, eof bool) (int, []byte, error) {
	if len(data) == 0 {
		return 0, nil, nil
	}
	for i := 0; i < len(data); i++ {
		var marker string
		switch data[i] {
		case 'H':
			marker = product
		case 'E':
			marker = endEvent
		default:
			continue
		}
		if len(data)-i < len(marker) {
			if eof || !bytes.HasPrefix([]byte(marker), data[i:]) {
				continue
			}
			if i == 0 {
				return 0, nil, nil
			}
		} else if !bytes.HasPrefix(data[i:], []byte(marker)) {
			continue
		}
		if i > 0 {
			return i, data[:i], nil
		}
		return len(marker), data[:len(marker)], nil
	}
	return len(data), data, nil
}

func Inspect(src io.Reader) (Report, error) {
	report := Report{Recordings: []Recording{}}
	whole := sha256.New()
	scanner := bufio.NewScanner(io.TeeReader(src, whole))
	scanner.Split(split)
	var active *candidate
	finish := func() {
		if active != nil {
			active.Limit = report.Bytes
			active.assess()
			report.Recordings = append(report.Recordings, active.Recording)
		}
	}
	for scanner.Scan() {
		token := scanner.Bytes()
		if bytes.Equal(token, []byte(product)) {
			finish()
			if len(report.Recordings) >= maxHeaders {
				return Report{}, errors.New("more than 256 Product markers, inspection stopped")
			}
			active = &candidate{digest: sha256.New()}
			active.Number = len(report.Recordings) + 1
			active.Header.Offset = report.Bytes
		}
		report.Bytes += int64(len(token))
		if active == nil {
			continue
		}
		if active.EndEvents == 0 {
			active.digest.Write(token)
			if bytes.Equal(token, []byte(endEvent)) {
				active.End = report.Bytes
			} else {
				active.prefix = append(active.prefix, token[:min(len(token), headerLimit+sampleLookahead-len(active.prefix))]...)
			}
		} else if !allPadding(token) {
			active.trailingData = true
		}
		if bytes.Equal(token, []byte(endEvent)) {
			active.EndEvents++
		}
	}
	if err := scanner.Err(); err != nil {
		return Report{}, err
	}
	finish()
	report.SHA256 = hex.EncodeToString(whole.Sum(nil))
	report.markDuplicates()
	return report, nil
}

func (c *candidate) assess() {
	offset := c.Header.Offset
	headers := storage.ReadHeaderPrefix(bytes.NewReader(c.prefix))
	if len(headers) != 1 {
		c.Evidence = "ambiguous_header"
		return
	}
	c.Header = headers[0]
	c.Header.Offset = offset
	body := c.prefix[len(product):]
	var encoding, predictor []byte
	var fields int
	version := false
	var firmwareSeen, craftSeen, timeSeen bool
	var signed []byte
	for bytes.HasPrefix(body, []byte("H ")) {
		line, rest, ok := bytes.Cut(body, []byte("\n"))
		if !ok || len(line) > 8192 || len(c.prefix)-len(rest) > headerLimit || bytes.IndexByte(line, 0) >= 0 || !bytes.Contains(line, []byte(":")) {
			c.Evidence = "ambiguous_header"
			return
		}
		switch {
		case bytes.HasPrefix(line, []byte("H Firmware revision:")):
			value := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("H Firmware revision:")))
			if firmwareSeen || !printable(value) {
				c.Firmware = ""
			} else {
				c.Firmware = string(value)
			}
			firmwareSeen = true
		case bytes.HasPrefix(line, []byte("H Craft name:")):
			if craftSeen {
				c.Header.CraftName = ""
			}
			craftSeen = true
		case bytes.HasPrefix(line, []byte("H Log start datetime:")):
			if timeSeen {
				c.Header.StartTime = ""
			}
			timeSeen = true
		case bytes.HasPrefix(line, []byte("H Field I signed:")):
			if signed != nil {
				c.Evidence = "ambiguous_header"
				return
			}
			signed = bytes.TrimPrefix(line, []byte("H Field I signed:"))
		case bytes.HasPrefix(line, []byte("H Field I name:")):
			fields = 1 + bytes.Count(line, []byte(","))
		case bytes.HasPrefix(line, []byte("H Data version:")):
			if version || string(line) != "H Data version:2" {
				c.Evidence = "unsupported_header"
				return
			}
			version = true
		case bytes.HasPrefix(line, []byte("H Field I predictor:")):
			if predictor != nil {
				c.Evidence = "ambiguous_header"
				return
			}
			predictor = bytes.TrimPrefix(line, []byte("H Field I predictor:"))
		case bytes.HasPrefix(line, []byte("H Field I encoding:")):
			if encoding != nil {
				c.Evidence = "ambiguous_header"
				return
			}
			encoding = bytes.TrimPrefix(line, []byte("H Field I encoding:"))
		}
		body = rest
	}
	switch {
	case c.EndEvents > 1 || c.trailingData:
		c.Evidence = "ambiguous_end"
	case allPadding(body):
		c.Evidence = "header_only"
	case !version || c.Header.Gyro == nil || !validEncoding(encoding, fields) || !validPredictor(predictor, fields) || !validSigned(signed, fields):
		c.Evidence = "ambiguous_header"
	case body[0] != 'I':
		c.Evidence = "unrecognized_body"
	default:
		if issue := c.readSamples(body, encoding); issue != "" {
			c.Evidence = issue
			return
		}
		if c.EndEvents == 0 {
			c.Evidence = "missing_end"
			return
		}
		c.Evidence = "end_marker_found"
		c.ExtractSHA256 = hex.EncodeToString(c.digest.Sum(nil))
	}
}

// Byte-wise comparison matters here. UTF-8 trimming equates malformed bytes.
func allPadding(data []byte) bool {
	for _, b := range data {
		if b != 0 && b != 0xff {
			return false
		}
	}
	return true
}

func printable(value []byte) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for _, v := range value {
		if v < 32 || v > 126 {
			return false
		}
	}
	return true
}
