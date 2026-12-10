// Command logfalcon-inspect examines an offline Blackbox dump.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/proeugene/logfalcon/internal/blackbox"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("logfalcon-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "write machine-readable evidence")
	reference := fs.String("compare", "", "compare recordings with an earlier dump")
	number := fs.Int("extract", 0, "extract one recording by number (starts at 1)")
	dest := fs.String("out", "", "new local file for the derived recording")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: logfalcon-inspect [-json] [-compare BASELINE] [-extract N -out FILE] DUMP")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	var extractSet, destSet, compareSet bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "extract":
			extractSet = true
		case "out":
			destSet = true
		case "compare":
			compareSet = true
		}
	})
	if fs.NArg() != 1 || extractSet != destSet || extractSet && (*number <= 0 || *dest == "") || compareSet && *reference == "" {
		fs.Usage()
		return errors.New("expected a dump and optionally a positive recording number with an output path")
	}
	src, report, err := inspectFile(fs.Arg(0))
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	if *reference != "" {
		ref, baseline, err := inspectFile(*reference)
		if err != nil {
			return fmt.Errorf("reference dump: %w", err)
		}
		_ = ref.Close()
		report.Compare(baseline)
	}
	if *number != 0 {
		if err := report.Extract(src, *number, *dest); err != nil {
			return err
		}
	}
	if *jsonOut {
		return json.NewEncoder(stdout).Encode(report)
	}
	out := bufio.NewWriter(stdout)
	_, _ = fmt.Fprintf(out, "%d bytes  SHA-256 %s\n%d recording candidates. Markers cannot establish frame validity.\n", report.Bytes, report.SHA256, len(report.Recordings))
	if report.ReferenceSHA256 != "" {
		_, _ = fmt.Fprintf(out, "Reference SHA-256 %s\n", report.ReferenceSHA256)
	}
	for _, c := range report.Recordings {
		_, _ = fmt.Fprintf(out, "#%d  [%d,%d)  %s", c.Number, c.Header.Offset, c.Limit, c.Evidence)
		if c.Header.CraftName != "" {
			_, _ = fmt.Fprintf(out, "  craft %q", c.Header.CraftName)
		}
		if c.Firmware != "" {
			_, _ = fmt.Fprintf(out, "  firmware %q", c.Firmware)
		}
		if c.Header.StartTime != "" {
			_, _ = fmt.Fprintf(out, "  %s", c.Header.StartTime)
		}
		if c.Sample != nil {
			_, _ = fmt.Fprintf(out, "  initial I iteration %d, time %d us", c.Sample.Iteration, c.Sample.TimeUS)
		}
		if s := c.Span; s != nil {
			_, _ = fmt.Fprintf(out, "  first %d I samples span %d us and %d loop increments (stop %s)", s.Count, s.ElapsedUS, s.Iterations, s.Stop)
		}
		if c.DuplicateOf > 0 {
			_, _ = fmt.Fprintf(out, "  same bytes as #%d", c.DuplicateOf)
		}
		if c.MatchInReference > 0 {
			_, _ = fmt.Fprintf(out, "  matches reference #%d", c.MatchInReference)
		}
		if c.ExtractSHA256 != "" {
			_, _ = fmt.Fprintf(out, "  extract [%d,%d) SHA-256 %s", c.Header.Offset, c.End, c.ExtractSHA256)
		}
		_, _ = fmt.Fprintln(out)
	}
	return out.Flush()
}

// Keep the inspected file open for extraction. Read a finite snapshot length,
// including when another process appends to a file during the scan.
func inspectFile(path string) (*os.File, blackbox.Report, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, blackbox.Report{}, err
	}
	if !info.Mode().IsRegular() {
		return nil, blackbox.Report{}, errors.New("input must be a regular file")
	}
	src, err := os.Open(path)
	if err != nil {
		return nil, blackbox.Report{}, err
	}
	report, err := blackbox.Inspect(io.LimitReader(src, info.Size()))
	if err == nil {
		after, statErr := src.Stat()
		if statErr != nil {
			err = statErr
		} else if !os.SameFile(info, after) || after.Size() != info.Size() || !info.ModTime().Equal(after.ModTime()) || report.Bytes != info.Size() {
			err = errors.New("dump changed during inspection")
		}
	}
	if err != nil {
		_ = src.Close()
		return nil, blackbox.Report{}, err
	}
	return src, report, nil
}
