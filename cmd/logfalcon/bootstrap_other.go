//go:build !linux

package main

import "errors"

func runBootstrapUpgrade(string, []string) error {
	return errors.New("bootstrap upgrade requires Linux")
}
