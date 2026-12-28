// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package pgtest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// The pool of a test process: databases copied from a template once each and lent again and again. A DROP DATABASE forces a
// checkpoint, and one CREATE and one DROP per test made a loaded gate checkpoint a thousand times in minutes: statements queued behind
// them and tests failed on their timeouts. A database goes back to the pool when its test ends: renamed (so a connection the test left
// is ended and none can open again on the name it had), checked against the schema of a fresh copy, and reset by one TRUNCATE of
// every table and the COPY of the template's own rows.
var pool struct {
	sync.Mutex
	running bool
	free    map[string][]string // template -> the databases ready to lend
	held    map[string]bool     // every database of the pool, lent or free: Run drops them
}

// states holds the *state of each template the process lent a copy of.
var states sync.Map

// state is what a fresh copy of a template holds: the schema a lent database must still have when it comes back, its tables, and the
// rows and the sequence values its reset restores.
type state struct {
	once   sync.Once
	err    error
	schema string
	tables string // the TRUNCATE list
	seeds  []seed
	seqs   []sequence
}

type seed struct {
	table string
	rows  []byte // COPY text
}

type sequence struct {
	name   string
	value  int64
	called bool
}

// timeouts are set for the role on each database of the pool when it is made: an app started on it bounds its statements, as z0 asks
// at its start.
var timeouts = [...]string{"statement_timeout", "lock_timeout", "idle_in_transaction_session_timeout"}

// Run runs the tests of m and then drops the databases of the pool; a package whose tests call FromDDL has
// `func TestMain(m *testing.M) { os.Exit(pgtest.Run(m)) }`. Those of a killed process stay: drop the idle z0_test_ databases by hand.
func Run(m *testing.M) int {
	pool.Lock()
	pool.running = true
	pool.Unlock()
	code := m.Run()
	pool.Lock()
	names := slices.Collect(maps.Keys(pool.held))
	pool.running, pool.free, pool.held = false, nil, nil
	pool.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), Patience)
	defer cancel()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8) // drops sent together share their checkpoint
	for _, name := range names {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			dropDatabase(ctx, name)
		})
	}
	wg.Wait()
	return code
}

// FromDDL lends a database of the pool holding what the statements ddl, run in order on one connection, make, and takes it back when
// the test ends. The statements run once per distinct list, into a template (z0_test_tpl_ and a hash of ddl); each database of the pool
// is copied from it once, and its role gets statement_timeout, lock_timeout and idle_in_transaction_session_timeout 30s. A database given
// back is reset to the template's rows and sequence values. A test that changed the schema or the database (a table, a function, a
// trigger, a setting...) fails, and the database is dropped: such a test calls Own first. Run must wrap the tests of the package.
// Each of ddl may be a whole migration, one with CREATE INDEX CONCURRENTLY too: the index is then made without the word.
func FromDDL(t testing.TB, ddl ...string) string {
	t.Helper()
	if owned(t) {
		return fresh(t, ddl)
	}
	tpl := templateName(ddl)
	name, err := borrow(t, tpl, ddl)
	if err != nil {
		t.Fatal(err)
	}
	v, _ := states.LoadOrStore(tpl, new(state))
	st := v.(*state)
	t.Cleanup(func() { giveBack(t, tpl, name, st) })
	st.once.Do(func() { st.err = st.take(name) }) // the first database of the template has not been lent yet: it is the fresh copy
	if st.err != nil {
		t.Fatal(st.err)
	}
	u, err := urlOf(name)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// owners holds the names of the tests that called Own.
var owners sync.Map

// Own makes each database FromDDL gives the test t, and its subtests, a copy of the test's own, dropped when it ends, never one of the
// pool: for a test that changes the schema or the database itself (a migration, a trigger, an ALTER, a setting of the database).
func Own(t testing.TB) {
	t.Helper()
	owners.Store(t.Name(), true)
	t.Cleanup(func() { owners.Delete(t.Name()) })
}

// owned says whether t or a test it runs under called Own.
func owned(t testing.TB) bool {
	for name := t.Name(); ; {
		if _, ok := owners.Load(name); ok {
			return true
		}
		i := strings.LastIndexByte(name, '/')
		if i < 0 {
			return false
		}
		name = name[:i]
	}
}

// borrow takes a database of the template tpl from the pool, or makes one.
func borrow(t testing.TB, tpl string, ddl []string) (string, error) {
	t.Helper()
	pool.Lock()
	if !pool.running {
		pool.Unlock()
		t.Fatal("pgtest: FromDDL lends a database of the package's pool, which Run drops at the end: the package needs " +
			"`func TestMain(m *testing.M) { os.Exit(pgtest.Run(m)) }`")
	}
	if free := pool.free[tpl]; len(free) > 0 {
		name := free[len(free)-1]
		pool.free[tpl] = free[:len(free)-1]
		pool.Unlock()
		return name, nil
	}
	pool.Unlock()
	name, err := fromTemplate(t, ddl)
	if err != nil {
		return "", err
	}
	hold(name, "")
	ctx, cancel := context.WithTimeout(context.Background(), Patience)
	defer cancel()
	admin, err := pgx.Connect(ctx, DSN())
	if err != nil {
		return "", err
	}
	defer func() { _ = admin.Close(ctx) }()
	for _, s := range timeouts {
		if _, err := admin.Exec(ctx, "ALTER ROLE CURRENT_USER IN DATABASE "+name+" SET "+s+" = '30s'"); err != nil {
			return "", err
		}
	}
	return name, nil
}

// hold records that the pool holds the database name, in place of was when not "".
func hold(name, was string) {
	pool.Lock()
	defer pool.Unlock()
	if pool.held == nil {
		pool.held = map[string]bool{}
	}
	delete(pool.held, was)
	if name != "" {
		pool.held[name] = true
	}
}

// changed is a database whose schema is not the template's when its test ends.
type changed string

func (c changed) Error() string { return string(c) }

// giveBack ends every connection to the database name, renames it and resets it into the pool; a database that cannot be reset is
// dropped.
func giveBack(t testing.TB, tpl, name string, st *state) {
	ctx, cancel := context.WithTimeout(context.Background(), Patience)
	defer cancel()
	next := "z0_test_" + randomHex()
	err := rename(ctx, name, next)
	if err != nil {
		dropDatabase(ctx, name)
		hold("", name)
		t.Logf("pgtest: %s is dropped, not reused: %v", name, err)
		return
	}
	hold(next, name)
	if err = st.err; err == nil {
		err = st.reset(ctx, next)
	}
	if err != nil {
		dropDatabase(ctx, next)
		hold("", next)
		if c := changed(""); errors.As(err, &c) {
			t.Errorf("pgtest: the test changed its database, which FromDDL lends again: it calls pgtest.Own(t) first\n%s", c)
		} else {
			t.Logf("pgtest: %s is dropped, not reused: %v", name, err)
		}
		return
	}
	pool.Lock()
	defer pool.Unlock()
	if pool.running {
		if pool.free == nil {
			pool.free = map[string][]string{}
		}
		pool.free[tpl] = append(pool.free[tpl], next)
	}
}

// rename ends the connections to the database name and renames it next: a connection the test left (a pool not closed, a goroutine
// still running) is ended, and cannot open again on the old name. RENAME itself refuses while anyone is connected.
func rename(ctx context.Context, name, next string) error {
	admin, err := pgx.Connect(ctx, DSN())
	if err != nil {
		return err
	}
	defer func() { _ = admin.Close(ctx) }()
	for try := 0; ; try++ {
		_, _ = admin.Exec(ctx, "SELECT pg_terminate_backend(pid, 5000) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()", name)
		_, err = admin.Exec(ctx, "ALTER DATABASE "+name+" RENAME TO "+next)
		var pe *pgconn.PgError
		if err == nil || try == 2 || !errors.As(err, &pe) || pe.Code != "55006" { // object_in_use: a connection opened meanwhile
			return err
		}
	}
}

// userObjects is the condition on a namespace n of the objects a test's DDL makes: not the system's, not a session's temporary ones.
const userObjects = `n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname !~ '^pg_(toast|temp_)'`

// schemaSQL is the schema of the current database and what else a reset does not restore, one sorted line for each object: names and
// definitions. A function's line holds its whole definition (pg_get_functiondef: return type, arguments and defaults, COST, ROWS, PARALLEL,
// LEAKPROOF, SET...; an aggregate has none: its whole pg_aggregate row stands in), a sequence's its owning column, and an object of a
// kind a test's DDL seldom makes (a cast, an operator, a collation, a text search configuration and its mappings, a dictionary, a conversion, an
// operator class or family and its members, a foreign data wrapper or server, an access method) its whole catalog row, OIDs included: every
// copy of a template has the template's (CREATE DATABASE copies the files); a comment on the database is in the database line.
const schemaSQL = `WITH ns AS (SELECT n.* FROM pg_namespace n WHERE ` + userObjects + `),
rel AS (SELECT c.* FROM pg_class c JOIN ns ON ns.oid = c.relnamespace),
db AS (SELECT * FROM pg_database WHERE datname = current_database())
SELECT coalesce(string_agg(l, E'\n' ORDER BY l), '') FROM (
SELECT format('database %s %s %s %s %s', datconnlimit, datallowconn, datistemplate, datacl,
	(SELECT md5(description) FROM pg_shdescription WHERE objoid = db.oid AND classoid = 'pg_database'::regclass)) FROM db
UNION ALL SELECT format('cast %s', o) FROM pg_cast o WHERE oid >= 16384
UNION ALL SELECT format('operator %s', o) FROM pg_operator o WHERE oid >= 16384
UNION ALL SELECT format('collation %s', o) FROM pg_collation o WHERE oid >= 16384
UNION ALL SELECT format('text search configuration %s', o) FROM pg_ts_config o WHERE oid >= 16384
UNION ALL SELECT format('text search mapping %s', o) FROM pg_ts_config_map o WHERE mapcfg >= 16384
UNION ALL SELECT format('dictionary %s', o) FROM pg_ts_dict o WHERE oid >= 16384
UNION ALL SELECT format('conversion %s', o) FROM pg_conversion o WHERE oid >= 16384
UNION ALL SELECT format('operator class %s', o) FROM pg_opclass o WHERE oid >= 16384
UNION ALL SELECT format('operator family %s', o) FROM pg_opfamily o WHERE oid >= 16384
UNION ALL SELECT format('operator of a family %s', o) FROM pg_amop o WHERE oid >= 16384
UNION ALL SELECT format('function of a family %s', o) FROM pg_amproc o WHERE oid >= 16384
UNION ALL SELECT format('wrapper %s', o) FROM pg_foreign_data_wrapper o WHERE oid >= 16384
UNION ALL SELECT format('server %s', o) FROM pg_foreign_server o WHERE oid >= 16384
UNION ALL SELECT format('access method %s', o) FROM pg_am o WHERE oid >= 16384
UNION ALL SELECT format('aggregate %s %s', a.aggfnoid::regprocedure, a) FROM pg_aggregate a JOIN pg_proc p ON p.oid = a.aggfnoid JOIN ns ON ns.oid = p.pronamespace
UNION ALL SELECT format('setting %s %s', setrole, setconfig) FROM pg_db_role_setting, db WHERE setdatabase = db.oid
UNION ALL SELECT format('schema %s %s %s', nspname, nspowner::regrole, nspacl) FROM ns
UNION ALL SELECT format('relation %s %s %s%s %s%s%s %s %s', oid::regclass, relowner::regrole, relkind, relpersistence, relrowsecurity, relforcerowsecurity, relreplident,
	relacl, reloptions) FROM rel
UNION ALL SELECT format('column %s %s %s %s %s %s%s %s %s %s %s %s %s %s', a.attrelid::regclass, a.attname, format_type(a.atttypid, a.atttypmod), a.attnotnull,
	a.attisdropped, a.attidentity, a.attgenerated, pg_get_expr(d.adbin, d.adrelid), a.attcollation::regcollation, a.attstorage, a.attcompression, a.attstattarget,
	a.attacl, a.attoptions)
	FROM rel JOIN pg_attribute a ON a.attrelid = rel.oid LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum WHERE a.attnum > 0
UNION ALL SELECT format('inherits %s %s %s', i.inhrelid::regclass, i.inhparent::regclass, i.inhseqno) FROM pg_inherits i JOIN rel ON rel.oid = i.inhrelid
UNION ALL SELECT format('constraint %s %s %s', c.conrelid::regclass, c.conname, pg_get_constraintdef(c.oid)) FROM pg_constraint c JOIN ns ON ns.oid = c.connamespace
UNION ALL SELECT format('index %s %s', pg_get_indexdef(x.indexrelid), x.indisclustered) FROM pg_index x JOIN rel ON rel.oid = x.indexrelid
UNION ALL SELECT format('trigger %s %s', pg_get_triggerdef(t.oid), t.tgenabled) FROM pg_trigger t JOIN rel ON rel.oid = t.tgrelid WHERE NOT t.tgisinternal
UNION ALL SELECT format('function %s %s %s %s %s %s%s%s%s %s',p.oid::regprocedure, p.prokind, p.proowner::regrole,
	md5(coalesce(CASE WHEN p.prokind <> 'a' THEN pg_get_functiondef(p.oid) END, '') || coalesce(p.prosrc, '') || coalesce(pg_get_function_sqlbody(p.oid), '')),
	p.proconfig, p.prosecdef, p.provolatile, p.proisstrict, p.proparallel, p.proacl) FROM pg_proc p JOIN ns ON ns.oid = p.pronamespace
UNION ALL SELECT format('view %s %s', oid::regclass, md5(pg_get_viewdef(oid))) FROM rel WHERE relkind IN ('v', 'm')
UNION ALL SELECT format('type %s %s %s %s', t.oid::regtype, t.typtype, t.typnotnull, t.typdefault) FROM pg_type t JOIN ns ON ns.oid = t.typnamespace
UNION ALL SELECT format('enum %s %s %s', enumtypid::regtype, enumlabel, enumsortorder) FROM pg_enum
UNION ALL SELECT format('policy %s %s %s %s %s %s %s', polrelid::regclass, polname, polcmd, polpermissive, polroles::regrole[], pg_get_expr(polqual, polrelid),
	pg_get_expr(polwithcheck, polrelid)) FROM pg_policy
UNION ALL SELECT format('default privileges %s %s %s %s', defaclrole::regrole, defaclnamespace::regnamespace, defaclobjtype, defaclacl) FROM pg_default_acl
UNION ALL SELECT format('rule %s %s %s %s', r.ev_class::regclass, r.rulename, r.ev_enabled, md5(pg_get_ruledef(r.oid))) FROM pg_rewrite r JOIN rel ON rel.oid = r.ev_class
	WHERE r.rulename <> '_RETURN'
UNION ALL SELECT format('sequence %s %s %s %s %s %s %s %s %s %s', s.seqrelid::regclass, s.seqtypid::regtype, s.seqstart, s.seqincrement, s.seqmax, s.seqmin,
	s.seqcycle, s.seqcache, d.refobjid::regclass, d.refobjsubid)
	FROM pg_sequence s JOIN rel ON rel.oid = s.seqrelid LEFT JOIN pg_depend d ON d.classid = 'pg_class'::regclass AND d.objid = s.seqrelid AND d.deptype = 'a'
UNION ALL SELECT format('extension %s %s', extname, extversion) FROM pg_extension
UNION ALL SELECT format('event trigger %s %s', evtname, evtenabled) FROM pg_event_trigger
UNION ALL SELECT format('publication %s', pubname) FROM pg_publication
UNION ALL SELECT format('statistics %s', stxname) FROM pg_statistic_ext
UNION ALL SELECT format('comment %s %s %s %s', classoid::regclass, objoid, objsubid, md5(description)) FROM pg_description WHERE objoid >= 16384
UNION ALL SELECT format('large objects %s', count(*)) FROM pg_largeobject_metadata
UNION ALL SELECT format('prepared transactions %s', count(*)) FROM pg_prepared_xacts, db WHERE database = db.datname
) f(l)`

// keptSQL names what a template holds that the reset cannot give back: a materialized view (the TRUNCATE leaves its rows, and a REFRESH
// would read the reset tables, not the template's moment), and a trigger enabled ALWAYS or REPLICA (it fires during the reset's COPY even
// under session_replication_role replica).
const keptSQL = `SELECT coalesce(string_agg(l, ', ' ORDER BY l), '') FROM (
SELECT format('the materialized view %s', c.oid::regclass) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind = 'm' AND ` + userObjects + `
UNION ALL SELECT format('the trigger %s on %s enabled %s', t.tgname, t.tgrelid::regclass, CASE t.tgenabled WHEN 'A' THEN 'ALWAYS' ELSE 'REPLICA' END)
	FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace WHERE t.tgenabled IN ('A', 'R') AND ` + userObjects + `
) f(l)`

// take reads the state of the fresh copy name.
func (s *state) take(name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), Patience)
	defer cancel()
	c, err := connect(ctx, name)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close(ctx) }()
	if err := c.QueryRow(ctx, schemaSQL).Scan(&s.schema); err != nil {
		return err
	}
	var kept string
	if err := c.QueryRow(ctx, keptSQL).Scan(&kept); err != nil {
		return err
	}
	if kept != "" {
		return fmt.Errorf("pgtest: the DDL makes %s, which a reset of the database FromDDL lends again cannot restore: the test calls pgtest.Own(t) first", kept)
	}
	var leaves []string
	err = c.QueryRow(ctx, `SELECT coalesce(string_agg(c.oid::regclass::text, ', '), ''), coalesce(array_agg(c.oid::regclass::text) FILTER (WHERE c.relkind = 'r'), '{}')
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind IN ('r', 'p') AND `+userObjects).Scan(&s.tables, &leaves)
	if err != nil {
		return err
	}
	for _, table := range leaves {
		var b bytes.Buffer
		if _, err := c.PgConn().CopyTo(ctx, &b, "COPY "+table+" TO STDOUT"); err != nil {
			return err
		}
		if b.Len() > 0 {
			s.seeds = append(s.seeds, seed{table, b.Bytes()})
		}
	}
	rows, _ := c.Query(ctx, `SELECT format('%I.%I', schemaname, sequencename), coalesce(last_value, start_value), last_value IS NOT NULL FROM pg_sequences`)
	s.seqs, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (q sequence, err error) {
		return q, r.Scan(&q.name, &q.value, &q.called)
	})
	return err
}

// reset checks that the database name holds the schema of the fresh copy, then gives it back the fresh copy's rows and sequence
// values: one TRUNCATE of every table, a COPY of each table the template filled, no trigger run (session_replication_role replica), the
// planner statistics of its relations deleted (an ANALYZE of the test would steer the plans of the next; a fresh copy has none), and the
// activity counters zeroed.
func (s *state) reset(ctx context.Context, name string) error {
	c, err := connect(ctx, name)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close(ctx) }()
	var schema string
	if err := c.QueryRow(ctx, schemaSQL).Scan(&schema); err != nil {
		return err
	}
	if schema != s.schema {
		return changed(difference(s.schema, schema))
	}
	tx, err := c.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SET LOCAL session_replication_role = replica"); err != nil {
		return err
	}
	if s.tables != "" {
		if _, err := tx.Exec(ctx, "TRUNCATE "+s.tables+" RESTART IDENTITY CASCADE"); err != nil {
			return err
		}
	}
	for _, d := range s.seeds {
		if _, err := c.PgConn().CopyFrom(ctx, bytes.NewReader(d.rows), "COPY "+d.table+" FROM STDIN"); err != nil {
			return err
		}
	}
	for _, q := range s.seqs {
		if _, err := tx.Exec(ctx, "SELECT setval($1::regclass, $2, $3)", q.name, q.value, q.called); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, statisticsSQL); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	_, err = c.Exec(ctx, "SELECT pg_stat_reset()")
	return err
}

// statisticsSQL deletes the planner statistics of the relations a test's DDL made (pg_stat_reset zeroes the activity counters only); the
// role is a superuser, as session_replication_role already asks.
const statisticsSQL = `DELETE FROM pg_statistic s USING pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE s.starelid = c.oid AND ` + userObjects + `;
DELETE FROM pg_statistic_ext_data d USING pg_statistic_ext e JOIN pg_namespace n ON n.oid = e.stxnamespace WHERE d.stxoid = e.oid AND ` + userObjects

// connect opens a connection to the database name.
func connect(ctx context.Context, name string) (*pgx.Conn, error) {
	u, err := urlOf(name)
	if err != nil {
		return nil, err
	}
	return pgx.Connect(ctx, u)
}

// difference lists the first lines one schema has and the other has not.
func difference(was, is string) string {
	in := func(s string) map[string]bool {
		m := map[string]bool{}
		for l := range strings.SplitSeq(s, "\n") {
			m[l] = true
		}
		return m
	}
	w, i := in(was), in(is)
	var out []string
	for l := range i {
		if !w[l] {
			out = append(out, "+ "+l)
		}
	}
	for l := range w {
		if !i[l] {
			out = append(out, "- "+l)
		}
	}
	slices.SortFunc(out, func(a, b string) int { // the columns of a new table last: its own line says more
		if ca, cb := strings.HasPrefix(a[2:], "column "), strings.HasPrefix(b[2:], "column "); ca != cb {
			if ca {
				return 1
			}
			return -1
		}
		return strings.Compare(a, b)
	})
	if len(out) > 8 {
		out = append(out[:8], fmt.Sprintf("... %d more", len(out)-8))
	}
	return strings.Join(out, "\n")
}
