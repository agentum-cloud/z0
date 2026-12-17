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

// sqlMark is the comment Diff writes before the text of a plugin's file (Atlas's formatter writes a change's comment with its first letter
// upper case): the name of the plugin and the digest of the text.
var sqlMark = regexp.MustCompile(`(?m)^-- Z0:sql ([a-z][a-z0-9_]*) ([0-9a-f]{64})$`)

// staleSQL is the files of raws whose digest the directory does not hold as the last mark of its plugin: each is written again.
func staleSQL(dir migrate.Dir, raws []Raw) ([]Raw, error) {
	files, err := dir.Files()
	if err != nil {
		return nil, err
	}
	last := map[string]string{}
	for _, f := range files { // in the order they run: the last mark of a plugin is what the database holds after them
		for _, m := range sqlMark.FindAllSubmatch(f.Bytes(), -1) {
			last[string(m[1])] = string(m[2])
		}
	}
	var out []Raw
	for _, r := range raws {
		if last[r.Name] != r.Digest() {
			out = append(out, r)
		}
	}
	return out, nil
}

// sqlChange is the change that writes r: its text, after its mark.
func sqlChange(r Raw) *migrate.Change {
	return &migrate.Change{Cmd: strings.TrimSuffix(strings.TrimSpace(r.Text), ";"), Comment: "Z0:sql " + r.Name + " " + r.Digest()}
}

// SQLObject is a function or a trigger a plugin's file makes. A function is named as written (schema.name or name) and has the text of its
// body; a trigger has its name, its table and the function it calls.
type SQLObject struct {
	Trigger     bool
	Name, Table string
	Body, Calls string
}

var (
	createFunc  = regexp.MustCompile(`(?is)\bcreate\s+(?:or\s+replace\s+)?function\s+([a-z_][a-z0-9_]*(?:\.[a-z_][a-z0-9_]*)?)\s*\(`)
	createTrig  = regexp.MustCompile(`(?is)\bcreate\s+(?:or\s+replace\s+)?(?:constraint\s+)?trigger\s+([a-z_][a-z0-9_]*)\s.*?\bon\s+([a-z_][a-z0-9_]*(?:\.[a-z_][a-z0-9_]*)?)\s.*?\bexecute\s+(?:function|procedure)\s+([a-z_][a-z0-9_]*(?:\.[a-z_][a-z0-9_]*)?)\s*\(`)
	bodyStart   = regexp.MustCompile(`(?is)\bas\s+(\$[a-z_]*\$)`)
	lineComment = regexp.MustCompile(`--[^\n]*`)
)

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
			out = append(out, SQLObject{Name: name, Body: text[start : start+end]})
			pos = start + end + len(tag)
		default:
			sub := func(i int) string { return strings.ToLower(masked[pos+t[2*i] : pos+t[2*i+1]]) }
			out = append(out, SQLObject{Trigger: true, Name: sub(1), Table: sub(2), Calls: sub(3)})
			pos += t[1]
		}
	}
}

// SQLDrift says how the database differs from the files of raws: a function missing, made twice or with another body (pg_proc.prosrc), and a
// trigger missing, disabled or calling another function. Each is blocking and cannot be waived: a rule the start does not find is a rule
// no write obeys.
func SQLDrift(ctx context.Context, db *sql.DB, raws []Raw) ([]Difference, error) {
	var out []Difference
	for _, r := range raws {
		objs, err := ParseSQL(r.Text)
		if err != nil {
			return nil, fmt.Errorf("the SQL of the plugin %s: %w", r.Name, err)
		}
		for _, o := range objs {
			d, err := objectDrift(ctx, db, r.Name, o)
			if err != nil {
				return nil, err
			}
			if d != "" {
				out = append(out, Difference{Table: o.Table, Name: o.Name, Kind: SQLMissing, Text: d})
			}
		}
	}
	return out, nil
}

// objectDrift is what differs of o in the database, "" for nothing.
func objectDrift(ctx context.Context, db *sql.DB, plugin string, o SQLObject) (string, error) {
	schema, name := splitName(o.Name)
	if !o.Trigger {
		rows, err := db.QueryContext(ctx, `SELECT p.prosrc FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
			WHERE p.proname = $1 AND n.nspname = coalesce(NULLIF($2, ''), current_schema())`, name, schema)
		if err != nil {
			return "", err
		}
		defer func() { _ = rows.Close() }()
		var bodies []string
		for rows.Next() {
			var b string
			if err := rows.Scan(&b); err != nil {
				return "", err
			}
			bodies = append(bodies, b)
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
		return "", nil
	}
	var enabled, calls string
	err := db.QueryRowContext(ctx, `SELECT t.tgenabled::text, n.nspname || '.' || p.proname FROM pg_trigger t JOIN pg_proc p ON p.oid = t.tgfoid
		JOIN pg_namespace n ON n.oid = p.pronamespace WHERE NOT t.tgisinternal AND t.tgname = $1 AND t.tgrelid = to_regclass($2)`, o.Name, o.Table).Scan(&enabled, &calls)
	// a name with no schema is the function of that name the search path found when the trigger was made
	same := calls == o.Calls || !strings.Contains(o.Calls, ".") && strings.HasSuffix(calls, "."+o.Calls)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return fmt.Sprintf("the trigger %s on %s of the plugin %s is missing", o.Name, o.Table, plugin), nil
	case err != nil:
		return "", err
	case enabled == "D":
		return fmt.Sprintf("the trigger %s on %s of the plugin %s is disabled", o.Name, o.Table, plugin), nil
	case !same:
		return fmt.Sprintf("the trigger %s on %s calls %s, not %s as the plugin %s declares", o.Name, o.Table, calls, o.Calls, plugin), nil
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
