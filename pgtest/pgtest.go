// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package pgtest gives a test a PostgreSQL database: lent from the package's pool and reset when the test ends (FromDDL), or a database
// of its own, dropped when the test ends (FromDDL after Own, Scratch). With no PostgreSQL answering, a test FAILS: a skip would mean
// nothing was tested. The PostgreSQL is 127.0.0.1:5464 (user and password z0); Z0_TEST_PG overrides it.
package pgtest

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const defaultDSN = "postgres://z0:z0@127.0.0.1:5464/postgres" // #nosec G101 -- the throwaway test PostgreSQL of compose.yaml, no secret

// Patience is the longest a test waits for work done by another goroutine or by PostgreSQL (a delivery of the outbox, a handler, a lock
// released) before it fails: long enough for a gate on a loaded machine, where a wait of 10 or 20 seconds failed tests that were right. A
// test that waits on an event returns as soon as it comes, so only a test that fails waits this long.
const Patience = time.Minute

// DSN is the PostgreSQL the tests run on: Z0_TEST_PG, or the one of the gate.
func DSN() string {
	if !testing.Testing() {
		panic("pgtest.DSN is for tests alone")
	}
	if dsn := os.Getenv("Z0_TEST_PG"); dsn != "" {
		return dsn
	}
	return defaultDSN
}

var keyPassword = regexp.MustCompile(`(?i)(password\s*=\s*)('(?:[^'\\]|\\.)*'|[^\s&]+)`)

// NoPostgres fails a test for which no PostgreSQL answered at dsn (the password stays out of the message).
func NoPostgres(t testing.TB, dsn string, err error) {
	t.Helper()
	where := dsn
	if u, perr := url.Parse(dsn); perr == nil && strings.Contains(dsn, "://") {
		where = u.Redacted() // the password of the userinfo stays out of a log
	}
	where = keyPassword.ReplaceAllString(where, "${1}xxxxx") // key=value, and ?password= of a URL
	t.Fatalf("no PostgreSQL at %s: %v\nstart PostgreSQL 18 at 127.0.0.1:5464 (user and password z0) or set Z0_TEST_PG", where, err)
}

// Scratch makes an empty database of its own (options is the tail of CREATE DATABASE, "" for none), drops it when the test ends and
// returns its URL. No connection stays open between the two statements.
func Scratch(t testing.TB, options string) string {
	t.Helper()
	name, err := create(t, options)
	if err != nil {
		t.Fatal(err)
	}
	return ownCopy(t, name)
}

// fresh is a database of the test's own holding what the statements ddl, run in order on one connection, make, dropped when the test
// ends. The statements run once per distinct list, into a template that every later call copies (CREATE DATABASE ... TEMPLATE,
// PostgreSQL's default strategy WAL_LOG, which its documentation names the efficient one for a small template; FILE_COPY would force two
// checkpoints per test). The template is z0_test_tpl_ and a hash of ddl: it may be dropped when idle, as
// any z0_test_ database, and a test that then misses it builds it again. Only what the database itself holds is copied: ALTER DATABASE
// and ALTER ROLE ... IN DATABASE settings are not.
func fresh(t testing.TB, ddl []string) string {
	t.Helper()
	name, err := fromTemplate(t, ddl)
	if err != nil {
		t.Fatal(err)
	}
	return ownCopy(t, name)
}

// ownCopy drops the database name when the test ends (a DROP DATABASE forces a checkpoint) and returns its URL.
func ownCopy(t testing.TB, name string) string {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), Patience)
		defer cancel()
		dropDatabase(ctx, name)
	})
	u, err := urlOf(name)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// dropDatabase drops the database name, whoever is connected to it.
func dropDatabase(ctx context.Context, name string) {
	if c, err := pgx.Connect(ctx, DSN()); err == nil {
		_, _ = c.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		_ = c.Close(ctx)
	}
}

// urlOf is the URL of the database name on the server of DSN.
func urlOf(name string) (string, error) {
	u, err := url.Parse(DSN())
	if err != nil {
		return "", err
	}
	u.Path = "/" + name
	return u.String(), nil
}

// building holds one mutex per template name: the tests of one process that miss a template wait for one build.
var building sync.Map

// fromTemplate makes a database copied from the template of ddl, built first when it is missing, and returns its name.
func fromTemplate(t testing.TB, ddl []string) (string, error) {
	t.Helper()
	tpl := templateName(ddl)
	name, err := create(t, "TEMPLATE "+tpl)
	if missing(err) {
		name, err = buildThenCreate(t, tpl, ddl)
	}
	return name, err
}

// templateName is z0_test_tpl_ and a hash of the list ddl.
func templateName(ddl []string) string {
	h := sha256.New()
	for _, s := range ddl {
		_, _ = fmt.Fprintf(h, "%d:%s", len(s), s)
	}
	return fmt.Sprintf("z0_test_tpl_%x", h.Sum(nil)[:8])
}

// buildThenCreate builds the template tpl unless another test did meanwhile, then copies it.
func buildThenCreate(t testing.TB, tpl string, ddl []string) (string, error) {
	mu, _ := building.LoadOrStore(tpl, new(sync.Mutex))
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	if name, err := create(t, "TEMPLATE "+tpl); !missing(err) {
		return name, err
	}
	if err := build(tpl, ddl); err != nil {
		return "", fmt.Errorf("template %s: %w", tpl, err)
	}
	return create(t, "TEMPLATE "+tpl)
}

// concurrently finds the word of CREATE INDEX CONCURRENTLY, which no transaction takes, as `migrate diff` writes it for a table in use. Nobody else is in the
// database of a template, and the index is the same one without it.
var concurrently = regexp.MustCompile(`(?i)\b(INDEX)\s+CONCURRENTLY\b`)

// build runs ddl into a database of a temporary name, then renames it tpl, so that no test ever copies half a template. Another
// process that renamed its own first wins: this one drops its copy and uses that one.
func build(tpl string, ddl []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	admin, err := pgx.Connect(ctx, DSN())
	if err != nil {
		return err
	}
	defer func() { _ = admin.Close(ctx) }()
	tmp := tpl + "_" + randomHex()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+tmp); err != nil {
		return err
	}
	renamed := false
	defer func() {
		if !renamed {
			_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+tmp+" WITH (FORCE)")
		}
	}()
	u, err := urlOf(tmp)
	if err != nil {
		return err
	}
	c, err := pgx.Connect(ctx, u)
	if err != nil {
		return err
	}
	for _, s := range ddl {
		_, err := c.Exec(ctx, s)
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == "25001" { // active_sql_transaction: several statements sent as one are a transaction, and nothing of it is left
			_, err = c.Exec(ctx, concurrently.ReplaceAllString(s, "$1"))
		}
		if err != nil {
			_ = c.Close(ctx)
			return err
		}
	}
	if err := c.Close(ctx); err != nil { // a database is copied or renamed only with no connection to it
		return err
	}
	// no connection, autovacuum's included, may then open on it: each would make a copy wait or fail
	if _, err := admin.Exec(ctx, "ALTER DATABASE "+tmp+" WITH ALLOW_CONNECTIONS false"); err != nil {
		return err
	}
	_, err = admin.Exec(ctx, "ALTER DATABASE "+tmp+" RENAME TO "+tpl)
	var pe *pgconn.PgError
	// duplicate_database: another process's template is the same. Two renames to one name at once pass the existence check together and
	// the second then fails on the catalog's unique index (23505 on pg_database_datname_index): the same case.
	if errors.As(err, &pe) && (pe.Code == "42P04" || pe.Code == "23505") {
		return nil
	}
	renamed = err == nil
	return err
}

// missing says whether err is PostgreSQL's invalid_catalog_name: the template is not there.
func missing(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "3D000"
}

// randomHex is 12 random hexadecimal digits: the tail of a database name.
func randomHex() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%x", b)
}

// create makes a database z0_test_ with the tail options of CREATE DATABASE and returns its name.
func create(t testing.TB, options string) (string, error) {
	t.Helper()
	dsn := DSN()
	ctx, cancel := context.WithTimeout(context.Background(), Patience) // a CREATE DATABASE queues behind the others of a loaded gate
	defer cancel()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		NoPostgres(t, dsn, err)
	}
	name := "z0_test_" + randomHex()
	_, err = admin.Exec(ctx, "CREATE DATABASE "+name+" "+options)
	_ = admin.Close(ctx)
	if err != nil {
		return "", err
	}
	return name, nil
}
