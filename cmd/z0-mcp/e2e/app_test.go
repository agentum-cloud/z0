// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var appBinary string

// TestMain builds the application once; each test starts it as a process.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "z0-e2e")
	if err != nil {
		panic(err)
	}
	appBinary = filepath.Join(dir, "app")
	out, err := exec.Command("go", "build", "-o", appBinary, "./app").CombinedOutput()
	if err != nil {
		panic(string(out))
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// startApp runs the application at a free port, under basePath when it is not empty, on the PostgreSQL
// database dbURL or, when that is empty, on a memory store, and returns its URL.
func startApp(t *testing.T, basePath, dbURL string) string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, appBinary)
	cmd.Env = append(os.Environ(), "PORT=0", "E2E_BASE_PATH="+basePath, "DATABASE_URL=", "Z0_STORE=")
	if dbURL == "" {
		cmd.Env = append(cmd.Env, "Z0_STORE=memory")
	} else {
		cmd.Env = append(cmd.Env, "DATABASE_URL="+dbURL)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = cmd.Wait() })
	line := make(chan string, 1)
	go func() {
		s := bufio.NewScanner(out)
		s.Scan()
		line <- s.Text()
	}()
	select {
	case l := <-line: // "z0: serving on http://[::]:PORT"
		i := strings.LastIndex(l, ":")
		if !strings.HasPrefix(l, "z0: serving on http://") || i < 0 {
			t.Fatalf("no port in %q", l)
		}
		return "http://127.0.0.1:" + l[i+1:]
	case <-time.After(20 * time.Second):
		t.Fatal("the application did not start")
		return ""
	}
}
