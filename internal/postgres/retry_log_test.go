// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// levels counts the log lines of the store's retry rule (the ones that start with "postgres:") by level.
type levels struct {
	mu sync.Mutex
	n  map[slog.Level]int
}

func (l *levels) Enabled(context.Context, slog.Level) bool { return true }
func (l *levels) WithAttrs([]slog.Attr) slog.Handler       { return l }
func (l *levels) WithGroup(string) slog.Handler            { return l }
func (l *levels) Handle(_ context.Context, r slog.Record) error {
	if strings.HasPrefix(r.Message, "postgres:") {
		l.mu.Lock()
		l.n[r.Level]++
		l.mu.Unlock()
	}
	return nil
}

func (l *levels) take() map[slog.Level]int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := l.n
	l.n = map[slog.Level]int{}
	return n
}

// A serialization failure or a deadlock is the expected outcome of contention (S5): each retry is one Debug line and no Error, and a budget
// spent is one Warn, with no Error; the error that ends it is logged at Debug by the layers that run it again (model.FailLevel), and any other
// error at Error.
//
//testhygiene:serial it swaps the default logger
func TestARetryLogsDebugAndASpentBudgetOneWarn(t *testing.T) {
	pool := newDB(t, Resources())
	rec := &levels{n: map[slog.Level]int{}}
	old := slog.Default()
	slog.SetDefault(slog.New(rec))
	t.Cleanup(func() { slog.SetDefault(old) })

	runs := 0
	err := postgres.Run(context.Background(), pool, postgres.RunOptions{}, func(pgx.Tx) error {
		if runs++; runs <= 2 {
			return &pgconn.PgError{Code: []string{"40001", "40P01"}[runs-1]}
		}
		return nil
	})
	if n := rec.take(); err != nil || runs != 3 || n[slog.LevelDebug] != 2 || n[slog.LevelWarn] != 0 || n[slog.LevelError] != 0 {
		t.Errorf("a write retried twice: %d runs, err %v, lines %v; want 3 runs, two Debug, no Warn and no Error", runs, err, n)
	}

	err = postgres.Run(context.Background(), pool, postgres.RunOptions{Budget: 100 * time.Millisecond}, func(pgx.Tx) error {
		return &pgconn.PgError{Code: "40001"}
	})
	if n := rec.take(); !errors.Is(err, model.ErrContention) || n[slog.LevelWarn] != 1 || n[slog.LevelError] != 0 || n[slog.LevelDebug] < 1 {
		t.Errorf("a spent budget: err %v, lines %v; want ErrContention, one Warn, no Error, a Debug per retry", err, n)
	}
	if got := model.FailLevel(err); got != slog.LevelDebug {
		t.Errorf("FailLevel of the contention = %v, want Debug", got)
	}
	if got := model.FailLevel(errors.New("the disk is full")); got != slog.LevelError {
		t.Errorf("FailLevel of another error = %v, want Error", got)
	}
}
