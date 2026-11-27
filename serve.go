// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
)

// serve opens the store the environment names, checks a database against the declarations, and serves until ctx ends.
func serve(ctx context.Context, rs []model.Resource, getenv func(string) string, stdout, stderr io.Writer, c config) int {
	fail := func(a ...any) int {
		_, _ = fmt.Fprintln(stderr, append([]any{"z0:"}, a...)...)
		return 1
	}
	store, closeStore, err := openStore(ctx, rs, getenv, stderr)
	if err != nil {
		return fail(err)
	}
	defer closeStore()
	h, err := newHandler(rs, store, c)
	if err != nil {
		return fail(err)
	}
	addr := "localhost:8080"
	if p := getenv("PORT"); p != "" {
		addr = ":" + p
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fail(err)
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	_, _ = fmt.Fprintf(stdout, "z0: serving on http://%s\n", ln.Addr())
	select {
	case err = <-done:
		return fail(err)
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		return fail("shutdown:", err)
	}
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		return fail(err)
	}
	return 0
}

// openStore returns the store of the environment and what closes it. DATABASE_URL and Z0_STORE=memory are two answers to one question: both set, or none, is an error.
func openStore(ctx context.Context, rs []model.Resource, getenv func(string) string, stderr io.Writer) (model.Store, func(), error) {
	url, kind := getenv("DATABASE_URL"), getenv("Z0_STORE")
	switch {
	case url != "" && kind != "":
		return nil, nil, errors.New("DATABASE_URL and Z0_STORE are both set: choose one")
	case kind == "memory":
		return memstore.New(rs...), func() {}, nil
	case kind != "":
		return nil, nil, fmt.Errorf("Z0_STORE=%q: only memory is known", kind)
	case url == "":
		return nil, nil, errors.New("no store: set DATABASE_URL, or Z0_STORE=memory to keep the records in memory")
	}
	mode := getenv("Z0_SCHEMA_CHECK")
	if mode != "" && mode != "warn" {
		return nil, nil, fmt.Errorf("Z0_SCHEMA_CHECK=%q: only warn is known", mode)
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := pool.Ping(cctx); err != nil {
		pool.Close()
		return nil, nil, fmt.Errorf("the database does not answer: %w", err)
	}
	if err := checkSchema(cctx, pool, rs, mode == "warn", stderr); err != nil {
		pool.Close()
		return nil, nil, err
	}
	s, err := postgres.New(pool, rs)
	if err != nil {
		pool.Close()
		return nil, nil, err
	}
	return s, pool.Close, nil
}

// checkSchema reads the database and compares it to the declarations. What would make a request fail is an error, unless warn says to go on; the rest is a line on stderr.
func checkSchema(ctx context.Context, pool *pgxpool.Pool, rs []model.Resource, warn bool, stderr io.Writer) error {
	db := stdlib.OpenDBFromPool(pool) // closing db releases its connections; the pool stays open
	defer func() { _ = db.Close() }()
	ds, err := migrate.Drift(ctx, db, rs)
	if err != nil {
		return fmt.Errorf("the database cannot be checked: %w", err)
	}
	var blocking []string
	for _, d := range ds {
		if d.Kind.Blocking() && (!warn || d.Kind.Unwaivable()) {
			blocking = append(blocking, "  "+d.Text)
			continue
		}
		_, _ = fmt.Fprintln(stderr, "z0: warning:", d.Text)
	}
	if len(blocking) > 0 {
		return fmt.Errorf("the database does not match the declarations:\n%s\nrun `<app> ddl` and apply it, or `<app> migrate diff NAME` and apply the file (Z0_SCHEMA_CHECK=warn starts anyway, except where a unique index is missing)", strings.Join(blocking, "\n"))
	}
	return nil
}
