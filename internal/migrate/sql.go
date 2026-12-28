// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"ariga.io/atlas/sql/migrate"
)

// Raw is the one SQL file of a plugin (z0.Plugin.SQL): its functions and triggers, which Atlas does not plan. Diff writes it into the next
// migration, after the tables, whenever the directory lacks its digest; Check fails then; the start compares the database with it (SQLDrift).
type Raw struct{ Name, Text string }

// Digest is the lowercase hex SHA-256 of the text: the mark a migration that holds it carries.
func (r Raw) Digest() string {
	d := sha256.Sum256([]byte(r.Text))
	return hex.EncodeToString(d[:])
}

// Mark is the comment that says a file holds the text of r, as Diff writes it: a first migration made of the DDL has it too, so the next Diff does not
// write the text again.
func (r Raw) Mark() string { return "-- Z0:sql " + r.Name + " " + r.Digest() }

// sqlMark is the comment Diff writes before the text of a plugin's file (Atlas's formatter writes a change's comment with its first letter
// upper case): the name of the plugin and the digest of the text.
var sqlMark = regexp.MustCompile(`(?m)^-- Z0:sql ([a-z][a-z0-9_]*) ([0-9a-f]{64})$`)

// staleSQL is the changes that write again each file of raws whose digest the directory does not hold as the last mark of its plugin: the
// drops of what the text written last makes and the file no longer does (dropsOf), then the file.
func staleSQL(dir migrate.Dir, raws []Raw) ([]*migrate.Change, error) {
	files, err := dir.Files()
	if err != nil {
		return nil, err
	}
	last, text := map[string]string{}, map[string]string{}
	for _, f := range files { // in the order they run: the last mark of a plugin is what the database holds after them
		b := f.Bytes()
		ms := sqlMark.FindAllSubmatchIndex(b, -1)
		for i, m := range ms { // a plugin's text runs from its mark to the next mark or the end of the file: Diff writes the files last
			end := len(b)
			if i+1 < len(ms) {
				end = ms[i+1][0]
			}
			name := string(b[m[2]:m[3]])
			last[name], text[name] = string(b[m[4]:m[5]]), string(b[m[1]:end])
		}
	}
	// what any plugin's current text makes is kept: an object that moves from one plugin's file to another's in one release is made by the
	// other's text, which may be written before this one's drops. A current text that does not parse keeps everything.
	keep, parsed := map[SQLObject]bool{}, true
	for _, r := range raws {
		now, err := ParseSQL(r.Text)
		parsed = parsed && err == nil
		for _, o := range now {
			keep[SQLObject{Trigger: o.Trigger, Name: o.Name, Table: o.Table}] = true
		}
	}
	var out []*migrate.Change
	for _, r := range raws {
		if last[r.Name] != r.Digest() {
			if parsed {
				out = append(out, dropsOf(r.Name, text[r.Name], keep)...)
			}
			out = append(out, sqlChange(r))
		}
	}
	return out, nil
}

// dropsOf drops each trigger and function the plugin's old text made and no current text keeps, the triggers first (a function cannot go
// before the trigger that calls it): CREATE OR REPLACE leaves them in the database, where an old rule still runs. An old text that does not
// parse (a rule ParseSQL gained since it was written) drops nothing, as before.
func dropsOf(plugin, old string, keep map[SQLObject]bool) []*migrate.Change {
	was, err := ParseSQL(old)
	if err != nil {
		return nil
	}
	var trigs, funcs []*migrate.Change
	for _, o := range was {
		switch {
		case keep[SQLObject{Trigger: o.Trigger, Name: o.Name, Table: o.Table}]:
		case o.Trigger: // the names are as ParseSQL read them: letters, digits, _ and one dot, never a quote
			trigs = append(trigs, &migrate.Change{Cmd: "DROP TRIGGER IF EXISTS " + o.Name + " ON " + o.Table, Comment: "drop the trigger " + o.Name + " on " + o.Table + ": the file of " + plugin + " no longer makes it"})
		default:
			funcs = append(funcs, &migrate.Change{Cmd: "DROP FUNCTION IF EXISTS " + o.Name, Comment: "drop the function " + o.Name + ": the file of " + plugin + " no longer makes it"})
		}
	}
	return append(trigs, funcs...)
}

// sqlChange is the change that writes r: its text, after its mark.
func sqlChange(r Raw) *migrate.Change {
	return &migrate.Change{Cmd: strings.TrimSuffix(strings.TrimSpace(r.Text), ";"), Comment: strings.TrimPrefix(r.Mark(), "-- ")}
}

// SQLObject is a function or a trigger a plugin's file makes. A function is named as written (schema.name or name) and has the text of its
// body; a trigger has its name, its table and the function it calls. Probe is the statement that makes it, with its name (and a trigger's table)
// swapped for a scratch one: PostgreSQL prints the scratch object and the real one in the same words, so the two are compared as it prints them.
type SQLObject struct {
	Trigger     bool
	Name, Table string
	Body, Calls string
	Probe       string
}

const (
	probeFunc  = "drift_probe_f" // the scratch objects live in the session's temporary schema (pg_temp), gone with the transaction
	probeTrig  = "drift_probe"
	probeTable = "drift_probe_t"
)

var (
	createFunc  = regexp.MustCompile(`(?is)\bcreate\s+(?:or\s+replace\s+)?function\s+([a-z_][a-z0-9_]*(?:\.[a-z_][a-z0-9_]*)?)\s*\(`)
	createTrig  = regexp.MustCompile(`(?is)\bcreate\s+(?:or\s+replace\s+)?(?:constraint\s+)?trigger\s+([a-z_][a-z0-9_]*)\s.*?\bon\s+([a-z_][a-z0-9_]*(?:\.[a-z_][a-z0-9_]*)?)\s.*?\bexecute\s+(?:function|procedure)\s+([a-z_][a-z0-9_]*(?:\.[a-z_][a-z0-9_]*)?)\s*\(`)
	bodyStart   = regexp.MustCompile(`(?is)\bas\s+(\$[a-z_]*\$)`)
	lineComment = regexp.MustCompile(`--[^\n]*`)
)

// stmtEnd is where the statement that reaches from masked[at] ends: its next ";" (the end of the text for none).
func stmtEnd(masked string, at int) int {
	if i := strings.Index(masked[at:], ";"); i >= 0 {
		return at + i
	}
	return len(masked)
}

// ParseSQL reads the functions and the triggers text makes, in order. A function's body is the text between its dollar quotes (what
// PostgreSQL keeps as prosrc); a body that is not dollar-quoted, a function named twice (an overload), and a file that makes neither are refused.
func ParseSQL(text string) ([]SQLObject, error) {
	masked := lineComment.ReplaceAllStringFunc(text, func(s string) string { return strings.Repeat(" ", len(s)) }) // prose never reads as a statement
	var out []SQLObject
	seen := map[string]bool{}
	for pos := 0; ; {
		f, t := createFunc.FindStringSubmatchIndex(masked[pos:]), createTrig.FindStringSubmatchIndex(masked[pos:])
		switch {
		case f == nil && t == nil:
			if len(out) == 0 {
				return nil, errors.New("the file makes no function and no trigger")
			}
			return out, nil
		case f != nil && (t == nil || f[0] < t[0]):
			name := strings.ToLower(masked[pos+f[2] : pos+f[3]])
			at := pos + f[1]
			b := bodyStart.FindStringSubmatchIndex(masked[at:])
			if b == nil {
				return nil, fmt.Errorf("the function %s has no body in dollar quotes ($$ ... $$)", name)
			}
			tag := masked[at+b[2] : at+b[3]]
			start := at + b[1]
			end := strings.Index(text[start:], tag)
			if end < 0 {
				return nil, fmt.Errorf("the body of the function %s does not end (%s)", name, tag)
			}
			if seen[name] {
				return nil, fmt.Errorf("the function %s is made twice: one name, one function (no overload)", name)
			}
			seen[name] = true
			after := start + end + len(tag)
			probe := text[pos+f[0]:pos+f[2]] + "pg_temp." + probeFunc + text[pos+f[3]:stmtEnd(masked, after)] // the attributes may follow the body
			out = append(out, SQLObject{Name: name, Body: text[start : start+end], Probe: probe})
			pos = after
		default:
			sub := func(i int) string { return strings.ToLower(masked[pos+t[2*i] : pos+t[2*i+1]]) }
			probe := text[pos+t[0]:pos+t[2]] + probeTrig + text[pos+t[3]:pos+t[4]] + "pg_temp." + probeTable + text[pos+t[5]:stmtEnd(masked, pos+t[1])]
			out = append(out, SQLObject{Trigger: true, Name: sub(1), Table: sub(2), Calls: sub(3), Probe: probe})
			pos += t[1]
		}
	}
}

// SQLDrift says how the database differs from the files of raws: a function missing, made twice, with another body or other attributes
// (volatility, security, settings, language, arguments, result), a trigger missing, enabled for no ordinary session, calling another function or
// defined otherwise (timing, events, columns, level, deferral, WHEN), and a trigger the files do not make that calls one of their functions
// (staleObjects). Each is blocking and cannot be waived: a rule the start does not find is a rule no write obeys.
func SQLDrift(ctx context.Context, db *sql.DB, raws []Raw) ([]Difference, error) {
	var out []Difference
	for _, r := range raws {
		objs, err := ParseSQL(r.Text)
		if err != nil {
			return nil, fmt.Errorf("the SQL of the plugin %s: %w", r.Name, err)
		}
		for _, o := range objs {
			d, err := objectDrift(ctx, db, r.Name, o)
			if u, ok := errors.AsType[*uncompared](err); ok {
				out = append(out, Difference{Table: o.Table, Name: o.Name, Kind: SQLDiffers, Text: u.text, Err: u.err})
				continue
			}
			if err != nil {
				return nil, err
			}
			if d != "" {
				out = append(out, Difference{Table: o.Table, Name: o.Name, Kind: SQLDiffers, Text: d})
			}
		}
		stale, err := staleObjects(ctx, db, r.Name, objs)
		if err != nil {
			return nil, err
		}
		for _, d := range stale {
			out = append(out, Difference{Name: d.name, Kind: SQLDiffers, Text: d.text})
		}
	}
	return out, nil
}

type staleObject struct{ name, text string }

// staleObjects is the triggers that call a function the plugin's file makes and that the file does not make on that table: a trigger of an
// older file that a database missed the drop of, or one added by hand, runs the plugin's rule where the file says it does not. A
// trigger that calls a function the file does not make is not looked at: a plugin whose file is cut for an app that lacks its optional part
// (contrib/identity without the provider) leaves that part's objects in a database made by the whole file, and they are not stale.
func staleObjects(ctx context.Context, db *sql.DB, plugin string, objs []SQLObject) ([]staleObject, error) {
	var qualified, bare, trigs, tables []string
	for _, o := range objs {
		switch {
		case o.Trigger:
			trigs, tables = append(trigs, o.Name), append(tables, o.Table)
		case strings.Contains(o.Name, "."):
			qualified = append(qualified, o.Name)
		default:
			bare = append(bare, o.Name)
		}
	}
	if len(trigs) == 0 && len(qualified)+len(bare) == 0 {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT t.tgname, t.tgrelid::regclass::text FROM pg_trigger t JOIN pg_proc p ON p.oid = t.tgfoid JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE NOT t.tgisinternal AND (n.nspname || '.' || p.proname = ANY($1::text[]) OR n.nspname = current_schema() AND p.proname = ANY($2::text[]))
		  AND NOT EXISTS (SELECT 1 FROM unnest($3::text[], $4::text[]) d(n, tb) WHERE d.n = t.tgname AND to_regclass(d.tb) = t.tgrelid)
		ORDER BY 2, 1`, qualified, bare, trigs, tables)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []staleObject
	for rows.Next() {
		var name, table string
		if err := rows.Scan(&name, &table); err != nil {
			return nil, err
		}
		out = append(out, staleObject{name, fmt.Sprintf("the trigger %s on %s calls a function of the plugin %s, but its file does not make that trigger (an older file's rule, or one added by hand: drop it)", name, table, plugin)})
	}
	return out, rows.Err()
}

// defs pulls a statement's own name out of a definition PostgreSQL printed, so a scratch object and the real one read the same.
var (
	funcName = regexp.MustCompile(`^CREATE OR REPLACE FUNCTION\s[^\s(]+\(`) // "\s" and no space after FUNCTION: this reads a definition, it is no statement the SQL fence should count
	trigName = regexp.MustCompile(`^CREATE (CONSTRAINT )?TRIGGER \S+ (.*?) ON \S+ `)
)

// uncompared is an object of a plugin's file that PostgreSQL would not make a scratch copy of, for err.
type uncompared struct {
	text string
	err  error
}

func (u *uncompared) Error() string { return u.text }

// objectDrift is what differs of o in the database, "" for nothing. The scratch copy it compares with lives in a transaction that is rolled back.
func objectDrift(ctx context.Context, db *sql.DB, plugin string, o SQLObject) (string, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	if o.Trigger {
		return triggerDrift(ctx, tx, plugin, o)
	}
	return functionDrift(ctx, tx, plugin, o)
}

func functionDrift(ctx context.Context, tx *sql.Tx, plugin string, o SQLObject) (string, error) {
	schema, name := splitName(o.Name)
	rows, err := tx.QueryContext(ctx, `SELECT p.prosrc, pg_get_functiondef(p.oid) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE p.prokind = 'f' AND p.proname = $1 AND n.nspname = coalesce(NULLIF($2, ''), current_schema())`, name, schema)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	var bodies, defs []string
	for rows.Next() {
		var b, d string
		if err := rows.Scan(&b, &d); err != nil {
			return "", err
		}
		bodies, defs = append(bodies, b), append(defs, d)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	switch {
	case len(bodies) == 0:
		return fmt.Sprintf("the function %s of the plugin %s is missing", o.Name, plugin), nil
	case len(bodies) > 1:
		return fmt.Sprintf("the function %s of the plugin %s is made %d times (an overload the plugin does not declare)", o.Name, plugin, len(bodies)), nil
	case bodies[0] != o.Body:
		return fmt.Sprintf("the function %s is not the one the plugin %s declares: its body differs", o.Name, plugin), nil
	}
	if _, err := tx.ExecContext(ctx, o.Probe); err != nil {
		return "", &uncompared{fmt.Sprintf("the function %s of the plugin %s cannot be compared with its file: %v", o.Name, plugin, err), err}
	}
	var want string
	if err := tx.QueryRowContext(ctx, `SELECT pg_get_functiondef(p.oid) FROM pg_proc p WHERE p.proname = $1 AND p.pronamespace = pg_my_temp_schema()`, probeFunc).Scan(&want); err != nil {
		return "", err
	}
	if funcName.ReplaceAllString(defs[0], "(") != funcName.ReplaceAllString(want, "(") {
		return fmt.Sprintf("the function %s is not the one the plugin %s declares: its volatility, security, settings, language, arguments or result differ", o.Name, plugin), nil
	}
	return "", nil
}

func triggerDrift(ctx context.Context, tx *sql.Tx, plugin string, o SQLObject) (string, error) {
	var enabled, calls, def string
	err := tx.QueryRowContext(ctx, `SELECT t.tgenabled::text, n.nspname || '.' || p.proname, pg_get_triggerdef(t.oid) FROM pg_trigger t JOIN pg_proc p ON p.oid = t.tgfoid
		JOIN pg_namespace n ON n.oid = p.pronamespace WHERE NOT t.tgisinternal AND t.tgname = $1 AND t.tgrelid = to_regclass($2)`, o.Name, o.Table).Scan(&enabled, &calls, &def)
	// a name with no schema is the function of that name the search path found when the trigger was made
	same := calls == o.Calls || !strings.Contains(o.Calls, ".") && strings.HasSuffix(calls, "."+o.Calls)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return fmt.Sprintf("the trigger %s on %s of the plugin %s is missing", o.Name, o.Table, plugin), nil
	case err != nil:
		return "", err
	case enabled != "O" && enabled != "A": // D is off, R fires for replicas only: neither runs in an ordinary session
		return fmt.Sprintf("the trigger %s on %s of the plugin %s is disabled", o.Name, o.Table, plugin), nil
	case !same:
		return fmt.Sprintf("the trigger %s on %s calls %s, not %s as the plugin %s declares", o.Name, o.Table, calls, o.Calls, plugin), nil
	}
	if _, err := tx.ExecContext(ctx, "CREATE TEMP TABLE "+probeTable+" (LIKE "+o.Table+") ON COMMIT DROP"); err != nil {
		return "", &uncompared{fmt.Sprintf("the trigger %s on %s of the plugin %s cannot be compared with its file: %v", o.Name, o.Table, plugin, err), err}
	}
	if _, err := tx.ExecContext(ctx, o.Probe); err != nil {
		return "", &uncompared{fmt.Sprintf("the trigger %s on %s of the plugin %s cannot be compared with its file: %v", o.Name, o.Table, plugin, err), err}
	}
	var want string
	if err := tx.QueryRowContext(ctx, `SELECT pg_get_triggerdef(t.oid) FROM pg_trigger t WHERE NOT t.tgisinternal AND t.tgrelid = to_regclass('pg_temp.' || $1)`, probeTable).Scan(&want); err != nil {
		return "", err
	}
	if trigName.ReplaceAllString(def, "CREATE ${1}TRIGGER $2 ON ") != trigName.ReplaceAllString(want, "CREATE ${1}TRIGGER $2 ON ") {
		return fmt.Sprintf("the trigger %s on %s is not the one the plugin %s declares: its timing, events, columns, level, deferral or WHEN differ", o.Name, o.Table, plugin), nil
	}
	return "", nil
}

// splitName is the schema ("" for none) and the name of a name as written.
func splitName(n string) (schema, name string) {
	if s, after, ok := strings.Cut(n, "."); ok {
		return s, after
	}
	return "", n
}
