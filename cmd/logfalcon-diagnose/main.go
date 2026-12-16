// Command logfalcon-diagnose explains an existing diagnostic export or status.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/proeugene/logfalcon/internal/diagnostics"
)

const usage = "usage: logfalcon-diagnose [--json] latest.json|status.json|-"

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("diagnose", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	machine := fs.Bool("json", false, "emit JSON")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		_, err = fmt.Fprintln(out, usage)
		return err
	} else if err != nil || fs.NArg() != 1 {
		return errors.New(usage)
	}
	if name := fs.Arg(0); name != "-" {
		info, err := os.Stat(name)
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("expected a readable regular file or - for stdin")
		}
		f, err := os.Open(name)
		if err != nil {
			return errors.New("cannot open input")
		}
		defer func() { _ = f.Close() }()
		in = f
	}
	r, err := diagnostics.Analyze(in)
	if err != nil {
		return err
	}
	if *machine {
		return json.NewEncoder(out).Encode(r)
	}
	_, err = fmt.Fprintf(out, "%s · %s · %s\n%s\n\nEvidence\n  - %s\n\nNext action\n%s\n\nLimits\n%s\n",
		strings.ToUpper(r.Severity), r.Code, r.Source, r.Summary, strings.Join(r.Evidence, "\n  - "), r.Action, r.Uncertainty)
	return err
}
