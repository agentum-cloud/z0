// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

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

// withRules is rs with the Policy of every resource a source knows made of the source's Rule. A rule written in Go (a Policy, a source an
// app gives by WithRules) never admits a visitor's write: only a row of a permission table on $request.anonymous does (the engine keeps
// the visitor's reads to Public).
func (c config) withRules(rs []model.Resource) []model.Resource {
	out := slices.Clone(rs)
	for i := range out {
		out[i].Policy = noVisitorWrite(out[i].Policy)
		if c.rules == nil {
			continue
		}
		own, src := out[i].Policy, c.rules(out[i].Name)
		if src == nil {
			continue
		}
		if c.rulesGiven > 0 { // the app's source, not core's judge
			src = noVisitorWrite(src)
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

// noVisitorWrite is the Go rule p refusing a visitor's every write before p is asked (nil stays nil: closed).
func noVisitorWrite(p model.Rule) model.Rule {
	if p == nil {
		return nil
	}
	return func(ctx context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
		if req.Anonymous && req.Op != model.OpGet && req.Op != model.OpList {
			return model.Deny(), nil
		}
		return p(ctx, rd, req)
	}
}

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
				return model.Mask(model.Allow(append(conds, more...)...), model.MaskOf(d)), nil
			}
			return model.Deny(), nil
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
		err = c.check(rs)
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
