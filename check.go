// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"

	dec "github.com/agentum-cloud/z0/internal/decision"

	"github.com/agentum-cloud/z0/internal/duties"
	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// RegisterDatabaseUse records a reason from schemas_gen.go for check, even
// in a binary deployed without its source tree. It grants nothing.
func RegisterDatabaseUse(use string) {
	databaseMu.Lock()
	defer databaseMu.Unlock()
	databaseNotes = append(databaseNotes, use)
}

var databaseMu sync.Mutex
var databaseNotes []string

// checkCommand runs `check`: it reads the database of DATABASE_URL and says what the start of this program would break in it, one line on stdout for each
// thing. It is 1 with one, 0 with none or for a new database, and 2 whenever it could not look, whatever the reason: a 0 is never a guess. What a migration has yet
// to change is a note beside it and no part of the exit code: a release asks before its migration too. So is what no person wrote ([config.besides]).
func checkCommand(ctx context.Context, schemas []Interface, getenv func(string) string, stdout, stderr io.Writer, c config) int {
	databaseMu.Lock()
	notes := slices.Clone(databaseNotes)
	databaseMu.Unlock()
	for _, use := range notes {
		_, _ = fmt.Fprintln(stdout, "z0: check: database:", oneLine(use))
	}
	found, note, beside, isNew, err := c.look(ctx, schemas, getenv)
	switch {
	case err != nil:
		_, _ = fmt.Fprintln(stderr, "z0: check: it could not look, so it says nothing of the database:", oneLine(err.Error()))
		return 2
	case isNew:
		_, _ = fmt.Fprintln(stdout, "z0: check: a new database: no table of z0 is in it")
	case len(found) == 0 && note == "":
		_, _ = fmt.Fprintln(stdout, "z0: check: this program fits the tables, and every rule and flow in force")
	case len(found) == 0:
		_, _ = fmt.Fprintln(stdout, "z0: check: every rule and flow in force fits,", oneLine(note))
	}
	for _, f := range found {
		_, _ = fmt.Fprintln(stdout, oneLine(f))
	}
	if len(found) > 0 && note != "" {
		_, _ = fmt.Fprintln(stdout, "z0: check: beside that,", oneLine(strings.TrimPrefix(note, "but ")))
	}
	for _, b := range beside {
		_, _ = fmt.Fprintln(stdout, "z0: check: "+oneLine(b))
	}
	if len(found) == 0 {
		return 0
	}
	_, _ = fmt.Fprintf(stderr, "z0: check: %d found: do not start this program on the database before each is repaired (docs/deploy.md)\n", len(found))
	return 1
}

// tables is what check notes of the tables, and of the functions and triggers of the plugins: "" where the start takes them; all that it refuses them for, by which
// a reader tells a migration that is missing from a database that is ahead; and what nobody could look at, and why, with the rights that the role lacks where it is
// that.
func (c *config) tables(ctx context.Context, pool *pgxpool.Pool, rs []model.Resource, warn bool) string {
	behind, denied, err := c.compared(ctx, pool, rs, warn)
	var says []string
	if len(behind) > 0 {
		says = append(says, "the tables are not those of this program, and the start is refused until they are: "+strings.Join(behind, "; "))
	}
	what := "nobody looked whether the tables fit: "
	if len(behind) > 0 {
		what = "nobody looked at all of them: "
	}
	switch {
	case denied:
		says = append(says, what+"for that the role needs "+c.rights())
	case err != nil:
		says = append(says, what+withoutAddress(err).Error())
	}
	if says == nil {
		return ""
	}
	return "but " + strings.Join(says, "; and ")
}

// compared is what the start refuses the database for, whether something was left out for a right that the role lacks, and why all or a part was left out otherwise.
func (c *config) compared(ctx context.Context, pool *pgxpool.Pool, rs []model.Resource, warn bool) (behind []string, denied bool, err error) {
	isDenied := func(err error) bool {
		e, ok := errors.AsType[*pgconn.PgError](err)
		return ok && e.Code == "42501" // insufficient_privilege
	}
	ds, _, err := schemaDrift(ctx, pool, rs, c.extra(rs), c.sql, warn)
	for _, d := range ds {
		switch {
		case d.Err == nil:
			behind = append(behind, d.Text)
		case isDenied(d.Err):
			denied = true
		case refusedOfSession(d.Err):
			err = d.Err
		default: // what it stands on is not there
			behind = append(behind, d.Text)
		}
	}
	if anyUnsealed(ds) {
		behind = append(behind, sealAdvice)
	}
	return behind, denied || isDenied(err), err
}

// refusedOfSession says that err is of the session that asked and not of what it asked: one that only reads (25006), or that was cancelled (class 57).
func refusedOfSession(err error) bool {
	e, ok := errors.AsType[*pgconn.PgError](err)
	return !ok || e.Code == "25006" || strings.HasPrefix(e.Code, "57")
}

// rights is what a role needs to compare the tables, beside the right to read them.
func (c *config) rights() string {
	var schemas []string
	for _, r := range c.sql {
		objs, _ := migrate.ParseSQL(r.Text) // (bindSQL has read it)
		for _, o := range objs {
			for _, name := range []string{o.Name, o.Table, o.Calls} {
				if schema, _, ok := strings.Cut(name, "."); ok && schema != "public" && !slices.Contains(schemas, schema) {
					schemas = append(schemas, schema)
				}
			}
		}
	}
	if schemas == nil {
		return "TEMPORARY on the database"
	}
	slices.Sort(schemas)
	return "TEMPORARY on the database, and USAGE on the schemas of the plugins (" + strings.Join(schemas, ", ") + ")"
}

// besides are the notes on the versions in force that st holds: what no person wrote, and the tables of core that new owners take the place of
// ([dec.Judge.Notes]), each list under a line of its own. A line of a list is indented.
func (c *config) besides(st *model.StoredRules) (out []string, err error) {
	unwritten, replaced, next, err := c.judge.Notes(st)
	list := func(head string, of []string) {
		if len(of) == 0 {
			return
		}
		out = append(out, fmt.Sprintf(head, len(of)))
		for _, l := range of {
			out = append(out, "  "+l)
		}
	}
	list(`in force and written by no person, as far as the rows say: %d. That is no fault, for a start or a program may put a rule there. Whoever owns the rules may look through them (docs/operating.md, "What no person wrote"):`, unwritten)
	who := "a new set of owners in Z0_OWNER puts"
	if next {
		who = "the next start declares owners that are new here, and puts"
	}
	list(who+" the tables that come with this program in the place of these: %d (docs/operating.md, \"What no person wrote\"):", replaced)
	return out, err
}

// look is what this program does not fit of the database, a line for each: the tables and the flows that will be in force after its first start, the versions
// that runs still follow, and the handlers' Needs; a note of the tables themselves ([config.tables]), and the notes beside it ([config.besides]). It reads the rules in one transaction and writes nothing:
// no store is opened, so no plugin is bound or started, no owner resolved and nothing delivered.
func (c *config) look(ctx context.Context, schemas []Interface, getenv func(string) string) (found []string, note string, beside []string, isNew bool, err error) {
	defer func() { // the judge on a table that nobody foresaw: the type only, never a value of the application
		if p := recover(); p != nil {
			found, note, beside, isNew, err = nil, "", nil, false, fmt.Errorf("a table panicked the judge (%T)", p)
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
		return nil, "", nil, false, err
	}
	rs = c.judged(c.folded(rs))
	ers, err := model.EnableOutbox(rs, c.outboxHandlers())
	if err != nil {
		return nil, "", nil, false, err
	}
	owners, err := ownerSet(getenv, *c)
	if err != nil {
		return nil, "", nil, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	pool, closePool, err := openPool(ctx, getenv, *c)
	if err != nil {
		return nil, "", nil, false, withoutAddress(err)
	}
	defer closePool()
	ctl, end, err := databasePair(ctx, pool, getenv, *c)
	if err != nil {
		if _, ok := errors.AsType[*pgconn.ConnectError](err); ok {
			return nil, "", nil, false, withoutAddress(err)
		}
		msg, protected := strings.CutPrefix(err.Error(), "protected database: ")
		var mode []string
		if protected {
			mode = []string{"protected database"}
		}
		for line := range strings.SplitSeq("database configuration: "+msg, "\n") {
			if strings.HasPrefix(line, "extra read right: ") || strings.HasPrefix(line, "ADMIN only: ") {
				mode = append(mode, line)
			} else {
				found = append(found, line)
			}
		}
		return found, "", mode, false, nil
	}
	defer end()
	mode := singleLogin
	var bound map[string]string
	if ctl != nil {
		mode = "protected database"
		bound, err = postgres.PlatformFlows(ctx, pool)
		if err != nil {
			return nil, "", nil, false, withoutAddress(err)
		}
	}
	st, extra, notes, err := c.checkStorage(ctx, pool, rs, ctl != nil)
	if err != nil || st.New {
		return extra, "", append([]string{mode}, notes...), st.New && err == nil, withoutAddress(err)
	}
	if ctl != nil {
		st.Flows = c.judge.BoundFlows(bound)
		extra = append(extra, closedListFaults(&st)...)
	}
	warn, err := schemaEnv(getenv)
	if err != nil {
		return nil, "", nil, false, err
	}
	ctx = model.WithRequestID(model.WithAt(ctx), model.NewID())
	tx, shut, found, err := c.judge.Foresee(ctx, &st, owners)
	if err != nil {
		return nil, "", nil, false, err
	}
	ops := fl.NewOps(rs)
	stored := ops.WithTables(tx)
	for _, v := range st.FlowVersions {
		what := fmt.Sprintf("the flow %q, version %s", v.Flow, v.ID)
		if v.InForce {
			what += " in force"
		}
		validator := stored
		if v.ID == "" {
			validator = ops
			what = fmt.Sprintf("the flow %q of the platform, with which the start is refused", v.Flow)
		}
		if v.Runs > 0 {
			what += fmt.Sprintf(" (unfinished runs: %d)", v.Runs)
		}
		for _, f := range validator.Unfit(v.Definition, v.Saved) {
			found = append(found, what+": "+f)
		}
	}
	a := &App{peers: peersOf(ers), marks: map[string]*handlerMark{}} // the app of the questions alone, as init's
	for _, m := range c.marks {
		a.marks[m.Name] = m
	}
	missing, _, warnings, err := a.unmet(a.carry(ctx), *c, nil, tx, shut, func(string) bool { return true }, false)
	for _, m := range missing {
		line := m.Error() + "; the start is refused"
		found = append(found, line)
	}
	if err != nil {
		return nil, "", nil, false, err
	}
	if beside, err = c.besides(&st); err != nil {
		return nil, "", nil, false, err
	}
	beside = append(append(notes, warnings...), beside...)
	return append(found, extra...), c.tables(ctx, pool, rs, warn), append([]string{mode}, beside...), false, nil // the tables last, so that no trouble with the tables is in the way of the rules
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

// Law: Duties.closed_lists
func closedListFaults(st *model.StoredRules) (extra []string) {
	for _, d := range st.Decisions {
		if v := st.Versions[fmt.Sprint(d["active_version_id"])]; v != nil {
			raw, _ := json.Marshal(v["table"])
			if e := dec.ClosedLists(fmt.Sprint(d["resource"]), raw); e != nil {
				extra = append(extra, fmt.Sprintf("rule %v: %v", d["name"], e))
			}
		}
	}
	return extra
}

func (c *config) checkStorage(ctx context.Context, pool *pgxpool.Pool, rs []model.Resource, protected bool) (st model.StoredRules, faults, notes []string, err error) {
	var tables, business []string
	for _, r := range rs {
		tables = append(tables, r.Plural)
		if !r.Unstored && !duties.Closed(r.Plural) {
			business = append(business, r.Plural)
		}
	}
	if protected {
		faults, notes, err = duties.Business(ctx, pool, business)
		if err != nil {
			return
		}
	}
	st, err = postgres.ReadRules(ctx, pool, tables)
	if err != nil || st.New {
		return
	}
	trail, e := c.checkTrail(pool)
	if e != nil {
		faults = append(faults, "audit: "+e.Error())
	}
	notes = append(notes, trail...)
	return
}
