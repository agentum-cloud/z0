// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
)

// existingResources is a root (firm), the users and the seats that say who may enter a firm, and two resources the app partitions by the
// firm: a bill (its number is unique) and its lines. With partitioned false the app does not say so yet, so the tables are the plain ones
// of the app before.
func existingResources(partitioned bool) []model.Resource {
	rs := []model.Resource{
		{Name: "firm", Plural: "firms", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 100}}},
		{Name: "user", Plural: "users", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 100}}},
		{Name: "seat", Plural: "seats", Fields: []model.Field{
			{Name: "user_id", Type: model.Ref, Target: "user"}, {Name: "firm_id", Type: model.Ref, Target: "firm"},
		}},
		{Name: "bill", Plural: "bills", Fields: []model.Field{{Name: "number", Type: model.String, MaxLength: 100}}, Uniques: []model.Unique{{Names: []string{"number"}}}},
		{Name: "line", Plural: "lines", Fields: []model.Field{{Name: "bill_id", Type: model.Ref, Target: "bill", Filter: true}}},
	}
	if !partitioned {
		return model.Link(rs)
	}
	return model.AddPartitionEdges(model.Link(rs), &model.Entitlement{Resource: "seat", User: "user", Root: "firm"})
}

// statements are the statements of a migration file, without the comments.
func statements(text string) []string {
	var out []string
	for _, stmt := range strings.Split(text, ";\n") {
		var lines []string
		for _, l := range strings.Split(stmt, "\n") {
			if !strings.HasPrefix(l, "--") {
				lines = append(lines, l)
			}
		}
		if s := strings.TrimSpace(strings.Join(lines, "\n")); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// applyEach runs the statements of a migration file one by one, as a tool does for a file that says it runs outside a transaction
// (CONCURRENTLY is refused inside one), and stops at the first that fails.
func applyEach(db *sql.DB, text string) error {
	for _, s := range statements(text) {
		if _, err := db.ExecContext(context.Background(), s); err != nil {
			return fmt.Errorf("%w\n%s", err, s)
		}
	}
	return nil
}

// runStmts runs the statements one at a time, each in a transaction of its own (CONCURRENTLY outside one), and for each reads the
// locks it held on the tables before its commit ("table:Mode"). It stops at the first that fails and returns its index.
func runStmts(db *sql.DB, stmts []string) (locks map[string][]string, failed int, err error) {
	ctx := context.Background()
	locks = map[string][]string{}
	for i, s := range stmts {
		if strings.Contains(s, " CONCURRENTLY ") {
			if _, err := db.ExecContext(ctx, s); err != nil {
				return locks, i, fmt.Errorf("%w\n%s", err, s)
			}
			continue
		}
		conn, err := db.Conn(ctx)
		if err != nil {
			return locks, i, err
		}
		held, err := func() ([]string, error) {
			defer func() { _ = conn.Close() }()
			tx, err := conn.BeginTx(ctx, nil)
			if err != nil {
				return nil, err
			}
			if _, err := tx.ExecContext(ctx, s); err != nil {
				_ = tx.Rollback()
				return nil, fmt.Errorf("%w\n%s", err, s)
			}
			rows, err := tx.QueryContext(ctx, `SELECT c.relname || ':' || l.mode FROM pg_locks l JOIN pg_class c ON c.oid = l.relation
				WHERE l.pid = pg_backend_pid() AND c.relkind IN ('r', 'p') AND c.relnamespace = 'public'::regnamespace ORDER BY 1`)
			if err != nil {
				_ = tx.Rollback()
				return nil, err
			}
			var held []string
			for rows.Next() {
				var h string
				if err := rows.Scan(&h); err != nil {
					_ = rows.Close()
					_ = tx.Rollback()
					return nil, err
				}
				held = append(held, h)
			}
			_ = rows.Close()
			return held, tx.Commit()
		}()
		if err != nil {
			return locks, i, err
		}
		locks[s] = held
	}
	return locks, len(stmts), nil
}

// lockRule reports what is wrong with the locks a statement held. A statement that only changes the catalog (add a column, add, drop or
// rename a constraint without a scan) may take ACCESS EXCLUSIVE for an instant; a statement that scans (VALIDATE) may take nothing that
// blocks a read or a write; every other statement (a SET NOT NULL scans under ACCESS EXCLUSIVE) takes no ACCESS EXCLUSIVE at all.
func lockRule(stmt string, held []string) string {
	_, rest, _ := strings.Cut(stmt, `" `) // ALTER TABLE "t" <rest>
	for _, h := range held {
		_, mode, _ := strings.Cut(h, ":")
		switch {
		case strings.HasPrefix(rest, "VALIDATE"):
			if mode != "ShareUpdateExclusiveLock" && mode != "RowShareLock" && mode != "AccessShareLock" {
				return fmt.Sprintf("a statement that scans holds %s", h)
			}
		case strings.HasPrefix(rest, "ADD CONSTRAINT") && !strings.Contains(rest, "NOT VALID"):
			return "a constraint is added validated: it scans under " + mode
		case strings.HasPrefix(rest, "ADD COLUMN"), strings.HasPrefix(rest, "ADD CONSTRAINT"), strings.HasPrefix(rest, "DROP CONSTRAINT"), strings.HasPrefix(rest, "RENAME CONSTRAINT"):
		case mode == "AccessExclusiveLock":
			return fmt.Sprintf("a statement that may scan holds %s", h)
		}
	}
	return ""
}

func checkLocks(t *testing.T, locks map[string][]string) {
	t.Helper()
	for s, held := range locks {
		if msg := lockRule(s, held); msg != "" {
			t.Errorf("%s:\n%s", msg, s)
		}
	}
}

func applyFiles(t *testing.T, db *sql.DB, dir string) {
	t.Helper()
	for _, f := range sqlFiles(t, dir) {
		b, _ := os.ReadFile(f)
		if err := applyEach(db, string(b)); err != nil {
			t.Fatalf("%s: %v", filepath.Base(f), err)
		}
	}
}

// tryInsert inserts a row that sets the columns in set (SQL literals) and gives every other column the database needs a plain value.
func tryInsert(t *testing.T, db *sql.DB, table string, set map[string]string) error {
	t.Helper()
	rows, err := db.Query(`SELECT column_name, data_type FROM information_schema.columns WHERE table_name = $1 AND is_nullable = 'NO' AND column_default IS NULL ORDER BY ordinal_position`, table)
	if err != nil {
		t.Fatal(err)
	}
	var names, vals []string
	for rows.Next() {
		var name, typ string
		if err := rows.Scan(&name, &typ); err != nil {
			t.Fatal(err)
		}
		v, ok := set[name]
		if !ok {
			switch typ {
			case "uuid":
				v = "gen_random_uuid()"
			case "timestamp with time zone":
				v = "now()"
			case "bigint", "integer":
				v = "1"
			case "boolean":
				v = "false"
			case "jsonb":
				v = "'{}'"
			default:
				v = "'x'"
			}
		}
		names, vals = append(names, `"`+name+`"`), append(vals, v)
	}
	_ = rows.Close()
	for name, v := range set { // a column that may be NULL
		if !strings.Contains(strings.Join(names, ","), `"`+name+`"`) {
			names, vals = append(names, `"`+name+`"`), append(vals, v)
		}
	}
	_, err = db.Exec(`INSERT INTO "` + table + `" (` + strings.Join(names, ", ") + `) VALUES (` + strings.Join(vals, ", ") + `)`)
	return err
}

func insertRow(t *testing.T, db *sql.DB, table string, set map[string]string) {
	t.Helper()
	if err := tryInsert(t, db, table, set); err != nil {
		t.Fatalf("insert into %s: %v", table, err)
	}
}

// catalog is what PostgreSQL holds of the tables of "public": columns with their NOT NULL, constraints with their definition and whether
// they are validated, indexes with their definition. Two databases with the same text are the same schema.
func catalog(t *testing.T, db *sql.DB) string {
	t.Helper()
	rows, err := db.Query(`SELECT 'column ' || c.relname || '.' || a.attname || ' ' || format_type(a.atttypid, a.atttypmod) || ' notnull=' || a.attnotnull
			FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid
			WHERE c.relnamespace = 'public'::regnamespace AND c.relkind IN ('r', 'p') AND a.attnum > 0 AND NOT a.attisdropped
		UNION ALL SELECT 'constraint ' || c.relname || ' ' || o.conname || ' ' || o.contype::text || ' ' || pg_get_constraintdef(o.oid) || ' validated=' || o.convalidated
			FROM pg_constraint o JOIN pg_class c ON c.oid = o.conrelid WHERE o.connamespace = 'public'::regnamespace
		UNION ALL SELECT 'index ' || tablename || ' ' || indexname || ' ' || indexdef FROM pg_indexes WHERE schemaname = 'public'
		ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var b strings.Builder
	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			t.Fatal(err)
		}
		b.WriteString(l + "\n")
	}
	return b.String()
}

// sameAsFresh says the database holds the schema of an app that was partitioned from the first day.
func sameAsFresh(t *testing.T, live *sql.DB, keyed []model.Resource) {
	t.Helper()
	fresh, _ := scratch(t)
	ddl, err := migrate.DDL(keyed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	if got, want := catalog(t, live), catalog(t, fresh); got != want {
		gl, wl := strings.Split(got, "\n"), strings.Split(want, "\n")
		var diff []string
		for _, l := range gl {
			if !strings.Contains(want, l+"\n") {
				diff = append(diff, "migrated only: "+l)
			}
		}
		for _, l := range wl {
			if !strings.Contains(got, l+"\n") {
				diff = append(diff, "fresh only:    "+l)
			}
		}
		t.Errorf("the migrated schema is not the fresh one:\n%s", strings.Join(diff, "\n"))
	}
}

func valid(t *testing.T, db *sql.DB, table string) map[string]bool {
	t.Helper()
	rows, err := db.Query(`SELECT conname, convalidated FROM pg_constraint WHERE contype = 'f' AND conrelid = $1::regclass`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var n string
		var v bool
		if err := rows.Scan(&n, &v); err != nil {
			t.Fatal(err)
		}
		out[n] = v
	}
	return out
}

const (
	firmID = "'00000000-0000-4000-8000-000000000001'"
	billID = "'00000000-0000-4000-8000-000000000002'"
)

// rowsOfAnApp is an app of plain tables that hold a firm, a bill and a line, and has just applied the expand file that turns partitioning
// on. cfg holds the files so far; the next Diff writes the contract.
type rowsOfAnApp struct {
	cfg          migrate.Config
	live         *sql.DB
	keyed        []model.Resource
	expand       string
	expandLocks  map[string][]string
	contractText string
}

func existingApp(t *testing.T) *rowsOfAnApp {
	t.Helper()
	ctx := context.Background()
	plain, keyed := existingResources(false), existingResources(true)
	_, devURL := scratch(t)
	a := &rowsOfAnApp{cfg: migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}, keyed: keyed}
	if _, err := migrate.Diff(ctx, a.cfg, plain, "a_plain"); err != nil {
		t.Fatal(err)
	}
	a.live, _ = scratch(t)
	applyFiles(t, a.live, a.cfg.Dir)
	insertRow(t, a.live, "firms", map[string]string{"id": firmID})
	insertRow(t, a.live, "bills", map[string]string{"id": billID, "number": "'N1'"})
	insertRow(t, a.live, "lines", map[string]string{"bill_id": billID})

	file, err := migrate.Diff(ctx, a.cfg, keyed, "b_expand")
	if err != nil || file == "" {
		t.Fatalf("%q, %v", file, err)
	}
	b, _ := os.ReadFile(filepath.Join(a.cfg.Dir, file))
	a.expand = string(b)
	t.Logf("the expand file:\n%s", a.expand)
	var failed int
	a.expandLocks, failed, err = runStmts(a.live, statements(a.expand))
	if err != nil {
		t.Fatalf("the expand file does not run over rows (statement %d): %v", failed, err)
	}
	return a
}

// contract writes the file of the next diff.
func (a *rowsOfAnApp) contract(t *testing.T) {
	t.Helper()
	file, err := migrate.Diff(context.Background(), a.cfg, a.keyed, "c_contract")
	if err != nil || file == "" {
		t.Fatalf("%q, %v", file, err)
	}
	b, _ := os.ReadFile(filepath.Join(a.cfg.Dir, file))
	a.contractText = string(b)
	t.Logf("the contract file:\n%s", a.contractText)
}

// An app that holds rows turns partitioning on. The partition column is declared required, but the rows that exist have no value for
// it, and the diff runs on a scratch database, so it cannot see them: the first file adds the column NULLABLE, before the keys and
// indexes that name it (a unique index on a column that is not there yet failed the file), and the next diff writes the contract.
func TestTurningPartitioningOnOverRowsAddsTheColumnNullableFirst(t *testing.T) {
	a := existingApp(t)
	text := a.expand
	col := strings.Index(text, `ADD COLUMN "firm_id" uuid NULL`)
	key := strings.Index(text, `CREATE UNIQUE INDEX CONCURRENTLY "bills_firm_id_id_key"`)
	if col < 0 || key < 0 || col > key || strings.Contains(text, `"firm_id" uuid NOT NULL`) {
		t.Errorf("the column must be added nullable before the key unique that names it (column at %d, key at %d):\n%s", col, key, text)
	}
	checkLocks(t, a.expandLocks)

	blocksOnNulls(t, a) // the app does not start while the column of the old rows holds NULL
	if err := migrate.Check(context.Background(), a.cfg, a.keyed); err == nil {
		t.Error("the migrations reach the declarations before the contract is written")
	}
}

// blocksOnNulls says the start check stops on the partition column of the bills, which hold a NULL.
func blocksOnNulls(t *testing.T, a *rowsOfAnApp) {
	t.Helper()
	ds, err := migrate.Drift(context.Background(), a.live, a.keyed)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range ds {
		if d.Table == "bills" && d.Name == "firm_id" && d.Kind == migrate.ColumnNulls && d.Kind.Blocking() && strings.Contains(d.Text, "partition column") {
			return
		}
	}
	t.Errorf("the start check does not block on the NULL partition column of the old rows: %v", ds)
}

// The expand only adds. Until the contract the database keeps the old unique and the old reference, because the new ones skip every row
// whose partition column is NULL (a unique treats NULLs as distinct, a foreign key is MATCH SIMPLE): a duplicate number and a line that
// names no bill are still refused, for the binary that does not write the column yet.
func TestTheExpandKeepsTheOldUniqueAndTheOldReference(t *testing.T) {
	a := existingApp(t)
	for _, drop := range []string{"DROP INDEX", "DROP CONSTRAINT"} {
		if strings.Contains(a.expand, drop) {
			t.Errorf("the expand file has %s:\n%s", drop, a.expand)
		}
	}
	if err := tryInsert(t, a.live, "bills", map[string]string{"number": "'N1'"}); err == nil || !strings.Contains(err.Error(), "23505") {
		t.Errorf("a second bill numbered N1 in the window: %v, want a unique violation", err)
	}
	if err := tryInsert(t, a.live, "lines", map[string]string{"bill_id": "gen_random_uuid()"}); err == nil || !strings.Contains(err.Error(), "23503") {
		t.Errorf("a line that names no bill in the window: %v, want a foreign key violation", err)
	}
	if err := tryInsert(t, a.live, "bills", map[string]string{"number": "'N2'"}); err != nil { // the binary of before: it does not write the column
		t.Errorf("a bill with no partition column in the window: %v", err)
	}
	// the new keys are NOT VALID until the contract: added with no scan, bound to the rows written from now on
	for table, want := range map[string]map[string]bool{
		"lines": {"lines_bill_id_fkey": true, "lines_bill_id_fkey_new": false, "lines_firm_id_fkey": false},
		"bills": {"bills_firm_id_fkey": false},
	} {
		got := valid(t, a.live, table)
		for name, v := range want {
			if have, ok := got[name]; !ok || have != v {
				t.Errorf("%s: key %s validated=%v (present %v), want %v", table, name, have, ok, v)
			}
		}
	}
}

// The contract is a file of its own, outside a transaction, with short locks: the NOT NULL is added NOT VALID and validated (no scan under
// ACCESS EXCLUSIVE), the keys are validated, and only then the old keys and uniques are dropped. PostgreSQL refuses the validation while a
// row has no value, and the file goes on from that statement once the rows are filled.
func TestTheContractValidatesBeforeItDropsAndNeverScansUnderAnExclusiveLock(t *testing.T) {
	a := existingApp(t)
	a.contract(t)
	text := a.contractText
	at := func(s string) int { return strings.Index(text, s) }
	order := []string{
		`ADD CONSTRAINT "bills_firm_id_not_null" NOT NULL "firm_id" NOT VALID`,
		`VALIDATE CONSTRAINT "bills_firm_id_not_null"`,
		`VALIDATE CONSTRAINT "lines_bill_id_fkey_new"`,
		`DROP CONSTRAINT "lines_bill_id_fkey"`,
		`RENAME CONSTRAINT "lines_bill_id_fkey_new" TO "lines_bill_id_fkey"`,
		`DROP INDEX CONCURRENTLY "bills_number_key"`,
	}
	for i, s := range order {
		if at(s) < 0 || i > 0 && at(s) < at(order[i-1]) {
			t.Errorf("the contract lacks %s, or has it before %s:\n%s", s, order[max(i-1, 0)], text)
		}
	}
	if strings.Contains(text, "SET NOT NULL") || !strings.Contains(text, "-- atlas:txmode none") {
		t.Errorf("the contract scans under ACCESS EXCLUSIVE (SET NOT NULL) or runs inside a transaction:\n%s", text)
	}

	stmts := statements(text)
	locks, failed, err := runStmts(a.live, stmts)
	if err == nil || !strings.Contains(err.Error(), "null") || !strings.Contains(stmts[failed], "VALIDATE") {
		t.Fatalf("the contract was applied over NULL rows (statement %d): %v", failed, err)
	}
	blocksOnNulls(t, a) // the NOT NULL that is not validated reads as required, and the rows still lack the value
	for _, table := range []string{"bills", "lines"} {
		if _, err := a.live.Exec(`UPDATE "` + table + `" SET firm_id = ` + firmID); err != nil {
			t.Fatal(err)
		}
	}
	// filled, the contract not finished: the column is nullable where it is declared required, a warning that does not stop the start
	ds, err := migrate.Drift(context.Background(), a.live, a.keyed)
	if err != nil {
		t.Fatal(err)
	}
	var nullable bool
	for _, d := range ds {
		t.Logf("after the fill, before the end of the contract: %s %s %q: %s", d.Table, d.Name, d.Kind, d.Text)
		nullable = nullable || d.Table == "lines" && d.Name == "firm_id" && d.Kind == migrate.ColumnNullable // bills has its NOT NULL added (NOT VALID, enforced from now on) by the statements that ran
		if d.Kind.Blocking() {
			t.Errorf("after the fill the start is blocked: %v", d)
		}
	}
	if !nullable {
		t.Errorf("after the fill and before the contract the check says nothing of the column that is still nullable: %v", ds)
	}
	more, _, err := runStmts(a.live, stmts[failed:])
	if err != nil {
		t.Fatalf("the contract does not go on once the rows have a value: %v", err)
	}
	for s, h := range more {
		locks[s] = h
	}
	checkLocks(t, locks)

	ctx := context.Background()
	if err := migrate.Check(ctx, a.cfg, a.keyed); err != nil {
		t.Error(err)
	}
	for _, table := range []string{"bills", "lines"} {
		for name, v := range valid(t, a.live, table) {
			if !v {
				t.Errorf("%s: the key %s is not validated after the contract", table, name)
			}
		}
	}
	sameAsRealm(t, a.live, a.keyed)
	sameAsFresh(t, a.live, a.keyed)
	ds, err = migrate.Drift(ctx, a.live, a.keyed)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 0 {
		t.Errorf("the start check is not silent on a filled and migrated database: %v", ds)
	}
}

// The statements of the contract that scan hold no lock that blocks a read or a write, whatever the order they run in: here the rows are
// filled first, so every statement of the file runs and is measured.
func TestTheContractOverFilledRowsHoldsNoExclusiveLockWhileItScans(t *testing.T) {
	a := existingApp(t)
	for _, table := range []string{"bills", "lines"} {
		if _, err := a.live.Exec(`UPDATE "` + table + `" SET firm_id = ` + firmID); err != nil {
			t.Fatal(err)
		}
	}
	a.contract(t)
	locks, failed, err := runStmts(a.live, statements(a.contractText))
	if err != nil {
		t.Fatalf("statement %d: %v", failed, err)
	}
	var scans int
	for s := range locks {
		if strings.Contains(s, "VALIDATE") {
			scans++
		}
	}
	if scans < 3 {
		t.Errorf("the contract validates %d times, want the NOT NULL and the keys:\n%s", scans, a.contractText)
	}
	checkLocks(t, locks)
}

// With no rows the same files, applied in order, make the tables of the partitioned app.
func TestTurningPartitioningOnOverEmptyTablesRunsEveryFile(t *testing.T) {
	ctx := context.Background()
	plain, keyed := existingResources(false), existingResources(true)
	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}
	for _, step := range []struct {
		name string
		rs   []model.Resource
	}{{"a_plain", plain}, {"b_expand", keyed}, {"c_contract", keyed}} {
		if f, err := migrate.Diff(ctx, cfg, step.rs, step.name); err != nil || f == "" {
			t.Fatalf("%s: %q, %v", step.name, f, err)
		}
	}
	if f, err := migrate.Diff(ctx, cfg, keyed, "d_nothing"); err != nil || f != "" {
		t.Fatalf("a fourth diff finds more to do: %q, %v", f, err)
	}
	live, _ := scratch(t)
	applyFiles(t, live, cfg.Dir)
	sameAsRealm(t, live, keyed)
	sameAsFresh(t, live, keyed)
	ds, err := migrate.Drift(ctx, live, keyed)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range ds {
		if d.Kind.Blocking() {
			t.Errorf("the migrated database blocks the start: %v", d)
		}
	}
}
