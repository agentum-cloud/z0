// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
)

// failingReader is the Reader of a write whose every read fails with err.
type failingReader struct{ err error }

func (f failingReader) Get(string, string) (map[string]any, bool, error) { return nil, false, f.err }
func (f failingReader) List(string, int, ...model.Cond) ([]map[string]any, error) {
	return nil, f.err
}

// pgCode is an error with the SQLState of a database's error.
type pgCode string

func (c pgCode) Error() string    { return "sqlstate " + string(c) }
func (c pgCode) SQLState() string { return string(c) }

// flowLines counts the lines of the flow engine ("flow:") by level.
type flowLines struct {
	mu sync.Mutex
	n  map[slog.Level]int
}

func (l *flowLines) Enabled(context.Context, slog.Level) bool { return true }
func (l *flowLines) WithAttrs([]slog.Attr) slog.Handler       { return l }
func (l *flowLines) WithGroup(string) slog.Handler            { return l }
func (l *flowLines) Handle(_ context.Context, r slog.Record) error {
	if strings.HasPrefix(r.Message, "flow:") {
		l.mu.Lock()
		l.n[r.Level]++
		l.mu.Unlock()
	}
	return nil
}

// aVersionThatIsNoDefinition reads one flow of a write's type, whose version in force has criteria that do not parse, so it cannot be judged.
type aVersionThatIsNoDefinition struct{ failingReader }

func (aVersionThatIsNoDefinition) List(resource string, _ int, _ ...model.Cond) ([]map[string]any, error) {
	if resource == fl.ResFlow {
		return []map[string]any{{"id": "f", "active_version_id": "v", "created_at": "2026-12-21T00:00:00Z"}}, nil
	}
	return []map[string]any{{"id": "v", "definition": map[string]any{"trigger": map[string]any{"type": "thing.create", "criteria": map[string]any{"nope": 1}}}}}, nil
}

// 19.9 S5: a read of a write's own transaction that fails inside the flow engine's match (the version of an activation, the waits of a record,
// the triggers of a write) panics with the database's error, so the store runs the write again; a serialization failure or a deadlock is logged
// at Debug and never at Error, any other error at Error. A version in force that cannot be judged panics with its error too, at Error.
//
//testhygiene:serial it swaps the default logger
func TestAFailedReadOfAMatchPanicsAndLogsByItsCode(t *testing.T) {
	old := slog.Default()
	t.Cleanup(func() { slog.SetDefault(old) })
	var e Engine
	reads := map[string]func(ctx context.Context){
		"the version of an activation": func(ctx context.Context) {
			e.Match(ctx, model.Request{Resource: fl.ResFlow, Action: "activate", New: map[string]any{"active_version_id": "v"}})
		},
		"the waits of a record": func(ctx context.Context) {
			e.waitedFor(ctx, model.Request{Resource: "thing", Op: model.OpUpdate, New: map[string]any{"id": "x"}})
		},
		"the triggers of a write": func(ctx context.Context) {
			e.matchTriggers(ctx, model.Request{Resource: "thing", Op: model.OpCreate, New: map[string]any{"id": "x"}})
		},
	}
	panics := func(read func(context.Context), r model.Reader) (p any, lines map[slog.Level]int) {
		h := &flowLines{n: map[slog.Level]int{}}
		slog.SetDefault(slog.New(h))
		defer func() { p, lines = recover(), h.n }()
		read(model.WithHooked(context.Background(), &model.Hooked{Reader: r}))
		return nil, h.n
	}
	for name, read := range reads {
		for _, c := range []struct {
			err   error
			level slog.Level
		}{{pgCode("40001"), slog.LevelDebug}, {pgCode("40P01"), slog.LevelDebug}, {errors.New("the disk is full"), slog.LevelError}} {
			if got, lines := panics(read, failingReader{c.err}); got != c.err || lines[c.level] != 1 || len(lines) != 1 {
				t.Errorf("%s, %v: panic %v, lines %v; want the panic of the error and one line at %v", name, c.err, got, lines, c.level)
			}
		}
	}
	if got, lines := panics(reads["the triggers of a write"], aVersionThatIsNoDefinition{}); got == nil || lines[slog.LevelError] != 1 || len(lines) != 1 {
		t.Errorf("a version that cannot be judged: panic %v, lines %v; want a panic and one line at Error", got, lines)
	}
}
