// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	dec "github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
)

// ErrUngoverned is what a [Rule] of a [WithRules] source returns when the source rules nothing about this resource in this request: no rule
// is in force that names it. The resource's own Policy then decides (a resource that declares none stays closed). Any other answer of the
// source, a refusal or a fault, is final: the source was asked and it decides. Experimental.
var ErrUngoverned = dec.ErrUngoverned

// WithRules lets a module supply the [Rule] of resources (Experimental); it is given once, a second WithRules is a setup error: for each resource name rules returns the Rule it keeps for it, nil
// for a resource it does not know. The source ranks above the resource's own Policy(): where its Rule answers, that answer decides and
// the Go Policy is not asked; where it returns [ErrUngoverned] the Policy decides, and a resource with none is closed. So a policy kept as
// data (contrib/policy) can take a resource over from its Go rule with no change of the resource. The Rule is asked as any Rule is: in the
// transaction of the request, through its Reader. At start the probe of the open resources asks it as well.
func WithRules(rules func(resource string) Rule) Option {
	return func(c *config) { c.rules, c.rulesGiven = rules, c.rulesGiven+1 }
}

// closeUnruled is rs with the closed rule on every resource that has none, the last step of the assembly: a resource nothing rules (no
// Policy, no source) refuses every request, whoever asks and whatever the app holds.
func closeUnruled(rs []model.Resource) []model.Resource {
	out := slices.Clone(rs)
	for i := range out {
		if out[i].Policy == nil {
			out[i].Policy = model.Closed
		}
	}
	return out
}

// withRules is rs with the Policy of every resource a source knows made of the source's Rule.
func (c config) withRules(rs []model.Resource) []model.Resource {
	if c.rules == nil {
		return rs
	}
	out := slices.Clone(rs)
	for i := range out {
		own, src := out[i].Policy, c.rules(out[i].Name)
		if src == nil {
			continue
		}
		out[i].Policy = func(ctx context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
			d, err := src(ctx, rd, req)
			if errors.Is(err, ErrUngoverned) {
				if own == nil {
					return model.Deny(), nil
				}
				return own(ctx, rd, req)
			}
			return d, err
		}
	}
	return out
}

// guardReads is rs with the ReadGuard of each resource that has one asked of every get and list after the rules (a source or the Policy, or the
// closed rule) allowed it: the record must pass both, so the guard can only narrow.
func guardReads(rs []model.Resource) []model.Resource {
	out := slices.Clone(rs)
	for i := range out {
		guard, base := out[i].ReadGuard, out[i].Policy
		if guard == nil {
			continue
		}
		out[i].Policy = func(ctx context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
			d, err := base(ctx, rd, req)
			if err != nil || req.Op != model.OpGet && req.Op != model.OpList {
				return d, err
			}
			allowed, conds := model.ScopeOf(d)
			if !allowed {
				return d, nil
			}
			gd, err := guard(ctx, rd, req)
			if err != nil {
				return model.Deny(), err
			}
			if ok, more := model.ScopeOf(gd); ok {
				return model.Allow(append(conds, more...)...), nil
			}
			return model.Deny(), nil
		}
	}
	return out
}

// WithStartup runs f once at start, after the store is open and checked and before anything is served, in one SERIALIZABLE transaction
// that is run again on a serialization failure (Experimental): a module's first write (the seed of a policy). An error stops the start.
// It needs a PostgreSQL store; over the memory store it is not run, and the start says so (a warning).
func WithStartup(f func(ctx context.Context, tx pgx.Tx) error) Option {
	return func(c *config) { c.startup = f }
}

// OperatorEntry is what an operator command of a module reports, and what the operator log keeps: the action, the key it was done to, and
// the digests before and after (never a value: no digest of a Redacted value either).
type OperatorEntry struct{ Action, Key, OldDigest, NewDigest string }

// WithForceActivate sets what `<app> policy force-activate -reason TEXT VERSION` does (Experimental): f runs in one SERIALIZABLE transaction
// with the pgx transaction, outside the API (no token, rule or hook applies; whoever runs the binary with the database credentials is the
// operator), and the core appends the row of the operator log in the same transaction. f must never put a value of a Redacted field in what
// it returns or in its error. Over the memory store the command is refused.
func WithForceActivate(f func(ctx context.Context, tx pgx.Tx, version, reason string) (OperatorEntry, error)) Option {
	return func(c *config) { c.force = f }
}

// rawStore is the store that gives a module's SQL its transaction: the PostgreSQL one.
type rawStore interface {
	Raw(ctx context.Context, fn func(tx pgx.Tx, log func(model.OperatorLogRow) error) error) error
}

// runStartup runs the startup function of the app, if it has one and the store is PostgreSQL.
func (c config) runStartup(ctx context.Context, store model.Store) error {
	raw, ok := store.(rawStore)
	if c.startup != nil && !ok {
		slog.Warn("z0: the memory store runs no startup: a policy seed is not put in force, so every resource a policy engine governs refuses every request; the policy engine needs PostgreSQL (DATABASE_URL)")
	}
	if c.startup == nil || !ok {
		return nil
	}
	return raw.Raw(ctx, func(tx pgx.Tx, _ func(model.OperatorLogRow) error) error { return c.startup(ctx, tx) })
}

// policyCommand runs `policy force-activate -reason TEXT VERSION`: one SERIALIZABLE transaction of the module's function and one row of
// z0_operator_log. Nothing is written for a wrong setup (exit 2).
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
		err = c.check(rs)
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "z0:", err)
		return exitCode(err)
	}
	rs = c.judged(rs)
	switch {
	case c.force == nil:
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
	raw, ok := store.(rawStore)
	if !ok {
		return fail(2, "this store cannot run the command: set DATABASE_URL")
	}
	wctx := model.WithRequestID(model.WithAt(ctx), model.NewID())
	var e OperatorEntry
	err = raw.Raw(wctx, func(tx pgx.Tx, log func(model.OperatorLogRow) error) error {
		var err error
		if e, err = c.force(wctx, tx, f.Arg(0), *reason); err != nil {
			return err
		}
		return log(model.OperatorLogRow{ID: model.NewID(), At: model.AtFrom(wctx), Actor: "operator", Kind: "system", Action: e.Action, Key: e.Key,
			OldDigest: e.OldDigest, NewDigest: e.NewDigest, Reason: *reason, RequestID: model.RequestIDFrom(wctx)})
	})
	if err != nil {
		return fail(1, err)
	}
	_, _ = fmt.Fprintf(stdout, "z0: policy force-activate: %s done (was %s, now %s), logged in %s\n", e.Key, short(e.OldDigest), short(e.NewDigest), databaseOf(getenv("DATABASE_URL")))
	return 0
}
