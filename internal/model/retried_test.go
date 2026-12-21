// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"fmt"
	"log/slog"
	"testing"
)

// sqlState is an error with the SQLState of a database's error, as pgconn.PgError has one.
type sqlState string

func (s sqlState) Error() string    { return "sqlstate " + string(s) }
func (s sqlState) SQLState() string { return string(s) }

// 19.9 S5: a serialization failure and a deadlock, wrapped or not, are the failures a transaction is run again for, logged at Debug; any
// other code, and an error with no code, at Error.
func TestRetriedReadsTheCodeOfTheError(t *testing.T) {
	t.Parallel()
	for err, want := range map[error]bool{
		sqlState("40001"): true,
		sqlState("40P01"): true,
		fmt.Errorf("%w: %w", ErrContention, sqlState("40001")): true,
		sqlState("23505"):                  false,
		sqlState("4000"):                   false,
		errors.New("40001"):                false,
		fmt.Errorf("x: %w", ErrContention): false,
	} {
		level := slog.LevelError
		if want {
			level = slog.LevelDebug
		}
		if Retried(err) != want || FailLevel(err) != level {
			t.Errorf("%v: Retried %v, FailLevel %v; want %v, %v", err, Retried(err), FailLevel(err), want, level)
		}
	}
}
