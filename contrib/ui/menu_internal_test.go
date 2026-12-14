// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0"
)

// logged keeps what is logged: a record is its level, its message and its attributes as text.
type logged struct {
	mu   sync.Mutex
	rows []string
	lvls []slog.Level
}

func (l *logged) Enabled(context.Context, slog.Level) bool { return true }
func (l *logged) WithAttrs([]slog.Attr) slog.Handler       { return l }
func (l *logged) WithGroup(string) slog.Handler            { return l }
func (l *logged) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(r.Message)
	r.Attrs(func(a slog.Attr) bool { fmt.Fprintf(&b, " %s=%v", a.Key, a.Value); return true })
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rows, l.lvls = append(l.rows, b.String()), append(l.lvls, r.Level)
	return nil
}

// A question that fails for a reason other than a refusal (the database is down, the context is cancelled) leaves the entry out, as a refusal
// does, and says so once in the log: the name of the resource, never the person and never the text of the error.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAMenuQuestionThatFailsIsLoggedAndOnlyThen(t *testing.T) {
	u, err := New([]z0.Interface{UITheme{}, UIAppearance{}}, WithSession(session()))
	if err != nil {
		t.Fatal(err)
	}
	record := &logged{}
	before := slog.Default()
	slog.SetDefault(slog.New(record))
	t.Cleanup(func() { slog.SetDefault(before) })

	asked := map[string]int{}
	ask := func(_ context.Context, req z0.Request, _ z0.Principal) error {
		asked[req.Resource]++
		if req.Resource == "ui_theme" {
			return errors.New("dial tcp 10.0.0.7:5432: connection refused, password=hunter2")
		}
		return fmt.Errorf("the rules say no: %w", z0.ErrForbidden)
	}
	if menus := u.menusAs(t.Context(), z0.Principal{Actor: "alice@example.com"}, ask); len(menus) != 0 {
		t.Errorf("the menu is %+v; want nothing, every question failed or was refused", menus)
	}
	if len(record.rows) != 1 || record.lvls[0] != slog.LevelWarn || !strings.Contains(record.rows[0], "resource=ui_theme") {
		t.Fatalf("the log is %q at %v; want one warning naming ui_theme (a refusal is not logged)", record.rows, record.lvls)
	}
	if strings.Contains(record.rows[0], "hunter2") || strings.Contains(record.rows[0], "alice") || strings.Contains(record.rows[0], "10.0.0.7") {
		t.Errorf("the log holds the person or the text of the error: %q", record.rows[0])
	}
	for _, e := range u.entries {
		if asked[e.resource] != 1 {
			t.Errorf("%s was asked %d times; want once", e.resource, asked[e.resource])
		}
	}

	record.rows, record.lvls = nil, nil
	yes := func(context.Context, z0.Request, z0.Principal) error { return nil }
	if menus := u.menusAs(t.Context(), z0.Principal{Actor: "alice"}, yes); len(menus) != 1 || len(menus[0].Links) != len(u.entries) || len(record.rows) != 0 {
		t.Errorf("an answer of yes gave the menu %+v and the log %q; want every link and no log", menus, record.rows)
	}
}

func TestAPluralIsMadeReadableForAMenu(t *testing.T) {
	t.Parallel()
	for plural, want := range map[string]string{
		"orders":          "Orders",
		"purchase_orders": "Purchase orders",
		"ui_appearances":  "Ui appearances",
		"a_b_c":           "A b c",
		"x2_rows":         "X2 rows",
		"é_x":             "É x",
		"":                "",
	} {
		if got := readable(plural); got != want {
			t.Errorf("readable(%q) = %q; want %q", plural, got, want)
		}
	}
}
