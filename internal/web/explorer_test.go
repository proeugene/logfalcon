package web

import (
	"html"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/proeugene/logfalcon/internal/recordinghealth"
	"github.com/proeugene/logfalcon/internal/storage"
)

func TestExplorerLocalHandover(t *testing.T) {
	s, root, id := annotationFixture(t)
	raw := extractFirst + "\xff" + extractSecond
	m := healthFixture(t, root, id, raw, extractUID)
	w := extractGet(s, explorerURL(id))
	body := w.Body.String()
	if w.Code != 200 || w.Header().Get("Referrer-Policy") != "same-origin" || w.Header().Get("X-DNS-Prefetch-Control") != "off" {
		t.Fatal(w.Code, w.Header())
	}
	if strings.Count(body, "https://app.betaflight.com") != 1 {
		t.Fatal("expected a single app link")
	}
	for _, want := range []string{`href="https://app.betaflight.com/" rel="noopener noreferrer" referrerpolicy="no-referrer"`, `id="original" href="/download/` + id + "/raw_flash.bbl", `name="dump" value="` + m.File.SHA256 + `"`, `name="csrf_token" value="` + s.csrfToken + `"`, "Choose individual recordings (2)", "Full recording health", "No file is sent", "Last in file first"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s", want)
		}
	}
	choices := recordinghealth.Inspect([]byte(raw), false).Recordings
	first, second := strings.Index(body, html.EscapeString(extractionURL(id, choices[0], m.File.SHA256))), strings.Index(body, html.EscapeString(extractionURL(id, choices[1], m.File.SHA256)))
	if second < 0 || first <= second {
		t.Fatal("unexpected download link order")
	}
	for _, path := range []string{explorerURL(id) + "&session=x", explorerURL(id) + "&offset=0", explorerURL("../x"), explorerURL("fc/no-file")} {
		if r := extractGet(s, path); r.Code != 404 {
			t.Errorf("accepted %s", path)
		}
	}
}

func TestExplorerOriginalOnly(t *testing.T) {
	s, root, id := annotationFixture(t)
	check := func(want string) string {
		t.Helper()
		w := extractGet(s, explorerURL(id))
		body := w.Body.String()
		if w.Code != 200 || !strings.Contains(body, want) || !strings.Contains(body, `id="original"`) || strings.Contains(body, `id="extract-form"`) || strings.Contains(body, `data-link="original"`) || strings.Contains(body, "Estimated recording time remaining") {
			t.Fatalf("expected original alone with %q, code %d", want, w.Code)
		}
		return body
	}
	if strings.Contains(check("No supported recording header"), "Full recording health") {
		t.Fatal("legacy link to unsupported health page")
	}
	healthFixture(t, root, id, extractFirst+extractHeader, extractUID)
	check("could not be verified")
	healthFixture(t, root, id, extractFirst+strings.Repeat("\xff", recordinghealth.InspectBytes), extractUID)
	check("exceeds the 8 MiB")
	healthFixture(t, root, id, extractFirst, extractUID)
	path := filepath.Join(root, id, storage.RawFlashFilename)
	changed := strings.Replace(extractFirst, "I\x00\x01", "I\x00\x02", 1)
	if err := os.WriteFile(path, []byte(changed), 0600); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(check("differs from its recorded SHA-256"), "Full recording health") || healthGet(s, id).Code != 409 {
		t.Fatal("health accepted a same-length replacement")
	}
	if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if extractGet(s, explorerURL(id)).Code != 409 {
		t.Fatal("length change accepted")
	}
}

func TestViewerReadiness(t *testing.T) {
	var b strings.Builder
	f := &recordinghealth.Fields{Filtered: 7, Unfiltered: 7, Motors: []int{0, 1}, RPM: []int{1, 0}}
	c := recordinghealth.Recording{Header: recordinghealth.Header{Fields: f}, Gap: "<gap>"}
	report := recordinghealth.Report{Recordings: []recordinghealth.Recording{c}}
	writeReadiness(&b, report)
	if !strings.Contains(b.String(), "Both gyro sets") || !strings.Contains(b.String(), "indices match") || !strings.Contains(b.String(), "&lt;gap&gt;") {
		t.Fatal(b.String())
	}
	b.Reset()
	f.RPM = nil
	f.Filtered = 3
	writeReadiness(&b, report)
	if !strings.Contains(b.String(), "indices differ") || strings.Contains(b.String(), "Both gyro sets") {
		t.Fatal(b.String())
	}
}
