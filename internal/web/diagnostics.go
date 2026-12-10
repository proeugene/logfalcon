package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/proeugene/logfalcon/internal/diagnostics"
	collector "github.com/proeugene/logfalcon/internal/sync"
	"github.com/proeugene/logfalcon/internal/util"
)

// Only fixed analyser phrases and formatted measurements belong here. Never
// serialise the source status, journal, configuration or filesystem errors.
type supportReport struct {
	Transfer diagnostics.Report  `json:"transfer"`
	Storage  string              `json:"storage"`
	Thermal  string              `json:"cpu_temperature"`
	Runtime  string              `json:"web_service_uptime"`
	History  *diagnostics.Report `json:"historical_export"`
}

// Keep concurrent requests from each decoding a 2 MiB export on small Pis.
var exportReader sync.Mutex

func bootEvidence(dir string) *diagnostics.Report {
	if dir == "" || !exportReader.TryLock() {
		return nil
	}
	defer exportReader.Unlock()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()
	const folder = "LOGFALCON-DIAGNOSTICS"
	const path = folder + "/latest.json"
	if info, err := root.Lstat(folder); err != nil || !info.IsDir() {
		return nil
	}
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 2<<20 {
		return nil
	}
	f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	if actual, err := f.Stat(); err != nil || !os.SameFile(info, actual) {
		return nil
	}
	report, err := diagnostics.Analyze(f)
	if err != nil || report.Source != "snapshot" {
		return nil
	}
	return &report
}

func (s *Server) readSupportReport() supportReport {
	status := collector.ReadStatus(s.config.StatusPath)
	report := supportReport{
		Transfer: diagnostics.AnalyzeStatus(status),
		Storage:  "Unknown. Check that the recording storage is accessible.",
		Thermal:  "Unknown. No temperature reading available.",
		Runtime:  time.Since(s.startedAt).Truncate(time.Second).String(),
	}
	if status.TotalBytes > 0 || status.BytesCopied > 0 {
		report.Transfer.Evidence = append(report.Transfer.Evidence, fmt.Sprintf("Transfer counters report %d bytes copied and %d expected.", status.BytesCopied, status.TotalBytes))
	}
	if report.Transfer.Code == "active" {
		stages := map[string]string{
			"identifying": "Identifying the controller.",
			"querying":    "Checking flash.",
			"syncing":     "Copying the recording.",
			"verifying":   "Checking the saved copy.",
			"erasing":     "Erasing controller flash.",
		}
		if stage := stages[status.State]; stage != "" {
			report.Transfer.Summary = stage
		}
	}
	if free, err := util.FreeMB(s.storagePath); err == nil && free >= 0 {
		report.Storage = fmt.Sprintf("%.0f MiB available · %d MiB reserve", free, s.config.MinFreeSpaceMB)
		if free <= float64(s.config.MinFreeSpaceMB) {
			report.Storage += ". At or below reserve. Back up saved recordings and free space before copying."
		}
	}
	if temp, err := util.CPUTemperature(); err == nil && temp != 0 {
		report.Thermal = fmt.Sprintf("%.1f °C", temp)
		if temp > util.ThermalWarningThreshold {
			report.Thermal += " · Above the warning threshold. Check airflow around the Pi."
		}
	}
	if dir, err := diagnostics.BootPartition(); err == nil {
		report.History = bootEvidence(dir)
	}
	return report
}

func (s *Server) handleSupportReport(w http.ResponseWriter, r *http.Request) {
	data, err := json.MarshalIndent(s.readSupportReport(), "", "  ")
	if err != nil || len(data) > 8<<10 {
		http.Error(w, "Support report unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="logfalcon-support.json"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	s.sendBody(w, r, http.StatusOK, "application/json", data)
}

func (s *Server) handleDiagnostics(w http.ResponseWriter, r *http.Request) {
	s.sendHTML(w, r, http.StatusOK, renderDiagnostics(s.Version, s.readSupportReport()))
}

func renderDiagnostics(version string, report supportReport) string {
	var b strings.Builder
	b.WriteString(pageIntro("", "Diagnostics", "Readings are taken when you open this page. Refresh to check for changes."))
	b.WriteString(`<div class="health-actions"><a class="btn" href="/diagnostics">Refresh readings</a><a class="btn" href="/">View live transfer</a></div><div class="dashboard-grid"><div>`)
	finding := func(label string, f diagnostics.Report) {
		fmt.Fprintf(&b, `<section class="panel hero" data-tone="%s"><span class="hero-badge"><span class="dot"></span>%s</span><h2>%s</h2><ul>`, esc(f.Severity), label, esc(f.Summary))
		for _, item := range f.Evidence {
			b.WriteString("<li>" + esc(item) + "</li>")
		}
		b.WriteString(`</ul><h3>What to check</h3><p>` + esc(f.Action) + `</p><p class="field-note">` + esc(f.Uncertainty) + `</p></section>`)
	}
	finding("Latest transfer status", report.Transfer)
	if report.History != nil {
		finding("Historical boot export", *report.History)
	} else {
		b.WriteString(`<section class="panel hero"><h2>Historical boot export unavailable</h2><p>The export may be missing, unreadable or busy. Try refreshing after the next export.</p></section>`)
	}
	b.WriteString(`<p class="muted">USB events and power warnings come from the saved boot export. Missing entries leave cable and power conditions unknown.</p></div><aside class="aside-stack"><section class="panel side-panel"><h2>Appliance</h2>`)
	for _, row := range [][2]string{{"Recording storage", report.Storage}, {"CPU temperature", report.Thermal}, {"Web service uptime", report.Runtime}} {
		b.WriteString("<h3>" + row[0] + `</h3><p class="muted">` + esc(row[1]) + "</p>")
	}
	b.WriteString(`</section><section class="panel side-panel"><h2>Support report</h2><p>Download fresh readings and findings as JSON. Raw logs, passwords, device IDs and recordings are excluded.</p><p class="field-note">Review before sharing. Nothing is sent automatically.</p><a class="btn primary" href="/diagnostics/report" download>` + icon("download") + `Download report</a></section></aside></div>`)
	return renderShell("Diagnostics", "settings", version, b.String(), "")
}
