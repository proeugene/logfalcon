// Command recordings writes a JSON report from a single offline dump or a synthetic example.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/proeugene/logfalcon/research/recordings"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) != 1 {
		return errors.New("usage: recordings FILE.bbl | -demo")
	}
	var data []byte
	if args[0] == "-demo" {
		data = recordings.Demo()
	} else {
		info, err := os.Stat(args[0])
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() > recordings.MaxBytes {
			return errors.New("expected a regular file up to 32 MiB")
		}
		f, err := os.Open(args[0])
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		data, err = io.ReadAll(io.LimitReader(f, recordings.MaxBytes+1))
		if err != nil {
			return err
		}
		after, err := f.Stat()
		if err != nil {
			return err
		}
		if !os.SameFile(info, after) || info.Size() != int64(len(data)) || info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
			return errors.New("file changed while reading")
		}
	}
	report, err := recordings.Analyze(data)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(report)
}
