// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bufio"
	"os"
	osexec "os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// docs/stability.md: SIGINT and SIGTERM make Run drain and exit 0. The test starts its own binary as the app (Run reads the process
// signals, so a context that is cancelled would not prove it) and sends each signal once "serving on" is on stdout.
func TestASignalDrainsAndExitsZero(t *testing.T) {
	if slices.Contains(os.Environ(), "SIGNAL_CHILD=1") {
		os.Args = os.Args[:1] // the test flags are no command
		Run([]Interface{Sku{}})
		return
	}
	for _, sig := range []os.Signal{syscall.SIGINT, syscall.SIGTERM} {
		cmd := osexec.Command(os.Args[0], "-test.run=^TestASignalDrainsAndExitsZero$")
		cmd.Env = append(os.Environ(), "SIGNAL_CHILD=1", "Z0_STORE=memory", "PORT=0", "DATABASE_URL=", "Z0_LISTEN=")
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		up := make(chan bool, 1)
		go func() {
			for sc := bufio.NewScanner(out); sc.Scan(); {
				if strings.Contains(sc.Text(), "serving on") {
					up <- true
				}
			}
		}()
		select {
		case <-up:
		case <-time.After(30 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatalf("%v: the app did not start", sig)
		}
		_ = cmd.Process.Signal(sig)
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("%v: the app ended with %v, want exit 0", sig, err)
			}
		case <-time.After(30 * time.Second):
			_ = cmd.Process.Kill()
			t.Errorf("%v: the app did not end", sig)
		}
	}
}

// The purge forgets a key only when it is older than a day: docs/stability.md promises a retention of at least 24 hours.
func TestTheKeysAreForgottenOnlyAfterADay(t *testing.T) {
	if keyAge < 24*time.Hour {
		t.Errorf("the purge forgets keys older than %v", keyAge)
	}
}
