// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"ariga.io/atlas/sql/migrate"
)

// controlTables hold what decides who may do what and what runs by itself: the rules, the flows, the owners and the names of what was served. A request of
// somebody the rules let in writes the first four, the start and the engine the others, and SQL of an application none.
var controlTables = []string{"decisions", "decision_versions", "flows", "flow_versions", "flow_tasks", "z0_owner", "z0_known"}

// controlWrite is a statement that writes a control table, or makes a trigger on one: its verb, the table and the line of the verb.
type controlWrite struct {
	verb, table string
	line        int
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
	ts := tokens(sql)
	is := func(i int, words ...string) bool { // the keywords at i
		for k, w := range words {
			if i+k >= len(ts) || ts[i+k].quoted || ts[i+k].text != w {
				return false
			}
		}
		return true
	}
	named := func(i int) (name string, next int) { // the name at i, bare or in the schema public, "" in any other, which holds what is the application's own; and what follows it
		var parts []string
		for i < len(ts) {
			parts = append(parts, ts[i].text)
			if i++; !is(i, ".") {
				break
			}
			i++
		}
		n := len(parts)
		if n == 0 || n > 1 && parts[n-2] != "public" {
			return "", i
		}
		return parts[n-1], i
	}
	table := func(i int) (name string, next int) { // the control table named at i, "" for any other
		if is(i, "only") {
			i++
			if is(i, "(") {
				i++
			}
		}
		if name, next = named(i); !slices.Contains(controlTables, name) {
			name = ""
		}
		return name, next
	}
	for i := range ts {
		found := func(verb string, at int) int {
			name, next := table(at)
			if name != "" {
				out = append(out, controlWrite{verb, name, 1 + strings.Count(sql[:ts[i].at], "\n")})
			}
			return next
		}
		switch {
		case is(i, "insert", "into"):
			found("INSERT", i+2)
		case is(i, "merge", "into"):
			found("MERGE", i+2)
		case is(i, "delete", "from"):
			found("DELETE", i+2)
		case is(i, "update"):
			found("UPDATE", i+1)
		case is(i, "copy"): // COPY t [(columns)] FROM; with TO it reads
			_, next := table(i + 1)
			if is(next, "(") {
				for next < len(ts) && !is(next, ")") {
					next++
				}
				next++
			}
			if is(next, "from") {
				found("COPY", i+1)
			}
		case is(i, "truncate"): // a list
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
			at := i + 1
			for at < len(ts) && !is(at, "on") && !is(at, ";") {
				at++
			}
			on := at + 1
			for at < len(ts) && !is(at, "execute") && !is(at, ";") {
				at++
			}
			calls, next := named(at + 2)                             // behind EXECUTE FUNCTION
			if on <= at && (calls != "z0_audit" || !is(next, "(")) { // the trail of contrib/audit is of the rules and the flows too, and writes none
				found("CREATE TRIGGER", on)
			}
		}
	}
	return out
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
func tokens(sql string) (out []sqlToken) {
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
func writesControl(files []migrate.File) (out []Diagnostic) {
	for _, f := range files {
		for _, w := range controlWrites(string(f.Bytes())) {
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
