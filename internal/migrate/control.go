// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"

	"ariga.io/atlas/sql/migrate"
	"github.com/agentum-cloud/z0/internal/duties"
)

// controlTables hold what decides who may do what and what runs by itself: the rules, the flows, the owners and the names of what was served. A request of
// somebody the rules let in writes the first four, the start and the engine the others, and SQL of an application none.
var controlTables = duties.Names(slices.DeleteFunc(duties.Tables(true, true), func(t duties.Table) bool { return t.Business != "" || t.Name == "outbox_messages" }))

// controlWrite is a statement that writes a control table, or makes a trigger on one: its verb, the table and the line of the verb.
type controlWrite struct {
	verb, table string
	line        int
	columns     []string
	trigger     string
}

// String is the refusal of w, without where it stands.
func (w controlWrite) String() string {
	return w.verb + " on " + w.table + ": no SQL of an application writes what decides who may do what, or what runs by itself. An owner saves a rule or a flow and puts it in force, " +
		"on the screen or by a request (docs/policy.md). What no owner can do, for a resource that is renamed or taken away, whoever runs the database does by hand " +
		`(docs/operating.md, "A resource that is renamed" and "Taking away a resource, or a value of a status")`
}

// WayOut is what the refusal of a file ends with: for one that is applied, whose statements did their work long ago, what w says to do is no help.
const WayOut = "Is a file that is named here applied everywhere already? Then take the statements out of it and run `migrate hash`: the tables that the files make are the same without them."

// controlWrites finds the statements of sql that write a control table by its name, bare or in the schema public, and the triggers on one but for those of the
// audit trail. It reads tokens and no grammar, so a statement is found wherever it stands (in a WITH, behind an EXPLAIN), and what stands in quotes is not read:
// the text of a DO block, the body of a function. A temporary table of such a name, or one that a search_path leads to, is taken for the control table.
func controlWrites(sql string) (out []controlWrite) {
	return writesOn(sql, controlTables)
}

type sqlTokens []sqlToken

func (ts sqlTokens) is(i int, words ...string) bool { // the keywords at i
	for k, w := range words {
		if i < 0 || i+k >= len(ts) || ts[i+k].quoted || ts[i+k].text != w {
			return false
		}
	}
	return true
}

func (ts sqlTokens) named(i int) (name string, next int) { // Keep the schema except for public.
	var parts []string
	for i < len(ts) {
		parts = append(parts, ts[i].text)
		if i++; !ts.is(i, ".") {
			break
		}
		i++
	}
	n := len(parts)
	if n > 1 && parts[n-2] != "public" {
		return strings.Join(parts[n-2:], "."), i
	}
	if n == 0 {
		return "", i
	}
	return parts[n-1], i
}

// Identity replaces a constraint trigger with a DROP and CREATE pair.
// Compare both statements, never excuse a lone DROP by its name.
func (ts sqlTokens) triggerSQL(sql string, i, n int) string {
	for j := i; j < len(ts); j++ {
		if ts.is(j, ";") {
			n--
			if n == 0 {
				return sql[ts[i].at : ts[j].at+1]
			}
		}
	}
	return ""
}

// The left sides of SET, including row assignments. Commas inside
// expressions, subscripts and subqueries do not start an assignment.
func (ts sqlTokens) assignments(at int) (cols []string) {
	is := ts.is
	if is(at, ")") || is(at, "*") {
		at++
	}
	if is(at, "as") {
		at += 2
	} else if !is(at, "set") || is(at+1, "set") {
		at++
	}
	if !is(at, "set") {
		return nil
	}
	depth := 0
	lhs := true
	for j := at + 1; j < len(ts); j++ {
		if depth == 0 && (is(j, ";") || is(j, ")") || is(j, "where") || is(j, "returning") || is(j, "from") && !is(j-1, "distinct")) {
			break
		}
		switch {
		case is(j, "("), is(j, "["):
			depth++
		case is(j, ")"), is(j, "]"):
			depth--
		case depth == 0 && is(j, "="):
			lhs = false
		case depth == 0 && is(j, ","):
			lhs = true
		case lhs && (is(j-1, "set") || is(j-1, ",") || is(j-1, "(")):
			cols = append(cols, ts[j].text)
		}
	}
	return cols
}

func (ts sqlTokens) statement(i int) bool {
	return i == 0 || ts.is(i-1, ";") || ts.is(i-1, "atomic")
}

// The trigger of contrib/audit writes none of the tables it watches.
func (ts sqlTokens) triggerTable(i int) int {
	is := ts.is
	at := i + 1
	for at < len(ts) && !is(at, "on") && !is(at, ";") {
		at++
	}
	on := at + 1
	for at < len(ts) && !is(at, "execute") && !is(at, ";") {
		at++
	}
	calls, next := ts.named(at + 2) // behind EXECUTE FUNCTION
	if on > at || calls == "z0_audit" && is(next, "(") {
		return -1
	}
	return on
}

// Protected projects keep every platform table out of the files.
// Law: Duties.installer_names
func writesOn(sql string, tables []string) (out []controlWrite) {
	ts := tokens(sql)
	is := ts.is
	table := func(i int) (name string, next int) { // the control table named at i, "" for any other
		if is(i, "only") {
			i++
			if is(i, "(") {
				i++
			}
		}
		if tables == nil && (i >= len(ts) || !tableToken(ts[i])) {
			return "", i
		}
		if name, next = ts.named(i); tables != nil && !slices.Contains(tables, name) {
			name = ""
		}
		return name, next
	}
	var altered string

	for i := range ts {
		found := func(verb string, at int) int {
			name, next := table(at)
			if name != "" {
				w := controlWrite{verb: verb, table: name, line: 1 + strings.Count(sql[:ts[i].at], "\n")}
				switch verb {
				case "DROP TRIGGER":
					w.trigger = ts.triggerSQL(sql, i, 2)
				case "CREATE TRIGGER":
					w.trigger = ts.triggerSQL(sql, i, 1)
				case "UPDATE":
					if tables == nil {
						w.columns = ts.assignments(next)
						if len(w.columns) == 0 {
							return next
						}
					}
				}
				out = append(out, w)
			}
			return next
		}
		switch {
		case is(i, ";"):
			altered = ""
		case is(i, "alter", "table"):
			at := i + 2
			if is(at, "if", "exists") {
				at += 2
			}
			altered, _ = table(at)
		case is(i, "disable", "trigger") && altered != "":
			out = append(out, controlWrite{verb: "DISABLE TRIGGER", table: altered, line: 1 + strings.Count(sql[:ts[i].at], "\n")})
		case is(i, "drop", "trigger"):
			at := i + 3
			if is(i+2, "if", "exists") {
				at += 2
			}
			if is(at, "on") {
				found("DROP TRIGGER", at+1)
			}
		case tables == nil && ts.statement(i) && is(i, "set") && (is(i+1, "session_replication_role") || (is(i+1, "local") || is(i+1, "session")) && is(i+2, "session_replication_role")):
			out = append(out, controlWrite{verb: "SET", table: "session_replication_role", line: 1 + strings.Count(sql[:ts[i].at], "\n")})
		case is(i, "insert", "into"):
			found("INSERT", i+2)
		case is(i, "merge", "into"):
			found("MERGE", i+2)
		case is(i, "delete", "from"):
			found("DELETE", i+2)
		case is(i, "update") && updateStatement(ts, i):
			found("UPDATE", i+1)
		case is(i, "copy"): // COPY t [(columns)] FROM; with TO it reads
			_, next := table(i + 1)
			if is(next, "(") {
				for next < len(ts) && !is(next, ")") {
					next++
				}
				next++
			}
			if is(next, "from") || tables == nil && is(next, "to") {
				found("COPY", i+1)
			}
		case is(i, "truncate") && (tables != nil || ts.statement(i)): // a list
			at := i + 1
			if is(at, "table") {
				at++
			}
			for at = found("TRUNCATE", at); is(at, ",") || is(at, "*") || is(at, ")"); {
				if comma := is(at, ","); comma {
					at = found("TRUNCATE", at+1)
				} else {
					at++
				}
			}
		case i > 0 && is(i, "trigger") && (is(i-1, "create") || is(i-1, "replace") || is(i-1, "constraint")):
			if on := ts.triggerTable(i); on >= 0 {
				found("CREATE TRIGGER", on)
			}
		}
	}
	return out
}

// FOR [NO KEY] UPDATE locks rows and ON CONFLICT DO UPDATE is
// part of the INSERT already reported.
func updateStatement(ts []sqlToken, at int) bool {
	if at == 0 || ts[at-1].quoted {
		return true
	}
	switch ts[at-1].text {
	case "do":
		return at+1 < len(ts) && (ts[at+1].quoted || ts[at+1].text != "set")
	case "for", "key":
		return false
	}
	return true
}

// An UPDATE in a trigger definition, a foreign key or a MERGE action
// has no table after it. Quoted names are always identifiers.
func tableToken(t sqlToken) bool {
	if t.quoted {
		return true
	}
	switch t.text {
	case "set", "of", "on", "or", "no", "cascade", "restrict", "where", "returning", "skip", "nowait":
		return false
	}
	return sqlWord.MatchString(t.text)
}

// sqlToken is a word (in lower case, as PostgreSQL reads one), a quoted name (as it is written), or one character; a string is the token "'".
type sqlToken struct {
	text   string
	at     int
	quoted bool
}

var (
	sqlWord   = regexp.MustCompile(`^[A-Za-z_\x{80}-\x{10FFFF}][A-Za-z0-9_$\x{80}-\x{10FFFF}]*`)
	dollarTag = regexp.MustCompile(`^\$(?:[A-Za-z_\x{80}-\x{10FFFF}][A-Za-z0-9_\x{80}-\x{10FFFF}]*)?\$`)
)

// tokens is sql without its comments and white space. What does not end runs to the end of the text.
func tokens(sql string) (out sqlTokens) {
	for i := 0; i < len(sql); {
		rest, at := sql[i:], i
		upTo := func(from int, end string) { // i goes behind the next end
			if n := strings.Index(rest[min(from, len(rest)):], end); n >= 0 {
				i += from + n + len(end)
			} else {
				i = len(sql)
			}
		}
		switch c := rest[0]; {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			i++
		case strings.HasPrefix(rest, "--"):
			upTo(2, "\n")
		case strings.HasPrefix(rest, "/*"): // they nest
			depth := 0
			for i < len(sql) {
				switch {
				case strings.HasPrefix(sql[i:], "/*"):
					depth, i = depth+1, i+2
				case strings.HasPrefix(sql[i:], "*/"):
					depth, i = depth-1, i+2
				default:
					i++
				}
				if depth == 0 {
					break
				}
			}
		case c == '\'' || c == '"':
			n := len(out)
			escapes := c == '\'' && n > 0 && out[n-1].text == "e" && !out[n-1].quoted && out[n-1].at == i-1 // E'...', where a backslash hides the quote
			var name strings.Builder
			for i++; i < len(sql); i++ {
				if escapes && sql[i] == '\\' {
					i++
					continue
				}
				if sql[i] == c {
					if i+1 == len(sql) || sql[i+1] != c { // doubled, it is one of the text
						break
					}
					i++
				}
				name.WriteByte(sql[i])
			}
			i++
			if c == '"' {
				out = append(out, sqlToken{name.String(), at, true})
			} else {
				out = append(out, sqlToken{"'", at, false})
			}
		default:
			if tag := dollarTag.FindString(rest); tag != "" {
				upTo(len(tag), tag)
				out = append(out, sqlToken{"'", at, false})
				continue
			}
			w := sqlWord.FindString(rest)
			if w == "" {
				w = rest[:1]
			}
			i += len(w)
			out = append(out, sqlToken{strings.ToLower(w), at, false})
		}
	}
	return out
}

// ControlCode is the code of the [Diagnostic] of a statement that writes a control table: z0's own, beside those of Atlas.
const ControlCode = "Z0101"

// writesControl is a finding for each statement of files that writes a control table.
func writesControl(files []migrate.File, protected bool) (out []Diagnostic) {
	tables := controlTables
	if protected {
		tables = duties.Names(duties.Tables(true, true))
	}
	for _, f := range files {
		for _, w := range writesOn(string(f.Bytes()), tables) {
			out = append(out, Diagnostic{File: f.Name(), Code: ControlCode, Text: w.String(), Line: w.line})
		}
	}
	return out
}

// RefuseSQL refuses the SQL of the plugins that writes a control table outside the body of a function: it would go into the migrations.
func RefuseSQL(raws []Raw) error {
	for _, r := range raws {
		if ws := controlWrites(r.Text); len(ws) > 0 {
			return fmt.Errorf("the SQL of the plugin %s, line %d: %s", r.Name, ws[0].line, ws[0])
		}
	}
	return nil
}

// DataNote never blocks a backfill. Identity, settings and files are different:
// a write there can change who signs in, how, or what a download serves.
const DataNote = "Z0102"
const PrivateWrite = "Z0103"

func dataWrites(files []migrate.File, cfg Config) (out []Diagnostic) {
	// Identity's provider also owns a table made by its SQL file alone.
	var published string
	if _, ok := cfg.Modules["users"]; ok {
		for _, raw := range cfg.SQL {
			if raw.Name == "identity" {
				published = raw.Text
			}
		}
	}
	for _, f := range files {
		for _, w := range writesOn(string(f.Bytes()), nil) {
			if slices.Contains(controlTables, w.table) {
				continue
			}
			d := Diagnostic{File: f.Name(), Line: w.line, Code: DataNote, Text: w.verb + " on " + w.table}
			cols, owned := cfg.Modules[w.table]
			if w.table == "identity.client_marks" && strings.Contains(published, "CREATE TABLE IF NOT EXISTS identity.client_marks (") {
				cols, owned = []model.Column{{Name: "client_id"}, {Name: "consents_after"}}, true
			}
			if w.verb == "CREATE TRIGGER" && !owned || w.trigger != "" && strings.Contains(published, w.trigger) {
				continue
			}
			if owned && w.verb != "CREATE TRIGGER" && w.verb != "SET" && (w.verb != "UPDATE" || slices.ContainsFunc(cols, func(c model.Column) bool { return slices.Contains(w.columns, c.Name) })) {
				// Two published upgrades predate this check. A copied name or a
				// changed file is no exception.
				switch fmt.Sprintf("%x", sha256.Sum256(f.Bytes())) {
				case "a6cd83420408e1a60103ea122b25fecc688bb247a78bd818535187bac20833f7", // identity_names
					"7dee39d7f1222a5f5d338ef8fe1dccf8dff62f2a637fb5151ad5ce47eec4b51a": // passkey_registered_at
					continue
				}
				d.Code = PrivateWrite
				d.Text += ": refused on a table of a z0 module"
			} else {
				d.Text += ": note, check the change and its trail"
			}
			out = append(out, d)
		}
	}
	return out
}
