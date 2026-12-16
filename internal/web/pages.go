package web

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"

	"github.com/proeugene/logfalcon/internal/storage"
)

func (s *Server) recordingsPage(r *http.Request) (string, error) {
	q := r.URL.Query()
	limit := 25
	if q.Get("limit") == "100" {
		limit = 100
	}
	newer := q.Get("newer") != ""
	cursor := q.Get("older")
	if newer {
		cursor = q.Get("newer")
	}
	anchor, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || len(anchor) > 511 || strings.Count(string(anchor), "/") != 1 {
		anchor = nil
		newer = false
	}
	rows, more, err := storage.ListSessionsPage(s.storagePath, string(anchor), newer, limit)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 && len(anchor) > 0 {
		return `<div class="empty-state">No recordings left on this page. <a class="text-link" href="/#saved-logs">See newest recordings</a></div>`, nil
	}
	body := RenderSessions(rows)
	if len(anchor) == 0 && !more && len(rows) <= 25 {
		return body, nil
	}
	var nav strings.Builder
	nav.WriteString(`<nav id="recording-pages" aria-label="Saved recordings"><p class="field-hint">Selections apply to this page only.</p>`)
	link := func(direction, label string, row *storage.Session) {
		fmt.Fprintf(&nav, `<a class="btn" href="/?limit=%d&amp;%s=%s#saved-logs">%s</a> `, limit, direction, base64.RawURLEncoding.EncodeToString([]byte(row.SessionID)), label)
	}
	if len(anchor) > 0 {
		fmt.Fprintf(&nav, "<a class=\"btn\" href=\"/?limit=%d#saved-logs\">Newest</a> ", limit)
	}
	if newer && more || !newer && len(anchor) > 0 {
		link("newer", "Newer", rows[0])
	}
	if !newer && more || newer && len(anchor) > 0 {
		link("older", "Older", rows[len(rows)-1])
	}
	if limit == 25 {
		nav.WriteString(`<a class="text-link" href="/?limit=100#saved-logs">Show 100 per page</a>`)
	} else {
		nav.WriteString(`<a class="text-link" href="/#saved-logs">Show 25 per page</a>`)
	}
	nav.WriteString("</nav>")
	return body + nav.String(), nil
}
