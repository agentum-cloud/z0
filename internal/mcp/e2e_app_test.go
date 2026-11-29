// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package mcp_test

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	appBinary string
	appDir    string
	appOnce   sync.Once
)

// TestMain removes the directory of the application's binary after the tests.
func TestMain(m *testing.M) {
	code := m.Run()
	if appDir != "" {
		_ = os.RemoveAll(appDir)
	}
	os.Exit(code)
}

// buildApp builds the application once, when the first end-to-end test needs it; each test starts it as a process.
func buildApp(t *testing.T) {
	t.Helper()
	appOnce.Do(func() {
		dir, err := os.MkdirTemp("", "z0-e2e")
		if err != nil {
			t.Fatal(err)
		}
		appDir = dir
		out, err := exec.Command("go", "build", "-o", filepath.Join(dir, "app"), "./testdata/app").CombinedOutput()
		if err != nil {
			t.Fatalf("building the application: %v\n%s", err, out)
		}
		appBinary = filepath.Join(dir, "app")
	})
	if appBinary == "" {
		t.Fatal("the application did not build")
	}
}

// startApp runs the application at a free port, under basePath when it is not empty, on the PostgreSQL
// database dbURL or, when that is empty, on a memory store, and returns its URL.
func startApp(t *testing.T, basePath, dbURL string) string {
	t.Helper()
	buildApp(t)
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
