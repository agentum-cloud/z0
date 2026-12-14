// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// A Match that panics, or answers a tag the store cannot keep, fails the write with one log line that names the handler and holds no
// value of the app: not the panic's value, not the tag. The write path does not log the same failure a second time.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAFailingMatchIsLoggedOnceWithoutAppData(t *testing.T) {
	for name, match := range map[string]func(context.Context, model.Request) []string{
		"panic": func(_ context.Context, r model.Request) []string { panic("LEAK-" + r.New["number"].(string)) },
		"bad tag": func(_ context.Context, r model.Request) []string {
			return []string{"LEAK-" + r.New["number"].(string) + "\x00"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			old := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			defer slog.SetDefault(old)

			rs, err := model.EnableOutbox([]model.Resource{order}, []model.OutboxHandler{{Name: "audit", Match: match}})
			if err != nil {
				t.Fatal(err)
			}
			h, err := Handler(rs, testdb.NewStore(t, rs...))
			if err != nil {
				t.Fatal(err)
			}
			if w := do(h, "POST", "/orders", `{"number":"A1"}`); w.Code != 500 {
				t.Fatalf("%d %s, want 500", w.Code, w.Body)
			}
			if n := strings.Count(logs.String(), "level=ERROR"); n != 1 {
				t.Errorf("%d error lines, want 1: %s", n, logs.String())
			}
			if !strings.Contains(logs.String(), "audit") {
				t.Errorf("the log does not name the handler: %s", logs.String())
			}
			if strings.Contains(logs.String(), "LEAK") || strings.Contains(logs.String(), "A1") {
				t.Errorf("app data reached the log: %s", logs.String())
			}
		})
	}
}
