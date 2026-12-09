// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/engine"
)

// The startup tier is one list: z0.http. and z0.db. keys, and no other.
func TestIsStartupSetting(t *testing.T) {
	t.Parallel()
	for key, want := range map[string]bool{"z0.http.listen": true, "z0.db.pool_max": true, "z0.api.max_page": false, "shop.http.x": false, "z0.httpx": false} {
		if got := IsStartupSetting(key); got != want {
			t.Errorf("IsStartupSetting(%q) = %v, want %v", key, got, want)
		}
	}
}

// A handler hears the write of `settings force` as the move force, with no actor and the id of the command's request.
func TestAHandlerHearsTheForceMove(t *testing.T) {
	u := scratch(t)
	s := &sink{}
	opts := []Option{WithSettings(sMax), WithSettingsResource("ovrs"), withHandler(th("h9", s.handle, "ovr")), quick}
	schemas := []Interface{Ovr{}}
	var o, e syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, schemas, append(allowAllSeed(schemas), opts...)...); code != 0 {
		t.Fatal(e.String())
	}
	exec(t, u, o.String())
	code, out, errs := do2(t, envOf("DATABASE_URL", u), schemas, opts, "settings", "force", "-reason", "ops", "t.api.max_page", "9")
	if code != 0 || !strings.Contains(out, "logged") {
		t.Fatalf("force: %d %q %q", code, out, errs)
	}
	a, err := newEnv(envOf("DATABASE_URL", u), schemas, append(allowAllSeed(schemas), opts...)...) // the app that starts later delivers what the command enqueued
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	es := s.ops(t, "create")
	if es[0].Action != "force" || es[0].Resource != "ovr" || es[0].Actor != "" || es[0].RecordID == "" || es[0].Version != 1 || es[0].RequestID == "" || s.actor {
		t.Errorf("the event of force: %+v actor %t", es[0], s.actor)
	}
	if code, _, errs := do2(t, envOf("DATABASE_URL", u), schemas, opts, "settings", "force", "-reason", "again", "t.api.max_page", "11"); code != 0 {
		t.Fatalf("a second force: %d %q", code, errs)
	}
	if es := s.ops(t, "create", "update"); es[1].Action != "force" || es[1].Version != 2 || es[1].RecordID != es[0].RecordID {
		t.Errorf("the second event: %+v", es[1])
	}
}

// logCount is the number of rows of z0_operator_log.
func logCount(t *testing.T, u string) (n int) {
	t.Helper()
	ctx := context.Background()
	c, err := pgx.Connect(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	if err := c.QueryRow(ctx, `SELECT count(*) FROM z0_operator_log`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

var sRed = &Setting[string]{Key: "t.net.hosts", Default: "a.internal.example", OneOf: []string{"a.internal.example", "b.internal.example"}, Redacted: true}

// Every wrong setup is exit 2 and writes nothing; the command works on the same database afterwards.
func TestSettingsForceRefusesAWrongSetupAndWritesNothing(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	opts := []Option{WithSettings(sMax, sRed), WithSettingsResource("ovrs")}
	schemas := []Interface{Ovr{}}
	var o, e syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, schemas, append(allowAllSeed(schemas), opts...)...); code != 0 {
		t.Fatal(e.String())
	}
	exec(t, u, o.String())
	env := envOf("DATABASE_URL", u)
	for name, args := range map[string][]string{
		"no reason":     {"t.api.max_page", "9"},
		"empty reason":  {"-reason", " ", "t.api.max_page", "9"},
		"long reason":   {"-reason", strings.Repeat("x", 501), "t.api.max_page", "9"},
		"above bounds":  {"-reason", "r", "t.api.max_page", "101"},
		"not json":      {"-reason", "r", "t.api.max_page", "nine"},
		"unknown key":   {"-reason", "r", "t.api.nothing", "9"},
		"startup key":   {"-reason", "r", "z0.http.listen", `":1"`},
		"qualified key": {"-reason", "r", "t.api.max_page@eu", "9"},
		"one word":      {"-reason", "r", "t.api.max_page"},
		"too big":       {"-reason", "r", "t.api.max_page", `"` + strings.Repeat("x", 5000) + `"`},
		"a flag":        {"-nope", "t.api.max_page", "9"},
	} {
		if code, out, _ := do2(t, env, schemas, opts, append([]string{"settings", "force"}, args...)...); code != 2 || strings.Contains(out, "logged") {
			t.Errorf("%s: exit %d %q", name, code, out)
		}
	}
	for name, tc := range map[string]struct {
		env  func(string) string
		opts []Option
	}{
		"memory store":     {envOf("DATABASE_URL", u, "Z0_STORE", "memory"), opts},
		"no settings":      {env, []Option{WithSettingsResource("ovrs")}},
		"no resource":      {env, []Option{WithSettings(sMax)}},
		"no such resource": {env, []Option{WithSettings(sMax), WithSettingsResource("nope")}},
	} {
		if code, out, _ := do2(t, tc.env, schemas, tc.opts, "settings", "force", "-reason", "r", "t.api.max_page", "9"); code != 2 || strings.Contains(out, "logged") {
			t.Errorf("%s: exit %d %q", name, code, out)
		}
	}
	if n := logCount(t, u); n != 0 {
		t.Fatalf("a refused force wrote %d log rows", n)
	}
	code, out, errs := do2(t, env, schemas, opts, "settings", "force", "-reason", "r", "t.api.max_page", "9")
	pu, _ := url.Parse(u)
	if want := "logged in db " + pu.Host + pu.Path + "\n"; code != 0 || !strings.HasSuffix(out, want) || strings.Contains(out+errs, "z0:z0") {
		t.Fatalf("a right force: %d %q %q, want the line to end %q", code, out, errs, want)
	}
}

// databaseOf names host:port/name and never the user or the password.
func TestTheDatabaseOfTheForceLineHasNoPassword(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"postgres://admin:s3cret@db.example:5432/shop?sslmode=disable": "db db.example:5432/shop",
		"postgresql://admin:s3cret@10.0.0.5/shop":                      "db 10.0.0.5/shop",
		"host=db user=admin password=s3cret dbname=shop":               "a database (its address is not a URL)",
	} {
		if got := databaseOf(in); got != want || strings.Contains(got, "s3cret") || strings.Contains(got, "admin") {
			t.Errorf("databaseOf(%q) = %q, want %q", in, got, want)
		}
	}
}

// The value of a Redacted setting comes from stdin and is in no output, error or log row, whether the force succeeds or is refused.
func TestSettingsForceNeverPrintsARedactedValue(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	opts := []Option{WithSettings(sRed), WithSettingsResource("ovrs")}
	schemas := []Interface{Ovr{}}
	var o, e syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, schemas, append(allowAllSeed(schemas), opts...)...); code != 0 {
		t.Fatal(e.String())
	}
	exec(t, u, o.String())
	for _, tc := range []struct {
		in   string
		code int
	}{{`"b.internal.example"` + "\n", 0}, {`"zzz.internal.example"`, 2}, {`not json zzz.internal.example`, 2}} {
		var out, errs syncBuffer
		code := run(context.Background(), []string{"settings", "force", "-reason", "rotate", "t.net.hosts", "-"}, envOf("DATABASE_URL", u), strings.NewReader(tc.in), &out, &errs, schemas, append(allowAllSeed(schemas), opts...)...)
		if all := out.String() + errs.String(); code != tc.code || strings.Contains(all, "internal.example") || strings.Contains(all, engine.Digest(strings.TrimSpace(tc.in))[:12]) {
			t.Errorf("%q: exit %d, output %q", tc.in, code, all)
		}
	}
	ctx := context.Background()
	c, err := pgx.Connect(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	var row, action string
	var olds, news *string
	if err := c.QueryRow(ctx, `SELECT concat_ws('|', actor, kind, action, key, reason), action, old_digest, new_digest FROM z0_operator_log`).Scan(&row, &action, &olds, &news); err != nil || strings.Contains(row, "internal.example") {
		t.Fatalf("the log row %q: %v", row, err)
	}
	if action != "settings.force.redacted" || olds != nil || news != nil { // a digest of a low-entropy secret allows guessing offline
		t.Fatalf("a Redacted force logged action %q, digests %v %v: want none", action, olds, news)
	}
}

// do2 is do with options.
func do2(t *testing.T, getenv func(string) string, schemas []Interface, opts []Option, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var o, e syncBuffer
	code = run(context.Background(), args, getenv, nil, &o, &e, schemas, append(allowAllSeed(schemas), opts...)...)
	return code, o.String(), e.String()
}
