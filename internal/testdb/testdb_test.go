// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package testdb_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/testdb"
)

// failCatcher is a testing.TB that keeps the message of Fatalf (and does not stop the test).
type failCatcher struct {
	testing.TB
	msg string
}

func (*failCatcher) Helper() {}

func (c *failCatcher) Fatalf(format string, args ...any) { c.msg = fmt.Sprintf(format, args...) }

// With no PostgreSQL answering a test fails (never skips), and the message hides the password of every form of DSN.
func TestNoPostgresFailsAndHidesThePassword(t *testing.T) {
	t.Parallel()
	for dsn, want := range map[string]string{
		"host=h user=z0 password=secret dbname=d":                    "host=h user=z0 password=xxxxx dbname=d",
		"host=h password = secret dbname=d":                          "host=h password = xxxxx dbname=d",
		"host=h PASSWORD=secret dbname=d":                            "host=h PASSWORD=xxxxx dbname=d",
		`host=h password='a b' dbname=d`:                             "host=h password=xxxxx dbname=d",
		`host=h password='se\'cret x' dbname=d`:                      "host=h password=xxxxx dbname=d",
		"postgres://u:secret@h/d?sslmode=disable":                    "postgres://u:xxxxx@h/d?sslmode=disable",
		"postgres://u@h/d?password=secret&sslmode=disable":           "postgres://u@h/d?password=xxxxx&sslmode=disable",
		"postgres://u@h/d?sslmode=disable&password=secret":           "postgres://u@h/d?sslmode=disable&password=xxxxx",
		"host=h user=z0 dbname=d":                                    "host=h user=z0 dbname=d",
		"host=h password=secret sslrootcert=file:///etc/ca/root.pem": "host=h password=xxxxx sslrootcert=file:///etc/ca/root.pem",
	} {
		c := &failCatcher{TB: t}
		testdb.NoPostgres(c, dsn, errors.New("refused"))
		if !strings.HasPrefix(c.msg, "no PostgreSQL at "+want+": refused\n") {
			t.Errorf("%s\n logged %s\nwanted %s", dsn, c.msg, want)
		}
	}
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
	c, err := pgx.Connect(t.Context(), testdb.DSN())
	if err != nil {
		testdb.NoPostgres(t, testdb.DSN(), err)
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

// Parallel FromDDL calls of one new list build its template once and each get a copy of their own; a template dropped meanwhile (as
// tools/pg-clean-testdbs does) is built again.
func TestFromDDLCopiesOneTemplateAndRebuildsADroppedOne(t *testing.T) {
	t.Parallel()
	ddl := []string{"CREATE TABLE t (n bigint)", fmt.Sprintf("INSERT INTO t VALUES (%d)", time.Now().UnixNano())} // a list no earlier run built
	oneRow := func(t *testing.T) {
		c, err := pgx.Connect(t.Context(), testdb.FromDDL(t, ddl...))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close(context.Background()) }()
		var n int64
		if err := c.QueryRow(t.Context(), "SELECT count(*) FROM t").Scan(&n); err != nil || n != 1 {
			t.Errorf("%d rows, %v", n, err)
		}
	}
	admin, err := pgx.Connect(t.Context(), testdb.DSN())
	if err != nil {
		testdb.NoPostgres(t, testdb.DSN(), err)
	}
	tpl := testdb.TemplateName(ddl)
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+tpl+" WITH (FORCE)")
		_ = admin.Close(context.Background())
	})
	t.Run("copies", func(t *testing.T) {
		for i := range 8 {
			t.Run(strconv.Itoa(i), func(t *testing.T) { t.Parallel(); oneRow(t) })
		}
	})
	var tmps int
	if err := admin.QueryRow(t.Context(), "SELECT count(*) FROM pg_database WHERE datname LIKE $1", tpl+`\_%`).Scan(&tmps); err != nil || tmps != 0 {
		t.Errorf("%d temporary databases left, %v", tmps, err)
	}
	if _, err := admin.Exec(t.Context(), "DROP DATABASE "+tpl+" WITH (FORCE)"); err != nil { // fails if no template was made
		t.Fatal(err)
	}
	oneRow(t)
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
