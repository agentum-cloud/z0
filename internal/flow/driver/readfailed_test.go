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

// 19.9 S5: a read of the triggers that fails inside a write panics with the database's error, so the store runs the write again; a serialization
// failure is logged at Debug and never at Error, any other error at Error.
//
//testhygiene:serial it swaps the default logger
func TestAFailedReadOfTheTriggersPanicsAndLogsByItsCode(t *testing.T) {
	old := slog.Default()
	t.Cleanup(func() { slog.SetDefault(old) })
	for _, c := range []struct {
		err   error
		level slog.Level
	}{{pgCode("40001"), slog.LevelDebug}, {pgCode("40P01"), slog.LevelDebug}, {errors.New("the disk is full"), slog.LevelError}} {
		lines := &flowLines{n: map[slog.Level]int{}}
		slog.SetDefault(slog.New(lines))
		ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: failingReader{c.err}})
		got := func() (p any) {
			defer func() { p = recover() }()
			(&Engine{}).matchTriggers(ctx, model.Request{Resource: "thing", Op: model.OpCreate, New: map[string]any{"id": "x"}})
			return nil
		}()
		if got != c.err || lines.n[c.level] != 1 || len(lines.n) != 1 {
			t.Errorf("%v: panic %v, lines %v; want the panic of the error and one line at %v", c.err, got, lines.n, c.level)
		}
	}
}
