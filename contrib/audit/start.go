// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// Option says what the start asks of the trail (see [Plugin]).
type Option func(*trail)

type trail struct {
	of       []z0.Interface // nil: what the application serves
	off      []string
	required bool
}

// Of says of which resources the trail is, as they are given to [SQL]: the same list, and the same names left out on purpose. The start then asks for the
// triggers of these, and of decisions and flows. Missing coverage of people, clients and settings is always reported. Without it the trail is of all the application serves.
func Of(rs []z0.Interface, off ...string) Option {
	return func(t *trail) { t.of, t.off = append([]z0.Interface{}, rs...), off }
}

// Required refuses a missing or broken trail and a database that cannot report its state.
// Missing triggers for a module's people, OAuth clients and settings remain warnings.
func Required() Option { return func(t *trail) { t.required = true } }

// Missing triggers on module resources are advisory even with Required.
func (t trail) check(h z0.Host, modules []z0.Interface) (notes []string, err error) {
	way := cure
	if t.of == nil {
		t.of, way = h.Schemas, cure+ownAlone
	}
	var advisory []string
	for _, s := range modules {
		name := z0.ResourceName(s)
		if name != "user" && name != "oauth_client" && name != "setting" {
			continue
		}
		if slices.Contains(t.off, name) {
			notes = append(notes, "audit: the trail leaves out "+name)
			continue
		}
		advisory = append(advisory, name)
		same := func(x z0.Interface) bool { return z0.ResourceName(x) == name }
		if !slices.ContainsFunc(t.of, same) {
			if i := slices.IndexFunc(h.Schemas, same); i >= 0 {
				t.of = append(slices.Clone(t.of), h.Schemas[i])
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	faults, err := t.faults(ctx, platform.Pool(h), advisory, &notes)
	if err != nil {
		err = fmt.Errorf("cannot tell whether the trail is whole: %w", err)
		if e, ok := errors.AsType[*pgconn.PgError](err); ok && e.Code == "42501" { // insufficient_privilege
			err = fmt.Errorf("%w (the role of the application needs SELECT on pg_catalog.pg_trigger and pg_catalog.pg_proc)", err)
		}
		if t.required {
			return notes, err
		}
		return append(notes, "audit: "+err.Error()), nil
	}
	if len(faults) > 0 && t.required {
		return notes, errors.New(strings.Join(faults, "\n") + "\n" + way)
	}
	for _, f := range faults {
		notes = append(notes, "audit: "+f+". "+way)
	}
	return notes, nil
}

// cure ends each warning, and the refusal once; ownAlone follows it where nothing says yet of which resources the trail is.
const (
	cure = "To repair it, print audit.BusinessSQL on two logins or audit.SQL on one with these resources and apply it as a migration (`go run ./z0/trail`, where `z0 init` made the application, prints those of z0/schema): " +
		"docs/audit.md, \"What the start says\""
	ownAlone = ". To keep a trail of your own resources alone, write `audit.Plugin(audit.Of(schema.All))` in main.go"
)

// What is wrong with the trigger of a resource, in the order it is said.
const (
	missing = "has no trigger"
	off     = "has a trigger that is off"
	another = "has a trigger that calls another function"
	fields  = "has a trigger that was made for other fields than it has now"
	events  = "has a trigger that does not run at every write"
)

// theirSQL says of the function p that it is in the schema of the audits that the application reads, and that its search_path leads there and nowhere before:
// as [SQL] makes it. A function of the same text that is set otherwise writes into the audits of another schema.
const (
	audits   = `(SELECT n.nspname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.oid = to_regclass('audits'))`
	theirSQL = `coalesce(p.pronamespace = (SELECT oid FROM pg_namespace WHERE nspname = ` + audits + `), false), coalesce(NOT p.prosecdef AND p.proconfig = CASE WHEN to_regclass('public.z0_installation') IS NOT NULL THEN ARRAY['search_path=pg_catalog, pg_temp'] ELSE ARRAY[format('search_path=pg_catalog, %I, pg_temp', ` + audits + `)] END, false)`
)

// triggerSQL reads the trigger $2[i] of the table $1[i], in the order given: how it is enabled ("" for no trigger), whether it runs after each insert, update and
// delete of a row whatever is in it (tgtype: 1 a row, 4, 8 and 16 the three), and the function it calls.
const triggerSQL = `SELECT coalesce(t.tgenabled::text, ''), coalesce(t.tgtype = 29 AND t.tgqual IS NULL AND cardinality(t.tgattr::int2[]) = 0, false), coalesce(t.tgargs, ''), coalesce(p.proname, ''), coalesce(p.prosrc, ''), ` + theirSQL + `
	FROM unnest($1::text[], $2::text[]) WITH ORDINALITY w(tb, tg, i)
	LEFT JOIN pg_trigger t ON t.tgrelid = to_regclass(quote_ident(w.tb)) AND t.tgname = w.tg AND NOT t.tgisinternal
	LEFT JOIN pg_proc p ON p.oid = t.tgfoid ORDER BY w.i`

// keeps says that a trigger with these arguments keeps each field of t, and none that is sealed. One that knows a field more is of a version of the application
// beside this one, before or after it, and the trail of this one is whole.
func (t trigger) keeps(args []byte) bool {
	of := strings.Split(string(args), "\x00") // each argument ends so
	var has []string
	if len(of) != 3 || of[0] != t.resource || json.Unmarshal([]byte(of[1]), &has) != nil {
		return false
	}
	return !slices.ContainsFunc(t.fields, func(f string) bool { return !slices.Contains(has, f) }) && !slices.ContainsFunc(t.sealed, func(f string) bool { return slices.Contains(has, f) })
}

// faults says how the database differs from what [SQL] prints for the resources of t: one line for the function and one for each resource, or one for all that
// have the same fault where they are many.
func (t trail) faults(ctx context.Context, pool *pgxpool.Pool, advisory []string, notes *[]string) (out []string, err error) {
	ts, err := triggersOf(t.of, t.off)
	if err != nil {
		return nil, err
	}
	tables, names := make([]string, len(ts)), make([]string, len(ts))
	for i, one := range ts {
		tables[i], names[i] = one.table, one.name()
	}
	sql := function
	var protected bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.z0_installation') IS NOT NULL`).Scan(&protected); err != nil {
		return nil, err
	}
	if protected {
		sql = platform.AuditSQL()
	}
	_, body, _ := strings.Cut(sql, "AS $$")
	body, _, _ = strings.Cut(body, "$$")

	with, called, older := map[string][]string{}, false, false
	rows, err := pool.Query(ctx, triggerSQL, tables, names)
	if err != nil {
		return nil, err
	}
	i := 0
	var enabled, proc, source string
	var always, here, set bool
	var args []byte
	if _, err := pgx.ForEachRow(rows, []any{&enabled, &always, &args, &proc, &source, &here, &set}, func() error {
		one, what := ts[i], ""
		i++
		switch {
		case enabled == "":
			if slices.Contains(advisory, one.resource) {
				*notes = append(*notes, "audit: "+one.resource+" has no trigger. Add the module resources to z0/trail/main.go before running go run ./z0/trail and applying the migration (docs/audit.md, What the start says)")
				return nil
			}
			what = missing
		case enabled != "O" && enabled != "A": // D is off, and R runs in a replica alone
			what = off
		case proc != "z0_audit" || !here:
			what = another
		case !one.keeps(args):
			what = fields
		case !always:
			what = events
		}
		if what != "" {
			with[what] = append(with[what], fmt.Sprintf("%q", one.resource))
		}
		if proc == "z0_audit" && here {
			called, older = true, older || source != body || !set
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if !called {
		if err := pool.QueryRow(ctx, `SELECT coalesce(p.prosrc, ''), `+theirSQL+` FROM (SELECT) one LEFT JOIN pg_proc p ON p.oid = to_regprocedure('z0_audit()')`).Scan(&source, &here, &set); err != nil {
			return nil, err
		}
		older = source != body || !here || !set
	}
	switch {
	case older && !called && source == "":
		out = append(out, "nothing is written into the audit trail: the database has no function z0_audit()")
	case older:
		out = append(out, "the function z0_audit() of the database, which writes the audit trail, is another than this release prints")
	}
	const few = 3
	for _, what := range []string{missing, off, another, fields, events} {
		switch of := with[what]; {
		case len(of) > few:
			out = append(out, fmt.Sprintf("the audit trail is not whole: each of %d resources %s: %s", len(of), what, strings.Join(of, ", ")))
		default:
			for _, one := range of {
				out = append(out, "the audit trail is not whole: "+one+" "+what)
			}
		}
	}
	return out, nil
}
