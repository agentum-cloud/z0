// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package template

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// The names of the two counts, of which a line reads one.
const (
	inEverybody = "people"
	inOwners    = "deciders"
)

// A choice is a ready-made rule with every answer it was given, checked against the resource.
type choice struct {
	name              string
	everybody, owners *people // nil: whoever signs in, and the owners alone
	byOthers, open    map[string]bool
	openParts         map[string]bool
}

// people are the people in a list: those whose id a live record of resource holds in edge.
type people struct {
	resource, edge string
	optional       bool   // a record may name nobody: it is left out, or the count of one that does could be told to nobody
	field, value   string // only the records that have this in a field of a fixed set of words; "" for all
	mayHaveNone    bool   // of field
}

type (
	node = map[string]any
	row  struct {
		key, effect string
		when        node
	}
)

func atom(field, op string, value any) node { return node{"field": field, op: value} }
func ref(name string) node                  { return node{"ref": name} }
func all(of ...any) node                    { return node{"all": of} }
func isAction(names []string) node          { return atom("$request.action", "in", names) }
func inList(name string) node               { return atom("$input."+name, "gte", 1) }

var (
	personOrAI = atom("$request.kind", "in", []string{"person", "agent"})
	noPerson   = atom("$request.kind", "ne", "person")
	theirs     = atom("created_by", "eq", ref("$actor.id"))
)

// everybodyMay is what everybody may do by each of the rules, to every record and to those they made themselves.
var everybodyMay = map[string]struct{ all, theirs []string }{
	own:      {theirs: []string{"get", "list", "create", "update", "patch", "delete", "restore"}},
	readOwn:  {all: reads, theirs: []string{"create", "update", "patch", "delete", "restore"}},
	read:     {all: reads},
	together: {all: []string{"get", "list", "create", "update", "patch"}},
}

// table is the table of c: the whole rule of the resource. Every line names what it is about, so an action the resource gains later is open to nobody by it; the one line that
// does not is that of the owners, whose a new action is until a rule gives it to others.
func (r ruled) table(c choice) node {
	var rows []row
	add := func(effect, key string, when node) { rows = append(rows, row{key, effect, when}) }
	refuse := func(name, about string, when node) {
		if !slices.ContainsFunc(rows, func(o row) bool { return reflect.DeepEqual(o.when, when) }) { // two steps that end in one state
			add("deny", keyFor(rows, name, about), when)
		}
	}
	var others, ofOwners, every []string
	for _, s := range r.steps {
		every = append(every, s.name)
		if c.byOthers[s.name] {
			others = append(others, s.name)
		} else {
			ofOwners = append(ofOwners, s.name)
		}
	}
	may := r.those(edits)
	for _, s := range r.steps {
		if !r.asksStays(s) {
			continue
		}
		state, before := "$new."+s.field, "$old."+s.field
		is := filled(s.optional, before, atom(before, "eq", s.to))
		if !c.open[s.name] {
			refuse(s.to, "stays", all(append([]any{isAction(r.editing(changes))}, is...)...))
		} else if s.byHand && len(may) > 0 {
			// what may still be changed is all but the state: whoever could leave it by hand could go on from there to where only a step leads
			refuse(s.to, "is-left-by-a-step", all(append(append([]any{isAction(may)}, is...), either(atom(state, "eq", nil), atom(state, "ne", s.to)))...))
		}
	}
	// And no edit leads there. By hand it would, from a new record or from where the step does not begin. And an edit that takes the step too is asked about twice, as the step and
	// as the edit: whoever approves what somebody else wrote would else change it in that same request, and is not among its writers yet, or take another step with it, of another
	// field, which nobody has asked about. A step back decides nothing, and a person may go back by hand, but no AI does what is a step.
	for _, s := range r.steps {
		by := may
		if s.byHand && !s.back { // (a new record has no other state than its first in a Strict field: the engine refuses it)
			by = r.those(writes)
		}
		if s.to == "" || !s.byHand && (len(others) == 0 || s.back) || len(by) == 0 {
			continue
		}
		state, before := "$new."+s.field, "$old."+s.field
		about, of := "by-the-step-alone", []any{isAction(by)}
		if s.back {
			about, of = "by-a-person", append(of, noPerson)
		}
		// Whether somebody may make a record at all is asked before there is one. Without a state to compare the line would say that it cannot tell, which refuses, and nobody
		// would be offered "New": so it asks for the filled ones wherever it speaks of a new record.
		of = append(of, filled(s.optional || slices.Contains(by, "create"), state, atom(state, "eq", s.to))...)
		refuse(s.to, about, all(append(of, either(atom(before, "eq", nil), atom(before, "ne", s.to)))...))
	}
	var inputs []any
	for _, w := range r.wholes {
		if r.asksParts(w) && !c.openParts[w.edge] {
			k := r.keeper(w)
			inputs = append(inputs, node{"name": k.Input, "value": k.Value})
			refuse("the "+strings.TrimSuffix(w.edge, "_id"), "is-decided", k.When)
		}
	}
	if len(ofOwners) > 0 {
		// (the key is what a refusal says to whoever may not: "Only an owner")
		key, nobody := "only-an-owner", []any{isAction(ofOwners), atom("$actor.owner", "eq", false)}
		if c.owners != nil {
			key, nobody = "only-an-owner-or-somebody-on-the-list", append(nobody, atom("$input."+inOwners, "lt", 1))
		}
		add("deny", key, all(nobody...))
	}
	if len(others) > 0 {
		add("deny", "not-your-own", all(isAction(others), atom("$request.writers", "intersects", node{"set": []any{ref("$actor.id"), ref("$actor.via")}})))
	}
	if len(every) > 0 {
		add("deny", "a-person-decides", all(isAction(every), noPerson))
	}

	add("allow", "owners", atom("$actor.owner", "eq", true))
	if c.owners != nil {
		add("allow", "as-an-owner", all(inList(inOwners), isAction(append(slices.Clone(r.has), every...))))
	}
	if gives, is := everybodyMay[c.name]; is {
		who := []any{personOrAI}
		present := atom("$actor.present", "eq", true)
		if c.everybody != nil {
			who, present = append(who, inList(inEverybody)), inList(inEverybody)
			inputs = append(inputs, node{"name": inEverybody, "value": c.everybody.count()})
		}
		if toAll := r.those(gives.all); len(toAll) > 0 {
			key := "everybody-reads"
			if c.name == together {
				key = "everybody"
			}
			add("allow", key, all(append(slices.Clone(who), isAction(toAll))...))
		}
		if len(others) > 0 { // (that it is a person who takes a step is said above, of everybody)
			add("allow", "somebody-else-decides", all(present, isAction(others)))
		}
		if toTheirs := r.those(gives.theirs); len(toTheirs) > 0 {
			add("allow", "your-own", all(append(slices.Clone(who), isAction(toTheirs), theirs)...))
		}
	}
	if c.owners != nil {
		inputs = append(inputs, node{"name": inOwners, "value": c.owners.count()})
	}
	lines := make([]any, len(rows))
	for i, l := range rows {
		lines[i] = node{"key": l.key, "when": l.when, "then": node{"effect": l.effect}}
	}
	out := node{"hit": "PRIORITY", "outputs": []any{node{"name": "effect", "values": []string{"deny", "allow"}}}, "default": node{"effect": "deny"}, "rows": lines}
	if len(inputs) > 0 {
		out["inputs"] = inputs
	}
	return out
}

func either(a, b node) node { return node{"any": []any{a, b}} }

// filled is the condition is with, where the field may be empty, that it is not: before it, for a comparison with nothing is no answer.
func filled(mayBeNone bool, field string, is node) []any {
	if mayBeNone {
		return []any{atom(field, "ne", nil), is}
	}
	return []any{is}
}

func (p people) count() node {
	where := filled(p.optional, p.edge, atom(p.edge, "eq", ref("$actor.id")))
	if p.field != "" {
		where = append(where, filled(p.mayHaveNone, p.field, atom(p.field, "eq", p.value))...)
	}
	return countOf(p.resource, where)
}

func countOf(resource string, where []any) node {
	of := node{"resource": resource, "where": where[0]}
	if len(where) > 1 {
		of["where"] = all(where...)
	}
	return node{"count": of}
}

// keeper is the count of a whole that is decided and the line that reads it: it is judged on the record as it is and as it would be, so no part is moved in or out either.
func (r ruled) keeper(w whole) Keeper {
	var states []any
	for _, d := range w.decided {
		is := filled(d.optional, d.field, atom(d.field, "in", d.values))
		if len(is) > 1 {
			is = []any{all(is...)}
		}
		states = append(states, is...)
	}
	if len(states) > 1 {
		states = []any{node{"any": states}}
	}
	name := "decided_" + strings.TrimSuffix(w.edge, "_id")
	line := append([]any{isAction(r.editing(partWrites))}, filled(w.optional, w.edge, atom("$input."+name, "gte", 1))...)
	return Keeper{Input: name, Value: countOf(w.resource, append([]any{atom("id", "eq", ref("$record."+w.edge))}, states...)), When: all(line...)}
}

// longest is the most characters of the key of a line, which begins with a small letter and has no other than small letters, digits and hyphens.
const longest = 64

var noLetters = regexp.MustCompile(`[^a-z0-9]+`)

// keyFor is the key of a line about something that the application has named, in its own letters and at any length: what a refusal says, as far as it can be written so, and
// with a number where another line has it already. (An accent goes, and the letter stays; đ is a letter of its own.)
func keyFor(taken []row, name, about string) string {
	plain := strings.Map(func(c rune) rune {
		if unicode.Is(unicode.M, c) {
			return -1
		}
		return c
	}, norm.NFD.String(name))
	stem := strings.Trim(noLetters.ReplaceAllString(strings.ReplaceAll(strings.ToLower(plain), "đ", "d"), "-"), "-")
	switch {
	case stem == "":
		stem = "state"
	case stem[0] < 'a':
		stem = "state-" + stem
	}
	for n := 1; ; n++ {
		end := "-" + about
		if n > 1 {
			end = fmt.Sprintf("-%s-%d", about, n)
		}
		key := strings.TrimSuffix(stem[:min(len(stem), longest-len(end))], "-") + end
		if !slices.ContainsFunc(taken, func(r row) bool { return r.key == key }) {
			return key
		}
	}
}

// asRead is v as the body of a request has it: maps, lists, texts and json.Number.
func asRead(v any) (out any) {
	b, err := json.Marshal(v)
	if err == nil {
		d := json.NewDecoder(strings.NewReader(string(b)))
		d.UseNumber()
		err = d.Decode(&out)
	}
	if err != nil {
		panic(fmt.Sprintf("template: a table that is no JSON: %v", err)) // it is made here, of texts and lists
	}
	return out
}
