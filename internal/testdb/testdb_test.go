// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package testdb_test

import (
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
)

// failCatcher is a testing.TB that keeps the message of Fatalf (and does not stop the test).
type failCatcher struct {
	testing.TB
	msg string
}

func (*failCatcher) Helper() {}

func (c *failCatcher) Fatalf(format string, args ...any) { c.msg = fmt.Sprintf(format, args...) }

// With no PgBouncer answering a test fails and says how to start it.
func TestNoPoolerFails(t *testing.T) {
	t.Parallel()
	c := &failCatcher{TB: t}
	testdb.NoPooler(c, "h:1", errors.New("refused"))
	if !strings.HasPrefix(c.msg, "no PgBouncer at h:1: refused\n") {
		t.Errorf("NoPooler logged %s", c.msg)
	}
}

// The gate runs two test jobs, each with GOMAXPROCS parallel tests, and each test has a scratch pool of MaxConns connections plus an
// administrative connection while it makes or drops its database: that must fit the max_connections of the PostgreSQL (300 in the gate).
func TestScratchPoolsFitMaxConnections(t *testing.T) {
	t.Parallel()
	c, err := pgx.Connect(t.Context(), pgtest.DSN())
	if err != nil {
		pgtest.NoPostgres(t, pgtest.DSN(), err)
	}
	defer func() { _ = c.Close(t.Context()) }()
	var s string
	if err := c.QueryRow(t.Context(), "SHOW max_connections").Scan(&s); err != nil {
		t.Fatal(err)
	}
	limit, _ := strconv.Atoi(s)
	const jobs = 2
	procs := runtime.GOMAXPROCS(0)
	if need := procs*testdb.MaxConns*jobs + procs*jobs; need > limit {
		t.Errorf("%d parallel tests x %d connections x %d jobs + %d administrative = %d, over max_connections %d", procs, testdb.MaxConns, jobs, procs*jobs, need, limit)
	}
}

// A scratch pool has MaxConns connections, whatever the machine.
func TestNewDBHasMaxConnsAndTheTables(t *testing.T) {
	t.Parallel()
	db := testdb.NewDB(t)
	if got := db.Config().MaxConns; got != testdb.MaxConns {
		t.Errorf("MaxConns = %d, want %d", got, testdb.MaxConns)
	}
	var n int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM z0_outbox").Scan(&n); err != nil {
		t.Fatal(err)
	}
}
