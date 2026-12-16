package web

import "strings"

// previewPage adds a notice to complete pages only. The stylesheet also
// covers session cards fetched later. The preview route allowlist separately
// enforces read-only access, regardless of browser CSS or JavaScript.
func previewPage(body string) string {
	const boundary = "</head><body>"
	head, content, ok := strings.Cut(body, boundary)
	if !ok {
		return body
	}
	const style = `<style>
a[href="/settings"], a[href="/software"], [data-delete-session],
form[action^="/recording"]:not([action="/recording/selected"]) { display: none !important }
.sim-notice { background: var(--accent); color: var(--ink); text-align: center; padding: .5rem; font-size: .875rem }
</style>`
	const notice = `<aside class="sim-notice">Simulator · Synthetic recordings · Read-only dashboard · <a href="/sim" target="_top">Scenario controls</a></aside>`
	return head + style + boundary + notice + content
}
