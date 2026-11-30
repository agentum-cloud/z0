// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
)

// commands is the one list of the commands of Run: usage is printed from it, and a test holds the README table and the doc comment
// of Run to it. use is how the command is written; does what it does.
var commands = []struct{ use, does string }{
	{"[serve]", "serve the API (the default)"},
	{"mcp", "serve MCP on stdin and stdout"},
	{"ddl", "print the DDL of the tables"},
	{"migrate diff NAME", "write the migration that reaches the declarations"},
	{"migrate lint", "analyze the migrations"},
	{"migrate check", "fail when the migrations do not reach the declarations"},
	{"migrate hash", "write atlas.sum for the migration files, after one was added by hand"},
}

// words are the words that name the command of a table row, without its arguments (NAME) and the brackets of the default.
func words(use string) []string {
	var w []string
	for _, x := range strings.Fields(strings.Trim(use, "[]")) {
		if x != strings.ToUpper(x) {
			w = append(w, x)
		}
	}
	return w
}

// known says whether the words (a command, or migrate and its subcommand) name a row of the table: run and migrateCommand
// dispatch only what is here, so a command cannot be added to a switch alone.
func known(w ...string) bool {
	return slices.ContainsFunc(commands, func(c struct{ use, does string }) bool { return slices.Equal(words(c.use), w) })
}

// usage is the text printed for a command line that is wrong.
func usage() string {
	var b strings.Builder
	for i, c := range commands {
		lead := "       "
		if i == 0 {
			lead = "usage: "
		}
		fmt.Fprintf(&b, "%s<app> %-24s%s\n", lead, c.use, c.does)
	}
	b.WriteString("migrate takes -dir (default z0/migrations) and the scratch database Z0_DEV_DATABASE_URL.\n")
	b.WriteString("help, -h and --help print this on stdout and exit 0.\n")
	return b.String()
}

// migrateCommand runs migrate diff NAME, lint, check or hash over the directory of -dir and the development database of Z0_DEV_DATABASE_URL.
func migrateCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer, schemas []Interface, c config) int {
	if len(args) > 0 && isHelp(args[0]) {
		_, _ = io.WriteString(stdout, usage())
		return 0
	}
	if len(args) == 0 || !known("migrate", args[0]) {
		return usageError(stderr)
	}
	sub := args[0]
	f := flagSet("migrate "+sub, stderr)
	dir := f.String("dir", "z0/migrations", "")
	want := 0
	if sub == "diff" {
		want = 1
	}
	if code, done := parseFlags(f, args[1:], want, stdout, stderr); done {
		return code
	}
	if sub == "hash" { // reads and writes the directory only: no declarations, no database
		if err := migrate.Hash(*dir); err != nil {
			_, _ = fmt.Fprintln(stderr, "z0:", err)
			return 1
		}
		_, _ = fmt.Fprintln(stdout, "atlas.sum: written")
		return 0
	}
	rs, err := resources(schemas)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	url := getenv("Z0_DEV_DATABASE_URL")
	if url == "" {
		_, _ = fmt.Fprintln(stderr, "z0: Z0_DEV_DATABASE_URL is not set: migrate replays the migrations on a scratch database and wipes it, so it is never DATABASE_URL")
		return 2
	}
	if _, err := pgx.ParseConfig(url); err != nil {
		_, _ = fmt.Fprintln(stderr, "z0: Z0_DEV_DATABASE_URL:", err)
		return 2
	}
	cfg := migrate.Config{Dir: *dir, DevURL: url}
	switch sub {
	case "diff":
		name, err := migrate.Diff(ctx, cfg, rs, f.Arg(0), c.extra()...)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "z0:", err)
			return 1
		}
		if name == "" {
			name = "no changes"
		} else {
			name = filepath.Join(*dir, name)
		}
		_, _ = fmt.Fprintln(stdout, name)
	case "lint":
		ds, err := migrate.Lint(ctx, cfg, 0)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "z0:", err)
			return 1
		}
		for _, d := range ds {
			_, _ = fmt.Fprintf(stdout, "%s:%d %s %s\n", d.File, d.Line, d.Code, d.Text)
		}
		if len(ds) > 0 {
			return 1
		}
	case "check":
		if err := migrate.Check(ctx, cfg, rs, c.extra()...); err != nil {
			_, _ = fmt.Fprintln(stderr, "z0:", err)
			return 1
		}
	default: // a row of the table that this switch does not dispatch
		return usageError(stderr)
	}
	return 0
}

// mcpCommand serves MCP on stdin and stdout against the service serve would run: the same store, the same check at start, and logs on stderr only.
func mcpCommand(ctx context.Context, rs []model.Resource, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer, c config) int {
	fail := func(err error) int {
		_, _ = fmt.Fprintln(stderr, "z0:", err)
		return exitCode(err)
	}
	store, closeStore, err := openStore(ctx, rs, getenv, stderr, c)
	if err != nil {
		return fail(err)
	}
	defer closeStore()
	api, err := newAPI(rs, store, c)
	if err != nil {
		return fail(err)
	}
	defer startOutbox(store, api, c)()
	if c.auth != nil { // Z0_TOKEN is read only here, and Z0_ACTOR, which would bypass the verifier, is refused
		if getenv("Z0_ACTOR") != "" {
			return fail(wrongSetup(errors.New("Z0_ACTOR is set and WithAuth is on: the actor is the one the verifier gives Z0_TOKEN")))
		}
		vctx, cancel := context.WithTimeout(ctx, requestTimeout)
		p, err := c.auth.stdio(vctx, getenv("Z0_TOKEN"))
		cancel()
		if err != nil {
			return fail(wrongSetup(err))
		}
		warnNoPolicy(rs, stderr)
		inner := api
		api = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			inner.ServeHTTP(w, r.WithContext(c.auth.into(r.Context(), p)))
		})
	} else if id := getenv("Z0_ACTOR"); id != "" {
		if !utf8.ValidString(id) || strings.ContainsRune(id, 0) {
			return fail(wrongSetup(errors.New("Z0_ACTOR is not valid text")))
		}
		inner := api
		api = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			inner.ServeHTTP(w, r.WithContext(WithActor(r.Context(), id)))
		})
	}
	srv, err := newMCP(api, c)
	if err != nil {
		return fail(err)
	}
	if err := srv.Run(ctx, &sdk.IOTransport{Reader: io.NopCloser(stdin), Writer: nopWriteCloser{stdout}}); err != nil && !errors.Is(err, io.EOF) && ctx.Err() == nil {
		return fail(err)
	}
	return 0
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
