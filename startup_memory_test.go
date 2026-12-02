// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// TestTheMemoryStoreSaysItRunsNoStartup: a startup (the seed of a policy) is not run over the memory store, and the start says so in a
// warning instead of leaving an app that refuses every request with nothing said.
func TestTheMemoryStoreSaysItRunsNoStartup(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	ran := false
	a, err := New([]Interface{Bare{}}, InMemory(), WithUnsafeOpenAccess(), WithStartup(func(context.Context, pgx.Tx) error { ran = true; return nil }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	if ran || !strings.Contains(logs.String(), "the memory store runs no startup") || !strings.Contains(logs.String(), "needs PostgreSQL") {
		t.Fatalf("startup ran %v, log %q", ran, logs.String())
	}
}
