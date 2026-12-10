package web

import (
	_ "embed"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/proeugene/logfalcon/internal/storage"
	"github.com/proeugene/logfalcon/internal/util"
)

//go:embed library.css
var libraryCSS string

const libraryPageSize = 25

// Search is deliberately independent of the dashboard's paged path. Only
// one metadata walk can be active, even if multiple phones request a refresh.
var libraryScan = make(chan struct{}, 1)

type libraryRow struct {
	ID, Name, Title, Outing, Date, Day, Quad, Firmware, Label, Tone, Notes, Start, Download, Match string
	Size                                                                                           int64
	Headers                                                                                        int
	Available, Starred, BadNotes, Duplicate, NoMatch                                               bool
}

type fleetEntry struct {
	Key, Name, Last, Firmware  string
	Count, Missing, Duplicates int
	Bytes                      int64
}

type libraryView struct {
	Filters                                              url.Values
	CSRF, Previous, Next, Disk                           string
	Preview, Partial                                     bool
	Fleet                                                []*fleetEntry
	Firmware, Outings                                    []string
	Rows                                                 []libraryRow
	Page, Pages, Total, Matches, Missing, DuplicateCount int
	Bytes                                                int64
}

func libraryFilters(query string) (url.Values, int, error) {
	invalid := fmt.Errorf("invalid library filters")
	if len(query) > 4096 {
		return nil, 0, invalid
	}
	q, err := url.ParseQuery(query)
	if err != nil {
		return nil, 0, invalid
	}
	page := 1
	for key, values := range q {
		if len(values) != 1 || len(values[0]) > 512 || !utf8.ValidString(values[0]) || strings.ContainsAny(values[0], "\x00\r\n") {
			return nil, 0, invalid
		}
		v := values[0]
		if v == "" {
			q.Del(key)
			continue
		}
		switch key {
		case "q", "quad", "firmware", "outing":
		case "date":
			if _, err := time.Parse(time.DateOnly, v); err != nil {
				return nil, 0, invalid
			}
		case "status":
			switch v {
			case "favourite", "duplicate", "missing", "available", "erased", "retained", "no-erase", "unconfirmed", "unknown-time", "unknown":
			default:
				return nil, 0, invalid
			}
		case "page":
			page, err = strconv.Atoi(v)
			if err != nil || page < 1 || page > 10000 {
				return nil, 0, invalid
			}
		default:
			return nil, 0, invalid
		}
	}
	return q, page, nil
}

func (s *Server) handleFavourite(w http.ResponseWriter, r *http.Request) {
	id, ok := s.annotationForm(w, r)
	if !ok {
		return
	}
	value := r.PostForm.Get("favourite")
	q, _, err := libraryFilters(r.PostForm.Get("filters"))
	if err != nil || len(r.PostForm["favourite"]) != 1 || (value != "true" && value != "false") {
		s.sendError(w, r, 400, "Invalid favourite request. Nothing was saved.")
		return
	}
	if err := storage.SetFavourite(s.storagePath, id, value == "true"); err != nil {
		s.sendError(w, r, 503, "Could not confirm the change. Reopen the library to check your favourite.")
		return
	}
	s.invalidateSessionsCache()
	target := url.URL{Path: "/library", RawQuery: q.Encode(), Fragment: id}
	http.Redirect(w, r, target.String(), http.StatusSeeOther)
}

func (s *Server) handleLibrary(w http.ResponseWriter, r *http.Request) {
	q, page, err := libraryFilters(r.URL.RawQuery)
	if err != nil {
		s.sendError(w, r, 400, "Check your search, date and filters.")
		return
	}
	select {
	case libraryScan <- struct{}{}:
	default:
		w.Header().Set("Retry-After", "2")
		s.sendError(w, r, 503, "The library is being read. Try again in a moment.")
		return
	}
	defer func() { <-libraryScan }()
	view := libraryView{Filters: q, Page: page, Preview: s.preview, CSRF: s.csrfToken}
	var rows []libraryRow
	counts := map[string]int{}
	search := strings.ToLower(strings.TrimSpace(q.Get("q")))
	view.Partial, err = storage.WalkLibrary(r.Context(), s.storagePath, func(session *storage.Session) {
		row := summarizeCopy(session, search)
		if row.Match != "" {
			counts[row.Match]++
		}
		rows = append(rows, row)
	})
	if err != nil {
		s.sendError(w, r, 503, "Could not read the flight library. Check storage and retry.")
		return
	}
	if free, err := util.FreeBytes(s.storagePath); err == nil {
		view.Disk = recordingSize(free)
	}
	view.group(rows, counts)
	var body strings.Builder
	body.WriteString("<style>" + libraryCSS + "</style>")
	view.render(&body)
	s.sendHTML(w, r, 200, renderShell("Flight library", "library", s.Version, body.String(), libraryScript))
}

func summarizeCopy(s *storage.Session, search string) libraryRow {
	m := s.Manifest
	row := libraryRow{ID: s.SessionID, Outing: s.Annotation.Outing, Title: recordingTitle(s), Starred: s.Annotation.Favourite, BadNotes: s.AnnotationUnavailable, Available: s.BBLPath != nil, Headers: len(m.Recordings)}
	evidence := s.LibraryEvidence()
	if evidence {
		row.Tone, row.Label, _ = outcome(s)
	} else {
		row.Tone, row.Label = "unknown", "Outcome unknown"
	}
	row.Firmware = map[string]string{"BTFL": "Betaflight", "INAV": "iNav"}[m.FC.Variant]
	if row.Firmware == "" {
		row.Firmware = m.FC.Variant
	}
	if row.Firmware == "" {
		row.Firmware = "Unknown firmware"
	}
	if m.FC.FirmwareVersion != "" {
		row.Firmware += " " + m.FC.FirmwareVersion
	}
	row.Quad = s.FCDir
	if m.FC.UID != "" && m.FC.UID != "unknown" {
		row.Quad = m.FC.Variant + "/" + m.FC.UID
	}
	row.Name = s.Nickname
	for _, header := range m.Recordings {
		if row.Name == "" && len(header.CraftName) <= 120 {
			row.Name = header.CraftName
		}
		if row.Start == "" && storage.ValidRecordingStart(header.StartTime) {
			row.Start = header.StartTime
		}
	}
	if row.Name == "" {
		row.Name = controllerLabel(s.FCDir)
	}
	row.Date = "Collection time unknown"
	if storage.ValidRecordingStart(m.CreatedUTC) {
		t, _ := time.Parse(time.RFC3339Nano, m.CreatedUTC)
		row.Day = t.UTC().Format(time.DateOnly)
		row.Date = t.UTC().Format("15:04:05 UTC")
	} else if len(s.SessionDir) >= 17 {
		if t, err := time.Parse("2006-01-02_150405", s.SessionDir[:17]); err == nil && t.Year() > 0 {
			row.Day = t.Format(time.DateOnly)
			row.Date = t.Format("15:04:05") + " (Pi clock)"
		}
	}
	if row.Available {
		row.Size = m.File.Bytes
		row.Download = "/download/" + url.PathEscape(s.FCDir) + "/" + url.PathEscape(s.SessionDir) + "/raw_flash.bbl"
		if evidence {
			row.Match = fmt.Sprintf("%d/%s", row.Size, m.File.SHA256)
		}
	}
	if search != "" {
		fields := []string{row.ID, row.Quad, row.Firmware, row.Name, row.Title, row.Outing, s.Annotation.Notes, row.Day}
		for _, h := range m.Recordings {
			fields = append(fields, h.CraftName)
		}
		if !strings.Contains(strings.ToLower(strings.Join(fields, "\n")), search) {
			row.NoMatch = true
		}
	}
	notes := []rune(s.Annotation.Notes)
	if len(notes) > 160 {
		notes = append(notes[:160], '…')
	}
	row.Notes = string(notes)
	return row
}

func (v *libraryView) group(rows []libraryRow, counts map[string]int) {
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Day != b.Day {
			return a.Day > b.Day
		}
		if a.Date != b.Date {
			return a.Date > b.Date
		}
		return a.ID > b.ID
	})
	v.Total = len(rows)
	fleet := map[string]*fleetEntry{}
	versions := map[string]bool{}
	outings := map[string]bool{}
	for _, row := range rows {
		entry := fleet[row.Quad]
		if entry == nil {
			entry = &fleetEntry{Key: row.Quad, Name: row.Name, Last: row.Day, Firmware: row.Firmware}
			fleet[row.Quad] = entry
			v.Fleet = append(v.Fleet, entry)
		}
		entry.Count++
		entry.Bytes += row.Size
		v.Bytes += row.Size
		if !row.Available {
			entry.Missing++
			v.Missing++
		}
		row.Duplicate = counts[row.Match] > 1
		if row.Duplicate {
			entry.Duplicates++
			v.DuplicateCount++
		}
		if !versions[row.Firmware] {
			versions[row.Firmware] = true
			v.Firmware = append(v.Firmware, row.Firmware)
		}
		if row.Outing != "" && !outings[row.Outing] {
			outings[row.Outing] = true
			v.Outings = append(v.Outings, row.Outing)
		}
		if row.matches(v.Filters) {
			v.Rows = append(v.Rows, row)
		}
	}
	sort.Strings(v.Firmware)
	sort.Strings(v.Outings)
	v.Matches = len(v.Rows)
	v.Pages = max(1, (v.Matches+libraryPageSize-1)/libraryPageSize)
	v.Page = min(v.Page, v.Pages)
	start := (v.Page - 1) * libraryPageSize
	v.Rows = v.Rows[start:min(start+libraryPageSize, v.Matches)]
	link := func(page int) string {
		q := v.Filters.Clone()
		q.Set("page", strconv.Itoa(page))
		return "/library?" + q.Encode() + "#history"
	}
	if v.Page > 1 {
		v.Previous = link(v.Page - 1)
	}
	if v.Page < v.Pages {
		v.Next = link(v.Page + 1)
	}
}

func (row libraryRow) matches(q url.Values) bool {
	if q.Get("outing") != "" && q.Get("outing") != row.Outing {
		return false
	}
	if row.NoMatch || q.Get("quad") != "" && q.Get("quad") != row.Quad || q.Get("date") != "" && q.Get("date") != row.Day || q.Get("firmware") != "" && q.Get("firmware") != row.Firmware {
		return false
	}
	switch status := q.Get("status"); status {
	case "":
		return true
	case "available":
		return row.Available
	case "missing":
		return !row.Available
	case "duplicate":
		return row.Duplicate
	case "favourite":
		return row.Starred
	case "unknown-time":
		return row.Day == ""
	default:
		return status == row.Tone
	}
}
