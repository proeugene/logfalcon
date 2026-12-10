package main

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestSerialExitFallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		finished := make(chan struct{})
		exits := make(chan int, 2)
		arm := serialExitFallback(finished, func(code int) { exits <- code })
		start := time.Now()
		arm()
		select {
		case code := <-exits:
			if code != 1 || time.Since(start) != 5*time.Second {
				t.Fatalf("exit %d after %s", code, time.Since(start))
			}
		case <-time.After(6 * time.Second):
			t.Fatal("no fallback for stuck collector")
		}
		arm()
		close(finished)
		select {
		case <-exits:
			t.Fatal("completed cleanup triggered process exit")
		case <-time.After(6 * time.Second):
		}
	})
}
