// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bufio"
	"context"
	"io"
	"os"
	osexec "os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
)

// docs/stability.md: SIGINT and SIGTERM make Run drain and exit 0. The test starts its own binary as the app (Run reads the process
// signals, so a context that is cancelled would not prove it) and sends each signal once "serving on" is on stdout.
func TestASignalDrainsAndExitsZero(t *testing.T) {
	t.Parallel()
	if slices.Contains(os.Environ(), "SIGNAL_CHILD=1") {
		os.Args = os.Args[:1] // the test flags are no command
		Run([]Interface{Sku{}})
		return
	}
	for _, sig := range []os.Signal{syscall.SIGINT, syscall.SIGTERM} {
		cmd := osexec.Command(os.Args[0], "-test.run=^TestASignalDrainsAndExitsZero$")
		cmd.Env = append(os.Environ(), "SIGNAL_CHILD=1", "PORT=0", "DATABASE_URL="+pgDB(t, []Interface{Sku{}}, allowAllSeed([]Interface{Sku{}})...), "Z0_LISTEN=")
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
		case <-time.After(pgtest.Patience):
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
		case <-time.After(pgtest.Patience):
			_ = cmd.Process.Kill()
			t.Errorf("%v: the app did not end", sig)
		}
	}
}

// The purge forgets a key only when it can no longer be replayed: the life of a key is rest.KeyTTL for both, and docs/stability.md
// promises at least 24 hours. A key kept just inside the replay window must survive the purge that z0 serve runs.
func TestTheKeysAreForgottenOnlyAfterADay(t *testing.T) {
	t.Parallel()
	if rest.KeyTTL < 24*time.Hour {
		t.Errorf("a key lives %v, the promise is 24 hours", rest.KeyTTL)
	}
	st := testdb.NewStore(t)
	inside := time.Now().Add(-rest.KeyTTL + time.Minute)
	if err := st.Do(t.Context(), func(tx model.Tx) error {
		return tx.SaveKey(model.KeyRecord{Key: "inside", Value: []byte("{}"), At: inside, Fingerprint: []byte("f")}, time.Time{})
	}); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		purgeKeys(ctx, st, nil, time.Millisecond, nil, io.Discard, func(context.Context) {})
		close(done)
	}()
	time.Sleep(50 * time.Millisecond) // many ticks
	stop()
	<-done
	loaded := func(key string) (ok bool) {
		_ = st.Do(t.Context(), func(tx model.Tx) (err error) {
			_, ok, err = tx.LoadKey("", key, time.Now().Add(-rest.KeyTTL))
			return err
		})
		return ok
	}
	if !loaded("inside") {
		t.Error("the purge forgot a key that can still be replayed")
	}
}
