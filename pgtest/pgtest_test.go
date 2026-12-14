// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package pgtest_test

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/pgtest"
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
		pgtest.NoPostgres(c, dsn, errors.New("refused"))
		if !strings.HasPrefix(c.msg, "no PostgreSQL at "+want+": refused\n") {
			t.Errorf("%s\n logged %s\nwanted %s", dsn, c.msg, want)
		}
	}
}

// Parallel FromDDL calls of one new list build its template once and each get a copy of their own; a template dropped meanwhile (as
// tools/pg-clean-testdbs does) is built again.
func TestFromDDLCopiesOneTemplateAndRebuildsADroppedOne(t *testing.T) {
	t.Parallel()
	ddl := []string{"CREATE TABLE t (n bigint)", fmt.Sprintf("INSERT INTO t VALUES (%d)", time.Now().UnixNano())} // a list no earlier run built
	oneRow := func(t *testing.T) {
		c, err := pgx.Connect(t.Context(), pgtest.FromDDL(t, ddl...))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close(context.Background()) }()
		var n int64
		if err := c.QueryRow(t.Context(), "SELECT count(*) FROM t").Scan(&n); err != nil || n != 1 {
			t.Errorf("%d rows, %v", n, err)
		}
	}
	admin, err := pgx.Connect(t.Context(), pgtest.DSN())
	if err != nil {
		pgtest.NoPostgres(t, pgtest.DSN(), err)
	}
	tpl := pgtest.TemplateName(ddl)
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
