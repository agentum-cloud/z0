// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/agentum-cloud/z0/internal/model"
)

// spied is rs with c.spy told of each request the rule of a resource is asked, before the rule answers; rs when there is no spy (an app).
func (c config) spied(rs []model.Resource) []model.Resource {
	if c.spy == nil {
		return rs
	}
	out := slices.Clone(rs)
	for i := range out {
		base := out[i].Policy
		out[i].Policy = func(ctx context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
			c.spy(ctx, req)
			return base(ctx, rd, req)
		}
	}
	return out
}

// policyCommand runs `policy force-activate -reason TEXT seed`: one SERIALIZABLE transaction of the seed ([WithDecisionTables]), with its
// row of z0_operator_log, outside the API (no token, rule or hook applies; whoever runs the binary with the database credentials is the
// operator). Nothing is written for a wrong setup (exit 2).
func policyCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer, schemas []Interface, c config) int {
	if len(args) > 0 && isHelp(args[0]) {
		_, _ = io.WriteString(stdout, usage())
		return 0
	}
	if len(args) == 0 || !known("policy", args[0]) {
		return usageError(stderr)
	}
	f := flagSet("policy force-activate", stderr)
	reason := f.String("reason", "", "")
	if code, done := parseFlags(f, args[1:], 1, stdout, stderr); done {
		return code
	}
	fail := func(code int, a ...any) int {
		_, _ = fmt.Fprintln(stderr, append([]any{"z0: policy force-activate:"}, a...)...)
		return code
	}
	rs, err := resources(schemas)
	if err == nil {
		rs, err = c.check(rs)
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "z0:", err)
		return exitCode(err)
	}
	rs = c.judged(rs)
	switch {
	case !c.decisions.Tables:
		return fail(2, "the app keeps its policy in no module that has this command (policy.Options)")
	case c.memory || getenv("Z0_STORE") != "":
		return fail(2, "a memory store ends with its process: set DATABASE_URL")
	case strings.TrimSpace(*reason) == "" || utf8.RuneCountInString(*reason) > maxForceReason || !utf8.ValidString(*reason) || strings.ContainsRune(*reason, 0):
		return fail(2, fmt.Sprintf("-reason is required: 1 to %d characters of text", maxForceReason))
	}
	store, closeStore, err := openStore(ctx, rs, getenv, stderr, c)
	if err != nil {
		return fail(exitCode(err), err)
	}
	defer closeStore()
	wctx := model.WithRequestID(model.WithAt(ctx), model.NewID())
	var digest string
	err = store.Do(wctx, func(tx model.Tx) (err error) { digest, err = c.judge.Force(wctx, tx, f.Arg(0), *reason); return err })
	if err != nil {
		return fail(1, err)
	}
	_, _ = fmt.Fprintf(stdout, "z0: policy force-activate: %s done (now %s), logged in %s\n", f.Arg(0), short(digest), databaseOf(getenv("DATABASE_URL")))
	return 0
}
