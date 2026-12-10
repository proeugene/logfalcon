// Package jsoncheck guards structured inputs before decoding into Go structs.
package jsoncheck

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
)

type scope uint8

const (
	plain scope = iota
	journal
	status
	outcome
	flag
)

// Unique accepts one JSON value with case-insensitively unique ASCII keys.
// Both the private settings journal and exported diagnostics use ASCII field names.
func Unique(raw []byte) bool { return check(raw, plain) }

// JournalEvent also handles the repeated top-level version attribute emitted
// by earlier startup logs. It is never used to decide transfer outcomes.
func JournalEvent(raw []byte) bool { return check(raw, journal) }

// Manifest and Status also require explicit outcome flags to be booleans.
// A missing legacy flag is allowed, but encoding/json silently treats null
// as an unchanged bool, which could turn conflicting evidence into success.
func Manifest(raw []byte) bool { return check(raw, outcome) }
func Status(raw []byte) bool   { return check(raw, status) }

// Reject duplicate JSON keys, including differently cased aliases accepted
// by encoding/json. Otherwise a second state could conceal a failure.
func check(raw []byte, root scope) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value func(int, scope) bool
	value = func(depth int, current scope) bool {
		if depth > 16 {
			return false
		}
		t, err := d.Token()
		if err != nil {
			return false
		}
		if current == flag {
			_, ok := t.(bool)
			return ok
		}
		switch t {
		case json.Delim('{'), json.Delim('['):
			seen := map[string]bool{}
			for d.More() {
				child := plain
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
					if err != nil || !ok || (seen[key] && (current != journal || key != "version")) {
						return false
					}
					seen[key] = true
					switch {
					case current == status && key == "saved_copy":
						child = outcome
					case current == outcome && (key == "erase_attempted" || key == "erase_completed" || key == "controller_data_retained"):
						child = flag
					}
				}
				if !value(depth+1, child) {
					return false
				}
			}
			_, err = d.Token()
			return err == nil
		}
		return true
	}
	if !value(0, root) {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}
