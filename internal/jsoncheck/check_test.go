package jsoncheck

import (
	"strings"
	"testing"
)

func TestStructuredInputs(t *testing.T) {
	for _, tc := range []struct {
		data          string
		strict, event bool
	}{
		{`{"items":[{"id":1},{"id":2}],"name":"Łódź"}`, true, true},
		{`{"state":"error","State":"complete"}`, false, false},
		{`{"ſtate":"error"}`, false, false},
		{`{"version":1,"version":2}`, false, true},
		{`{"nested":{"version":1,"version":2}}`, false, false},
		{`{"a":1,"\u0061":2}`, false, false},
		{"{}{}", false, false}, {"[]]", false, false}, {"{", false, false},
		{strings.Repeat("[", 17) + "0" + strings.Repeat("]", 17), false, false},
	} {
		if Unique([]byte(tc.data)) != tc.strict || JournalEvent([]byte(tc.data)) != tc.event {
			t.Errorf("incorrect validation for %q", tc.data)
		}
	}
}

func TestOutcomeFlagsOnlyAtEvidencePaths(t *testing.T) {
	for _, fields := range []string{`{}`, `{"erase_completed":false}`, `{"other":{"erase_attempted":null}}`} {
		if !Manifest([]byte(fields)) || !Status([]byte(`{"saved_copy":`+fields+`}`)) {
			t.Errorf("rejected %s", fields)
		}
	}
	for _, fields := range []string{`{"ERASE_COMPLETED":null}`, `{"erase_attempted":null}`, `{"controller_data_retained":null}`, `{"erase_completed":"yes"}`} {
		if !Unique([]byte(fields)) || !Status([]byte(fields)) || Manifest([]byte(fields)) || Status([]byte(`{"SAVED_COPY":`+fields+`}`)) {
			t.Errorf("wrong scope for %s", fields)
		}
	}
}
