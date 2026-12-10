package web

import (
	"fmt"
	"net/url"
	"strings"
)

// Keep selections for this tab only. Hidden fields cover other pages. If
// session storage is blocked, ordinary form submission still exports this page.
const libraryScript = `
(() => {
 const form = document.getElementById('library-export');
 const boxes = Array.from(document.querySelectorAll('input[form="library-export"]'));
 const count = document.getElementById('lib-count'), page = document.getElementById('lib-page'), clear = document.getElementById('lib-clear');
 const key = 'lf-selection-' + form.elements.csrf_token.value;
 let selection = new Set(), persistent = true;
 function restore(){
   try {
     const list = JSON.parse(sessionStorage.getItem(key) || '[]');
     if (Array.isArray(list)) selection = new Set(list.filter(id=>typeof id==='string' && id.length<=512).slice(0,100));
   } catch {persistent = false}
   boxes.forEach(box=>{ if(box.disabled) selection.delete(box.value) });
   refresh();
 }
 function refresh(){
   try {sessionStorage.setItem(key,JSON.stringify([...selection]))} catch {persistent = false}
   const other = new Set(selection);
   boxes.forEach(box=>{box.checked = selection.has(box.value); other.delete(box.value)});
   form.querySelectorAll('input[name=session]').forEach(input=>input.remove());
   for(const id of other){
     const field=document.createElement('input');
     field.type='hidden'; field.name='session'; field.value=id; form.appendChild(field);
   }
   count.textContent=selection.size+' / 100 selected'+(persistent?' across pages in this tab':' · selection will not carry over to another page');
   document.getElementById('lib-download').disabled=!selection.size;
   page.hidden=clear.hidden=false;
   clear.disabled=!selection.size;
   page.disabled=selection.size>=100 || boxes.every(box=>box.disabled || box.checked);
 }
 boxes.forEach(box=>box.addEventListener('change',()=>{
   if(!box.checked) selection.delete(box.value);
   else if(selection.size<100) selection.add(box.value);
   refresh();
 }));
 page.onclick=()=>{boxes.forEach(box=>{if(!box.disabled && selection.size<100) selection.add(box.value)});refresh()};
 clear.onclick=()=>{selection.clear();refresh()};
 window.addEventListener('pageshow',e=>{if(e.persisted) restore()});
 restore();
})();`

func (v *libraryView) render(b *strings.Builder) {
	b.WriteString(`<div class="library"><div class="page-intro"><h1>Flight library</h1>`)
	fmt.Fprintf(b, `<p>%d saved copies · %s of available logs`, v.Total, recordingSize(v.Bytes))
	if v.Disk != "" {
		b.WriteString(" · " + esc(v.Disk) + " free on storage")
	}
	b.WriteString("</p></div>")
	if v.Partial {
		b.WriteString(`<p class="lib-warning" role="status">Partial library. Some directories could not be read or the scan limit was reached. Totals and matches cover only the copies shown.</p>`)
	}
	if len(v.Fleet) > 0 {
		fmt.Fprintf(b, `<section aria-labelledby="fleet"><h2 id="fleet">Fleet · %d</h2><div class="fleet-strip">`, len(v.Fleet))
		for _, f := range v.Fleet[:min(12, len(v.Fleet))] {
			label := "copies"
			if f.Count == 1 {
				label = "copy"
			}
			last := "Collection date unknown"
			if f.Last != "" {
				last = "Last collected " + f.Last
			}
			fmt.Fprintf(b, `<a class="panel" href="/library?quad=%s#history"><strong>%s</strong><small>%s</small><span>%d %s · %s</span><small>%s · %s</small>`, url.QueryEscape(f.Key), esc(f.Name), esc(f.Key), f.Count, label, recordingSize(f.Bytes), esc(last), esc(f.Firmware))
			if f.Missing+f.Duplicates > 0 {
				fmt.Fprintf(b, `<small>%d unavailable · %d matching</small>`, f.Missing, f.Duplicates)
			}
			b.WriteString("</a>")
		}
		b.WriteString(`</div><p class="field-note">`)
		if len(v.Fleet) > 12 {
			b.WriteString("Showing 12 recent controllers. Choose any quad below. ")
		}
		b.WriteString("History follows the controller ID when known. A copy can include several flights.</p></section>")
	}
	v.renderFilters(b)
	fmt.Fprintf(b, `<div id="history"><h2>Collection history · %d</h2>
<p class="field-note">%d unavailable · %d copies in matching sets across the library. Matches use the saved size and SHA-256 of the whole dump. Files are not rechecked and individual flights may overlap.</p>
<form id="library-export" action="/download-selected" method="post" class="lib-actions">
<input type="hidden" name="csrf_token" value="%s">
<button class="primary" id="lib-download">Download ZIP</button>
<button type="button" hidden id="lib-page">Select page</button>
<button type="button" hidden id="lib-clear" class="secondary">Clear selection</button>
<span id="lib-count" class="field-note" role="status">Select up to 100 copies on this page.</span></form>`, v.Matches, v.Missing, v.DuplicateCount, esc(v.CSRF))
	day := "begin"
	for _, r := range v.Rows {
		if day != r.Day {
			day = r.Day
			label := day
			if label == "" {
				label = "Unknown date"
			}
			b.WriteString(`<h3 class="lib-day">` + esc(label) + `</h3>`)
		}
		v.renderRow(b, r)
	}
	if v.Partial && v.Total == 0 {
		b.WriteString(`<p class="panel side-panel">No readable copies in this scan. Check storage or open <a href="/#saved-logs">Recordings</a>.</p>`)
	} else if v.Total == 0 {
		b.WriteString(`<p class="panel side-panel">No saved copies yet. Connect a controller to collect its logs.</p>`)
	} else if v.Matches == 0 {
		b.WriteString(`<p class="panel side-panel">No copies match these filters. <a href="/library">Show all copies</a></p>`)
	}
	if v.Pages > 1 {
		b.WriteString(`<nav class="lib-actions" aria-label="Library pages">`)
		if v.Previous != "" {
			b.WriteString(`<a class="btn" href="` + esc(v.Previous) + `">Previous</a>`)
		}
		fmt.Fprintf(b, " Page %d of %d ", v.Page, v.Pages)
		if v.Next != "" {
			b.WriteString(`<a class="btn" href="` + esc(v.Next) + `">Next</a>`)
		}
		b.WriteString("</nav>")
	}
	b.WriteString("</div></div>")
}

var libraryStatuses = [][2]string{
	{"favourite", "Favourites"}, {"duplicate", "Matching dumps"}, {"missing", "File unavailable"}, {"available", "File available"}, {"unknown-time", "Unknown collection time"}, {"erased", "FC erased"}, {"retained", "Controller data retained"}, {"unconfirmed", "Erase unconfirmed"}, {"no-erase", "No erase recorded"}, {"unknown", "Outcome unknown"},
}

func (v *libraryView) renderFilters(b *strings.Builder) {
	option := func(field, value, label string) {
		selected := ""
		if v.Filters.Get(field) == value {
			selected = " selected"
		}
		fmt.Fprintf(b, `<option value="%s"%s>%s</option>`, esc(value), selected, esc(label))
	}
	fmt.Fprintf(b, `<form class="lib-filters panel" action="/library#history" method="get">
<label class="lib-search">Search<input type="search" name="q" maxlength="120" placeholder="Title or notes" value="%s"></label>
<label>Quad<select name="quad"><option value="">All quads</option>`, esc(v.Filters.Get("q")))
	for _, f := range v.Fleet {
		option("quad", f.Key, f.Name+" · "+f.Key)
	}
	fmt.Fprintf(b, `</select></label><label>Collected on<input type="date" name="date" value="%s"></label>
<label>Firmware<select name="firmware"><option value="">All firmware</option>`, esc(v.Filters.Get("date")))
	for _, f := range v.Firmware {
		option("firmware", f, f)
	}
	b.WriteString(`</select></label><label>Status<select name="status"><option value="">All statuses</option>`)
	for _, status := range libraryStatuses {
		option("status", status[0], status[1])
	}
	b.WriteString(`</select></label><label>Flying session<select name="outing"><option value="">All sessions</option>`)
	for _, name := range v.Outings {
		option("outing", name, name)
	}
	b.WriteString(`</select></label><div class="lib-actions"><button class="primary">Apply</button><a class="btn secondary" href="/library">Reset</a></div></form>`)
}

func (v *libraryView) renderRow(b *strings.Builder, r libraryRow) {
	disabled := ""
	if !r.Available || r.BadNotes {
		disabled = " disabled"
	}
	fmt.Fprintf(b, `<article class="panel lib-copy" id="%s"><div class="lib-main">
<input type="checkbox" form="library-export" name="session" value="%s" aria-label="Select %s · %s"%s>
<div><strong>%s</strong><p class="muted">%s · %s · %s</p></div>`, esc(r.ID), esc(r.ID), esc(r.Title), esc(r.ID), disabled, esc(r.Title), esc(r.Name), esc(r.Firmware), esc(r.Date))
	if !v.Preview {
		star := "☆"
		if r.Starred {
			star = "★"
		}
		disabled = ""
		if r.BadNotes {
			disabled = " disabled"
		}
		fmt.Fprintf(b, `<form action="/library/favourite" method="post">
<input type="hidden" name="session" value="%s"><input type="hidden" name="csrf_token" value="%s">
<input type="hidden" name="filters" value="%s">
<button name="favourite" class="lib-star secondary" value="%t" aria-pressed="%t" aria-label="Favourite %s"%s>%s</button></form>`, esc(r.ID), esc(v.CSRF), esc(v.Filters.Encode()), !r.Starred, r.Starred, esc(r.Title), disabled, star)
	}
	b.WriteString("</div>")
	if r.Outing != "" {
		b.WriteString(`<a class="text-link" href="/library?outing=` + url.QueryEscape(r.Outing) + `#history">Flying session · ` + esc(r.Outing) + `</a>`)
	}
	if r.Notes != "" {
		b.WriteString("<p>" + esc(r.Notes) + "</p>")
	}
	fmt.Fprintf(b, `<div class="lib-meta"><span class="badge %s">%s</span>`, esc(r.Tone), esc(r.Label))
	if r.Available {
		b.WriteString("<span>" + recordingSize(r.Size) + "</span>")
	} else {
		b.WriteString(`<span class="lib-warning">File missing or size mismatch</span>`)
	}
	if r.Duplicate {
		b.WriteString(`<span class="lib-match">Matching dump</span>`)
	}
	if r.Headers == 1 {
		b.WriteString("<span>1 recording header</span>")
	} else if r.Headers > 1 {
		fmt.Fprintf(b, "<span>%d recording headers</span>", r.Headers)
	}
	if r.Start != "" {
		b.WriteString("<span>First known controller start · " + esc(r.Start) + "</span>")
	} else {
		b.WriteString("<span>Flight start unknown</span>")
	}
	b.WriteString("</div>")
	if r.BadNotes {
		b.WriteString(`<p class="lib-warning">Pilot annotations unavailable. ZIP export disabled for this copy.</p>`)
	}
	b.WriteString(`<div class="lib-actions">`)
	if r.Available {
		b.WriteString(`<a class="btn" href="` + esc(r.Download) + `">Download .BBL</a>`)
	}
	b.WriteString(`<a class="text-link" href="` + esc(recordingURL(r.ID)) + `">Recording details</a>`)
	if r.Available {
		b.WriteString(`<a class="text-link" href="` + esc(explorerURL(r.ID)) + `">Use Blackbox Viewer</a>`)
		b.WriteString(`<a class="text-link" href="` + esc(recordingHealthURL(r.ID)) + `">Recording health</a>`)
	}
	b.WriteString(`<details class="technical"><summary>Session ID</summary>` + esc(r.ID) + `</details></div></article>`)
}
