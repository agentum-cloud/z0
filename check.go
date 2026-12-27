// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5/pgconn"
)

// checkCommand runs `check`: it reads the database of DATABASE_URL and says what the start of this program would break in it, one line on stdout for each
// thing. It is 1 with one, 0 with none or for a new database, and 2 whenever it could not look, whatever the reason: a 0 is never a guess.
func checkCommand(ctx context.Context, schemas []Interface, getenv func(string) string, stdout, stderr io.Writer, c config) int {
	found, isNew, err := c.look(ctx, schemas, getenv)
	switch {
	case err != nil:
		_, _ = fmt.Fprintln(stderr, "z0: check: it could not look, so it says nothing of the database:", oneLine(err.Error()))
		return 2
	case isNew:
		_, _ = fmt.Fprintln(stdout, "z0: check: a new database: no table of z0 is in it")
		return 0
	case len(found) == 0:
		_, _ = fmt.Fprintln(stdout, "z0: check: this program fits every table and flow in force")
		return 0
	}
	for _, f := range found {
		_, _ = fmt.Fprintln(stdout, oneLine(f))
	}
	_, _ = fmt.Fprintf(stderr, "z0: check: %d found: do not start this program on the database before each is repaired (docs/deploy.md)\n", len(found))
	return 1
}

// look is what this program does not fit of the database, a line for each: the tables and the flows that will be in force after its first start, the versions
// that runs still follow, and the handlers' Needs. It reads in one transaction and writes nothing: no store is opened, so no plugin is bound or
// started, no owner resolved and nothing delivered.
func (c *config) look(ctx context.Context, schemas []Interface, getenv func(string) string) (found []string, isNew bool, err error) {
	defer func() { // the judge on a table that nobody foresaw: the type only, never a value of the application
		if p := recover(); p != nil {
			found, isNew, err = nil, false, fmt.Errorf("a table panicked the judge (%T)", p)
		}
	}()
	rs, err := c.resources(schemas)
	if err == nil {
		err = c.bindSQL(schemas)
	}
	if err == nil {
		err = c.check(rs)
	}
	if err == nil {
		err = c.environment(rs, getenv)
	}
	if err != nil {
		return nil, false, err
	}
	rs = c.judged(c.folded(rs))
	ers, err := model.EnableOutbox(rs, c.outboxHandlers())
	if err != nil {
		return nil, false, err
	}
	owners, err := ownerSet(getenv, *c)
	if err != nil {
		return nil, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	pool, closePool, err := openPool(ctx, getenv, *c)
	if err != nil {
		return nil, false, withoutAddress(err)
	}
	defer closePool()
	var tables []string
	for _, r := range rs {
		tables = append(tables, r.Plural)
	}
	st, err := postgres.ReadRules(ctx, pool, tables)
	if err != nil || st.New {
		return nil, st.New && err == nil, withoutAddress(err)
	}
	ctx = model.WithRequestID(model.WithAt(ctx), model.NewID())
	tx, shut, found, err := c.judge.Foresee(ctx, &st, owners)
	if err != nil {
		return nil, false, err
	}
	ops := fl.NewOps(rs)
	for _, v := range st.FlowVersions {
		what := fmt.Sprintf("the flow %q, version %s", v.Flow, v.ID)
		if v.InForce {
			what += " in force"
		}
		if v.ID == "" {
			what = fmt.Sprintf("the flow %q of the seed, with which the start is refused", v.Flow)
		}
		if v.Runs > 0 {
			what += fmt.Sprintf(" (unfinished runs: %d)", v.Runs)
		}
		for _, f := range ops.Unfit(v.Definition, v.Saved) {
			found = append(found, what+": "+f)
		}
	}
	a := &App{peers: peersOf(ers), marks: map[string]*handlerMark{}} // the app of the questions alone, as init's
	for _, m := range c.marks {
		a.marks[m.Name] = m
	}
	missing, on, err := a.unmet(a.carry(ctx), *c, nil, tx, shut, func(string) bool { return true })
	for i, m := range missing {
		line := m.Error() + "; the start is refused"
		if cure := c.judge.Cure(on[i]); cure != "" {
			line += ": " + cure
		}
		found = append(found, line)
	}
	return found, false, err
}

// environment is what serve refuses of its variables before it opens the database or a port, by the functions serve asks.
func (c config) environment(rs []model.Resource, getenv func(string) string) error {
	_, _, err := listenEnv(getenv)
	if err == nil {
		_, _, err = guardEnv(getenv)
	}
	if err == nil {
		_, err = c.startPins(rs, getenv)
	}
	if err == nil {
		_, err = schemaEnv(getenv)
	}
	return err
}

// withoutAddress is err without what it repeats of DATABASE_URL, but for the host, the user or the database that PostgreSQL itself names in a refusal.
func withoutAddress(err error) error {
	if _, ok := errors.AsType[*pgconn.ParseConfigError](err); ok {
		return errors.New("DATABASE_URL cannot be used: its form, a parameter of it, or a certificate file that it names")
	}
	if e, ok := errors.AsType[*pgconn.ConnectError](err); ok {
		return fmt.Errorf("the database does not answer: %w", e.Unwrap())
	}
	return err
}

// oneLine is s on one line, every other character that is not printed written out: a name that is read out of a database makes no line of its own.
func oneLine(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteByte(' ')
		case strconv.IsPrint(r):
			b.WriteRune(r)
		default:
			b.WriteString(strings.Trim(strconv.QuoteRuneToASCII(r), "'"))
		}
	}
	return b.String()
}
