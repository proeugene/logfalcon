// Package jsoncheck guards structured inputs before decoding into Go structs.
package jsoncheck

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
)

// Unique accepts one JSON value with case-insensitively unique ASCII keys.
// Both the private settings journal and exported diagnostics use ASCII field names.
func Unique(raw []byte) bool { return check(raw, false) }

// JournalEvent also handles the repeated top-level version attribute emitted
// by earlier startup logs. It is never used to decide transfer outcomes.
func JournalEvent(raw []byte) bool { return check(raw, true) }

// Reject duplicate JSON keys, including differently cased aliases accepted
// by encoding/json. Otherwise a second state could conceal a failure.
func check(raw []byte, journal bool) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value func(int) bool
	value = func(depth int) bool {
		if depth > 16 {
			return false
		}
		t, err := d.Token()
		if err != nil {
			return false
		}
		switch t {
		case json.Delim('{'), json.Delim('['):
			seen := map[string]bool{}
			for d.More() {
				if t == json.Delim('{') {
					k, err := d.Token()
					key, ok := k.(string)
					for _, ch := range key {
						if ch > 127 {
							return false
						}
					}
					key = strings.ToLower(key)
					// Older startup logs repeat version, which never controls a verdict.
					if err != nil || !ok || (seen[key] && (!journal || depth != 0 || key != "version")) {
						return false
					}
					seen[key] = true
				}
				if !value(depth + 1) {
					return false
				}
			}
			_, err = d.Token()
			return err == nil
		}
		return true
	}
	if !value(0) {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}
