package web

import (
	"bytes"
	"compress/gzip"
	"io"
	"strconv"
	"strings"
	"sync"
)

// An encoder uses about a megabyte on amd64. Encode before sending the
// response so one encoder can serve concurrent requests without making
// them wait for a slow network writer.
var gzipEncoder = struct {
	sync.Mutex
	writer *gzip.Writer
}{writer: gzip.NewWriter(io.Discard)}

func gzipBody(body []byte) []byte {
	var compressed bytes.Buffer
	gzipEncoder.Lock()
	defer gzipEncoder.Unlock()
	gzipEncoder.writer.Reset(&compressed)
	// Writes to bytes.Buffer do not return errors.
	_, _ = gzipEncoder.writer.Write(body)
	_ = gzipEncoder.writer.Close()
	gzipEncoder.writer.Reset(io.Discard)
	return compressed.Bytes()
}

func acceptsGzip(headers []string) bool {
	wildcard := false
	for _, header := range headers {
		for item := range strings.SplitSeq(header, ",") {
			coding, params, hasParams := strings.Cut(item, ";")
			coding = strings.ToLower(strings.TrimSpace(coding))
			if coding != "gzip" && coding != "*" {
				continue
			}
			acceptable := !hasParams
			if hasParams {
				name, val, ok := strings.Cut(params, "=")
				if ok && strings.EqualFold(strings.TrimSpace(name), "q") {
					q, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
					acceptable = err == nil && q > 0 && q <= 1
				}
			}
			if coding == "gzip" {
				return acceptable
			}
			wildcard = acceptable
		}
	}
	return wildcard
}
