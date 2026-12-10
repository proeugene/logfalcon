// Command archive operates only on immutable local files under one trusted directory.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/proeugene/logfalcon/research/archive"
)

const usage = "archive [-dir DIR] pack NEW INPUT... | verify ARCHIVE | restore ARCHIVE NEW INDEX | compact ARCHIVE NEW INDEX..."

func run(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("archive", flag.ContinueOnError)
	dir := fs.String("dir", ".", "trusted directory")
	fs.Usage = func() { _, _ = fmt.Fprintln(fs.Output(), usage) }
	if err := fs.Parse(args); err != nil {
		return err
	}
	a := fs.Args()
	root, err := os.OpenRoot(*dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	var result any
	switch {
	case len(a) >= 3 && a[0] == "pack":
		result, err = archive.Pack(root, a[1], a[2:])
	case len(a) == 2 && a[0] == "verify":
		result, err = archive.Verify(root, a[1])
	case len(a) == 4 && a[0] == "restore", len(a) >= 4 && a[0] == "compact":
		var indices []int
		for _, s := range a[3:] {
			n, err := strconv.Atoi(s)
			if err != nil {
				return err
			}
			indices = append(indices, n)
		}
		if a[0] == "restore" {
			result, err = archive.Restore(root, a[1], a[2], indices[0])
		} else {
			result, err = archive.Compact(root, a[1], a[2], indices)
		}
	default:
		fs.Usage()
		return errors.New("invalid archive arguments")
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(w).Encode(result)
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
