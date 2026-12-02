// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"net"
	"net/http"
	"os"
	"os/exec"
	"testing"
	"time"
)

// startBinary starts exe in dir on a free loopback port, on the memory store unless env is given, and waits until /healthz answers.
func startBinary(t *testing.T, dir, exe string, env ...string) (string, func() string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	var stderr bytes.Buffer
	app := exec.Command(exe)
	if len(env) == 0 {
		env = []string{"Z0_STORE=memory"}
	}
	app.Dir, app.Env, app.Stderr = dir, append(append(os.Environ(), env...), "Z0_LISTEN="+addr), &stderr
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	stop := func() string {
		_ = app.Process.Kill()
		_ = app.Wait()
		return stderr.String()
	}
	t.Cleanup(func() { _ = app.Process.Kill() })
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if resp, err := http.Get("http://" + addr + "/healthz"); err == nil {
			_ = resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the app did not answer: %s", stop())
		}
	}
	return "http://" + addr, stop
}
