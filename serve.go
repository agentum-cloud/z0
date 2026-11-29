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
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/rest"
)

// serve makes the App the environment names (see New), binds the address it names, and serves until ctx ends.
func serve(ctx context.Context, rs []model.Resource, getenv func(string) string, stdout, stderr io.Writer, c config) int {
	fail := func(code int, a ...any) int {
		_, _ = fmt.Fprintln(stderr, append([]any{"z0:"}, a...)...)
		return code
	}
	addr, err := bindAddr(getenv)
	if err != nil {
		return fail(exitCode(err), err)
	}
	if getenv("Z0_LISTEN") != "" && getenv("PORT") != "" {
		_, _ = fmt.Fprintln(stderr, "z0: Z0_LISTEN and PORT are both set: using Z0_LISTEN")
	}
	app, err := newApp(ctx, rs, getenv, stderr, c)
	if err != nil {
		return fail(exitCode(err), err)
	}
	defer app.Close()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fail(1, err)
	}
	if tcp, ok := ln.Addr().(*net.TCPAddr); ok && !tcp.IP.IsLoopback() && c.auth == nil {
		_, _ = fmt.Fprintf(stderr, "z0: warning: no authentication: anyone who reaches %s can read and delete every record\n", ln.Addr())
	}
	return listen(ctx, app, ln, readTimeout, stdout, stderr)
}

// bindAddr is where serve listens: Z0_LISTEN as given (host:port; ":8080" is every interface), or localhost:PORT, or localhost:8080.
// Both set: Z0_LISTEN wins, because a PaaS presets PORT; serve says so on stderr.
func bindAddr(getenv func(string) string) (string, error) {
	listen, port := getenv("Z0_LISTEN"), getenv("PORT")
	switch {
	case listen != "":
		if _, _, err := net.SplitHostPort(listen); err != nil {
			return "", wrongSetup(fmt.Errorf("Z0_LISTEN=%q is not host:port: %w", listen, err))
		}
		return listen, nil
	case port != "":
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return "", wrongSetup(fmt.Errorf("PORT=%q is not a port number (0 to 65535)", port))
		}
		return "localhost:" + port, nil
	}
	return "localhost:8080", nil
}

// The limits of a server. A request has 30 s to arrive (a body that drips is cut there), 30 s to be answered from the store (the deadline of
// its context, which cancels the statement on the server: no setting of the session, which a pooler would drop), 60 s to be written, and
// a connection waits 120 s for the next one. /mcp has no write deadline.
const (
	readTimeout    = 30 * time.Second
	requestTimeout = 30 * time.Second
	writeTimeout   = 60 * time.Second
	idleTimeout    = 120 * time.Second
	shutdownGrace  = requestTimeout + 5*time.Second // longer than a request can last, so the exit is 0
)

// Idempotency-Keys older than keyAge are forgotten every purgeEvery.
const (
	purgeEvery = time.Hour
	keyAge     = 24 * time.Hour
)

// listen serves h on ln until ctx ends, then stops taking requests, answers the ones in flight and returns 0, or 1 when it cannot.
func listen(ctx context.Context, h http.Handler, ln net.Listener, readTimeout time.Duration, stdout, stderr io.Writer) int {
	fail := func(a ...any) int {
		_, _ = fmt.Fprintln(stderr, append([]any{"z0:"}, a...)...)
		return 1
	}
	// A /mcp request is a stream that may be open until its 30 s end. When the server stops, the ones open are cancelled at once: Shutdown would wait for them.
	streams, endStreams := context.WithCancel(context.WithoutCancel(ctx))
	defer endStreams()
	srv := &http.Server{Handler: limits(h, streams), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: readTimeout, IdleTimeout: idleTimeout}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	_, _ = fmt.Fprintf(stdout, "z0: serving on http://%s\n", ln.Addr())
	select {
	case err := <-done:
		return fail(err)
	case <-ctx.Done():
	}
	endStreams()
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		return fail("shutdown:", err)
	}
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		return fail(err)
	}
	return 0
}

// limits gives a request, but for /mcp, the write deadline; a request of /mcp also ends when streams does. (The deadline of the
// context is the App's.)
func limits(h http.Handler, streams context.Context) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		if r.URL.Path == "/mcp" {
			defer context.AfterFunc(streams, cancel)()
		} else {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(writeTimeout))
		}
		h.ServeHTTP(w, r.WithContext(ctx))
	})
}

// purgeKeys forgets the Idempotency-Keys older than keyAge every period, until ctx ends. A failure is a line on stderr; the next tick tries again.
func purgeKeys(ctx context.Context, s model.Store, period time.Duration, stderr io.Writer) {
	t := time.NewTicker(period)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := rest.PurgeKeys(ctx, s, time.Now().Add(-keyAge)); err != nil && ctx.Err() == nil {
				_, _ = fmt.Fprintln(stderr, "z0: purging the Idempotency-Keys:", err)
			}
		}
	}
}

// openStore returns the store and what closes it. The options name it first: WithPool (the caller's pool, which stays open) or InMemory.
// Else the environment does: DATABASE_URL and Z0_STORE=memory are two answers to one question, and both set, or none, is an error.
// A pool of the options with Z0_STORE set, or both options, is the same error.
func openStore(ctx context.Context, rs []model.Resource, getenv func(string) string, stderr io.Writer, c config) (model.Store, func(), error) {
	url, kind := getenv("DATABASE_URL"), getenv("Z0_STORE")
	mode := getenv("Z0_SCHEMA_CHECK")
	if c.handler != nil {
		if _, err := model.EnableOutbox(rs, c.handlerFor); err != nil {
			return nil, nil, wrongSetup(err)
		}
	}
	if err := c.authErr(); err != nil {
		return nil, nil, wrongSetup(err)
	}
	if err := c.publicFault(rs); err != nil {
		return nil, nil, wrongSetup(err)
	}
	if err := c.docsFault(rs); err != nil {
		return nil, nil, wrongSetup(err)
	}
	switch {
	case mode != "" && mode != "warn":
		return nil, nil, wrongSetup(fmt.Errorf("Z0_SCHEMA_CHECK=%q: only warn is known", mode))
	case c.pool != nil && c.memory:
		return nil, nil, wrongSetup(errors.New("WithPool and InMemory are both given: choose one"))
	case c.pool != nil && kind != "":
		return nil, nil, wrongSetup(errors.New("WithPool is given and Z0_STORE is set: choose one"))
	case c.handlers > 1:
		return nil, nil, wrongSetup(errors.New("WithHandler is given twice: one handler gets every event, so make one that does both"))
	case c.handlers == 1 && c.handler == nil:
		return nil, nil, wrongSetup(errors.New("WithHandler is given a nil handler"))
	case slices.ContainsFunc(c.mw, func(mw func(http.Handler) http.Handler) bool { return mw == nil }):
		return nil, nil, wrongSetup(errors.New("WithMiddleware is given a nil function"))
	case c.memory:
		return memstore.New(rs...), func() {}, nil
	case c.pool != nil:
	case url != "" && kind != "":
		return nil, nil, wrongSetup(errors.New("DATABASE_URL and Z0_STORE are both set: choose one"))
	case kind == "memory":
		return memstore.New(rs...), func() {}, nil
	case kind != "":
		return nil, nil, wrongSetup(fmt.Errorf("Z0_STORE=%q: only memory is known", kind))
	case url == "":
		return nil, nil, wrongSetup(errors.New("no store: set DATABASE_URL, or Z0_STORE=memory to keep the records in memory"))
	}
	pool, closePool := c.pool, func() {}
	if pool == nil {
		cfg, err := postgres.Config(url)
		if err != nil {
			return nil, nil, wrongSetup(err)
		}
		pool, err = pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			return nil, nil, err
		}
		closePool = pool.Close
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := pool.Ping(cctx); err != nil {
		closePool()
		return nil, nil, fmt.Errorf("the database does not answer: %w", err)
	}
	if err := checkSchema(cctx, pool, rs, c.extra(), mode == "warn", stderr); err != nil {
		closePool()
		return nil, nil, err
	}
	warnUnboundedTimeouts(cctx, pool, stderr)
	s, err := postgres.New(ctx, pool, rs, c.extra()...)
	if err != nil {
		closePool()
		return nil, nil, err
	}
	return s, closePool, nil
}

// checkSchema reads the database and compares it to the declarations. What would make a request fail is an error, unless warn says to go on; the rest is a line on stderr.
func checkSchema(ctx context.Context, pool *pgxpool.Pool, rs []model.Resource, extra []model.Table, warn bool, stderr io.Writer) error {
	db := stdlib.OpenDBFromPool(pool) // closing db releases its connections; the pool stays open
	defer func() { _ = db.Close() }()
	ds, err := migrate.Drift(ctx, db, rs, extra...)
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
		return fmt.Errorf("the database does not match the declarations:\n%s\nrun `<app> ddl` and apply it, or `<app> migrate diff NAME` and apply the file (Z0_SCHEMA_CHECK=warn starts anyway, except where a unique index is missing or a table is hidden by the search_path)", strings.Join(blocking, "\n"))
	}
	return nil
}

// warnUnboundedTimeouts prints one line on stderr for each of statement_timeout, idle_in_transaction_session_timeout and lock_timeout that
// is 0 (unbounded) for the role and database of a fresh connection, with the statement that bounds it. It never refuses: PostgreSQL's
// default is 0, and a failed read is silent (the start check has just talked to the same database).
func warnUnboundedTimeouts(ctx context.Context, pool *pgxpool.Pool, stderr io.Writer) {
	var role, db string
	var values [3]string
	names := [3]string{"statement_timeout", "idle_in_transaction_session_timeout", "lock_timeout"}
	err := pool.QueryRow(ctx, `SELECT current_user, current_database(), current_setting('statement_timeout'),
		current_setting('idle_in_transaction_session_timeout'), current_setting('lock_timeout')`).Scan(&role, &db, &values[0], &values[1], &values[2])
	if err != nil {
		return
	}
	for i, v := range values {
		if v == "0" {
			_, _ = fmt.Fprintf(stderr, "z0: warning: %s is 0 (unbounded): ALTER ROLE %s IN DATABASE %s SET %s = '30s'\n",
				names[i], pgx.Identifier{role}.Sanitize(), pgx.Identifier{db}.Sanitize(), names[i])
		}
	}
}
