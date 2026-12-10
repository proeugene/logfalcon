// Command logfalcon-sim runs a private, hardware-free LogFalcon demonstration.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/proeugene/logfalcon/internal/simulator"
)

func main() {
	port := flag.Int("port", 0, "local HTTP port (0 selects a free port)")
	scenario := flag.String("scenario", "", "initial scenario ("+strings.Join(simulator.Scenarios(), ", ")+")")
	once := flag.Bool("once", false, "print final status as JSON and exit (default scenario copy)")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	var err error
	if *once {
		if *scenario == "" {
			*scenario = "copy"
		}
		status, runErr := simulator.Once(*scenario)
		err = runErr
		if status.State != "" {
			if writeErr := json.NewEncoder(os.Stdout).Encode(status); writeErr != nil {
				err = writeErr
			}
		}
	} else {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		err = simulator.Serve(ctx, *port, *scenario, os.Stdout)
		stop()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
