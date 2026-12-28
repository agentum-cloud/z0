// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package template has the ready-made rules of a resource: five functions from what the resource declares and a few answers to an ordinary permission table, which is then the
// whole rule and nothing beside it. z0 UI, a client of the API and an AI over MCP choose from the same: [Set.View] says what fits and what is asked, and [Set.Make] is the
// table of a choice. The save of a version writes that table in the place of the choice, so the judge knows nothing of this package and judges the table as any other.
//
// A version keeps the choice it was made from, also after a later release. So a rule that comes to do something its words do not say takes a new name.
package template

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// The names of the ready-made rules.
const (
	owners   = "owners"
	own      = "own"
	readOwn  = "read-own"
	read     = "read"
	together = "together"
)

// said is what each rule is called and does, in the words of the screen (TestTheScreenAndTheViewSayTheSame), in the order in which they are offered.
var said = []Template{
	{owners, "Owners only", "Only an owner of the app sees and changes them. Whoever else you invite sees nothing here."},
	{own, "Each their own", "Everybody who signs in writes them and sees only their own. An owner sees all. “Their own” is what they made, not what is about them, and they may delete it too. What an owner deletes of theirs they may bring back."},
	{readOwn, "Read all, change your own", "Everybody who signs in sees all of them, the deleted ones too, with every field that is shown at all, and changes only what they made. What an owner deletes of theirs they may bring back."},
	{read, "Everybody reads, owners write", "Everybody who signs in sees all of them, the deleted ones too, with every field that is shown at all. Only an owner writes."},
	{together, "Everybody together", "Everybody who signs in sees all of them, the deleted ones too, and changes all of them, what you wrote too. Only an owner deletes."},
}

// The answers that are words. The one that is taken where none is given opens nothing beyond what the rule itself says.
const (
	whoeverSignsIn = "whoever_signs_in"
	theOwners      = "the_owners"
	anOwner        = "owner"
	somebodyElse   = "somebody_else"
)

// Set is the ready-made rules of the resources of one application.
type Set struct {
	resources map[string]model.Resource
	plurals   map[string]string
	first     map[string]string
	isCore    func(resource string) bool
	signIn    map[string]bool
}

// New is the set of rs, the linked resources of an application. isCore says which are z0's own, first names the module that gives a first table and module is the plugin that declares a
// resource, "" for the application's own. What the plugin that brings whoever acts declares is no list of people, though a record of it names one: a key of theirs, an app they use.
func New(rs []model.Resource, isCore func(resource string) bool, first map[string]string, module func(resource string) string) *Set {
	s := &Set{resources: map[string]model.Resource{}, plurals: map[string]string{}, isCore: isCore, first: first, signIn: map[string]bool{}}
	people := map[string]bool{}
	for _, r := range rs {
		s.resources[r.Name], s.plurals[r.Name] = r, r.Plural
		people[module(r.Name)] = people[module(r.Name)] || r.Actor
	}
	for _, r := range rs {
		s.signIn[r.Name] = module(r.Name) != "" && people[module(r.Name)]
	}
	return s
}

// View is what may be chosen for a resource. It is made of what the catalogue says of the application to whoever reads it, and of nothing else: no rule, no record and no
// caller has a part in it.
type View struct {
	Resource  string     `json:"resource"`
	Templates []Template `json:"templates"`
	LeftOut   *LeftOut   `json:"left_out,omitempty"`
	People    *People    `json:"people,omitempty"`
	Steps     []Step     `json:"steps"`
	Parts     []Part     `json:"parts"`
	Notes     []string   `json:"notes"`
}

// Template is one of the ready-made rules.
type Template struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

// LeftOut are the rules that do not fit, and why: Step, where a step of the resource is the reason.
type LeftOut struct {
	Templates []string `json:"templates"`
	Step      string   `json:"step,omitempty"`
	Why       string   `json:"why"`
}

// People is whom a rule may mean by "everybody" and by "an owner", each with what it means where nothing is said, and the lists whose people may be meant.
type People struct {
	Everybody Meant  `json:"everybody"`
	Owners    Meant  `json:"owners"`
	Lists     []List `json:"lists"`
}

// Meant is one of the two: Templates are the rules that speak of it, none for all of them.
type Meant struct {
	Question  string   `json:"question"`
	Unsaid    string   `json:"unsaid"`
	Templates []string `json:"templates,omitempty"`
}

// List is a resource each record of which names somebody, in Edge. Only are the fields by which it may be narrowed, each to one of its values.
type List struct {
	Resource string `json:"resource"`
	Edge     string `json:"edge"`
	Only     []Only `json:"only"`
}

// Only is a field of a list with a fixed set of values.
type Only struct {
	Field  string   `json:"field"`
	Values []string `json:"values"`
}

// Question is what is asked of a step or of a part. Closed is the answer that is taken where none is given.
type Question struct {
	Question  string   `json:"question"`
	Answers   []any    `json:"answers"`
	Closed    any      `json:"closed"`
	Templates []string `json:"templates,omitempty"` // the rules by which it is asked, none for all of them
	Still     []string `json:"still,omitempty"`     // of "may it still be changed": the steps that a record takes though nobody may change it any more
}

// Taken is a field that a step is given.
type Taken struct {
	Name  string `json:"name"`
	Label string `json:"label,omitempty"`
}

// Step is an action of the resource, and what is written with it. State is the one it leads to, where that is always the same and not the first.
type Step struct {
	Name         string    `json:"name"`
	Takes        []Taken   `json:"takes,omitempty"`
	State        string    `json:"state,omitempty"`
	By           *Question `json:"by,omitempty"`            // nil: an owner alone takes it, by every rule that fits
	ChangesAfter *Question `json:"changes_after,omitempty"` // nil: nothing is decided by it
}

// Part is said of a resource whose records are a part of another's, by Edge: States are those in which the whole is decided, and Within what the whole is a part of itself.
type Part struct {
	Edge         string    `json:"edge"`
	Whole        string    `json:"whole"`
	States       []string  `json:"states"`
	Within       []string  `json:"within,omitempty"`
	ChangesAfter *Question `json:"changes_after,omitempty"` // nil: nothing is decided about the whole, or nothing changes a part
	Keeper       *Keeper   `json:"keeper,omitempty"`        // by which any rule of the part keeps it, whoever wrote the rule
}

// Keeper is the input and the condition of the refusal by which a rule keeps the parts of a whole once it is decided.
type Keeper struct {
	Input string         `json:"input"`
	Value map[string]any `json:"value"`
	When  map[string]any `json:"when"`
}

// View is what may be chosen for the resource, which is one of the set.
func (s *Set) View(resource string) View {
	r := s.ruled(resource)
	fits, left := s.fits(resource, r)
	out := View{Resource: resource, Templates: fits, LeftOut: left, Steps: []Step{}, Parts: []Part{}, Notes: []string{}}
	if len(fits) == 0 {
		return out
	}
	not := func(name string) []string {
		return slices.DeleteFunc(namesOf(fits), func(one string) bool { return one == name })
	}
	out.People = &People{Everybody: Meant{"Who is “everybody”?", whoeverSignsIn, not(owners)}, Owners: Meant{Question: "Who may do what an owner may?", Unsaid: theOwners}, Lists: s.lists(resource)}
	stays := func(once string, still []string) *Question {
		return &Question{Question: "Once " + once + ", may it still be changed?", Answers: []any{false, true}, Closed: false, Still: still}
	}
	for i := range r.steps {
		st := r.steps[i]
		one := Step{Name: st.name, Takes: st.takes}
		if st.decides() {
			one.State = st.to
		}
		if r.mayBeOthers() {
			one.By = &Question{Question: "Who may " + words(st.name) + "?", Answers: []any{anOwner, somebodyElse}, Closed: anOwner, Templates: []string{together}}
		}
		if r.asksStays(st) {
			one.ChangesAfter = stays(words(st.to), r.staysOpen(&st))
		}
		out.Steps = append(out.Steps, one)
	}
	for _, w := range r.wholes {
		one := Part{Edge: w.edge, Whole: w.resource, States: []string{}, Within: w.within}
		for _, d := range w.decided {
			for _, v := range d.values {
				if !slices.Contains(one.States, v) {
					one.States = append(one.States, v)
				}
			}
		}
		if r.asksParts(w) {
			keeper := r.keeper(w)
			one.ChangesAfter, one.Keeper = stays("its "+words(w.resource)+" is "+words(strings.Join(one.States, " or ")), r.staysOpen(nil)), &keeper
		}
		out.Parts = append(out.Parts, one)
	}
	out.Notes = append(out.Notes, "An answer that is left out is the closed one.")
	switch l := r.loose(); {
	case l != nil:
		out.Notes = append(out.Notes, "Only an owner takes a step, and no AI. But an AI that works for an owner may write by hand what "+l.name+" writes.")
	case len(r.steps) > 0 && r.mayBeOthers():
		out.Notes = append(out.Notes, "Only an owner takes a step, but where the answer is "+somebodyElse+": then a person who did not write the record does, and an owner who wrote it does not, so with one person in the app nobody can. No AI takes one, whomever it works for.")
	case len(r.steps) > 0:
		out.Notes = append(out.Notes, "Only an owner takes a step, and no AI, whomever it works for.")
	}
	if len(out.People.Lists) > 0 {
		out.Notes = append(out.Notes, "Whoever may write a list lets people in, themselves too: it stands for people only while nobody but an owner may write it, which is for its own rule to say.")
	}
	return out
}

// fits are the rules that hold for a resource, and those that do not. Where a step is loose, only those by which nobody writes a record but whoever may take its steps too:
// what the others say of it would not hold.
func (s *Set) fits(resource string, r ruled) ([]Template, *LeftOut) {
	if module := s.first[resource]; module != "" {
		return []Template{}, &LeftOut{Templates: namesOf(said), Why: "The " + module + " module supplies the first table for " + resource + ". A ready-made rule would replace the whole table."}
	}
	if s.isCore(resource) || len(r.has) == 0 {
		return []Template{}, &LeftOut{Templates: namesOf(said), Why: "the ready-made rules are for what an application keeps, and " + resource + " is z0's own"}
	}
	l := r.loose()
	if l == nil {
		return said, nil
	}
	fit, not := []Template{}, []string{}
	for _, one := range said {
		if one.Name == owners || one.Name == read {
			fit = append(fit, one)
		} else {
			not = append(not, one.Name)
		}
	}
	return fit, &LeftOut{Templates: not, Step: l.name, Why: "whoever may change a record may also write by hand what " + l.name + " writes, so these could not keep that step for an owner"}
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

func namesOf(ts []Template) (out []string) {
	for _, t := range ts {
		out = append(out, t.Name)
	}
	return out
}

// words is a name of the application in a sentence.
func words(name string) string { return strings.ToLower(strings.ReplaceAll(name, "_", " ")) }

// lists are the resources whose records name somebody who acts, but z0's own, those of the module that brings the people, and the one that the rule is of.
func (s *Set) lists(of string) []List {
	out := []List{}
	for _, name := range sortedKeys(s.resources) {
		if name == of || s.isCore(name) || s.signIn[name] {
			continue
		}
		r := s.resources[name]
		if !slices.ContainsFunc(model.Catalogue(r), func(o model.Operation) bool { return o.Body == model.BodyCreate }) {
			continue
		}
		only := []Only{}
		for _, f := range r.Fields {
			if f.Type == model.String && len(f.Enum) > 0 && !f.Secret {
				only = append(only, Only{f.Name, f.Enum})
			}
		}
		for _, f := range r.Fields {
			if f.Type == model.Ref && s.resources[f.Target].Actor {
				out = append(out, List{name, f.Name, only})
			}
		}
	}
	return out
}

// faults are the faults of a choice, each at its place in the table that was sent.
type faults []condition.Fault

func (f *faults) add(at, code, format string, args ...any) {
	*f = append(*f, condition.Fault{Field: at, Code: code, Detail: fmt.Sprintf(format, args...)})
}

// The codes of the faults that core's reader of a table has no word for.
const (
	faultRequired = "required"
	faultUnknown  = "unknown_name"
	faultBadValue = "bad_value"
	faultNoFit    = "does_not_fit"
	faultNotAsked = "not_asked"
)

// Make is the table that a save of a version of the rule of resource keeps in the place of the choice {"template": {...}}, and that choice with every answer filled in. ok is
// false for a table that is no choice, which is left as it is. A misspelt member, a rule that does not fit and an answer to nothing that is asked are faults: none is passed over.
func (s *Set) Make(resource string, table any) (made, filledIn any, ok bool, err error) {
	doc, _ := table.(map[string]any)
	given, is := doc["template"]
	if !is {
		return nil, nil, false, nil
	}
	var f faults
	for _, k := range sortedKeys(doc) {
		if k != "template" {
			f.add("/"+model.PointerToken(k), condition.FaultUnknownKey, "a table is a ready-made rule or lines of its own: beside template there is no other member")
		}
	}
	c, said := s.read(&f, resource, given)
	if len(f) > 0 {
		return nil, nil, true, &condition.Error{Faults: f}
	}
	return asRead(s.ruled(resource).table(c)), asRead(said), true, nil
}

// members reads the object v at the pointer at, whose members are known alone.
func members(f *faults, v any, at string, known ...string) map[string]any {
	m, is := v.(map[string]any)
	if !is {
		f.add(at, condition.FaultWrongType, "an object is expected")
		return nil
	}
	for _, k := range sortedKeys(m) {
		if !slices.Contains(known, k) {
			f.add(at+"/"+model.PointerToken(k), condition.FaultUnknownKey, "there is no %q here: %s", k, orNone(known))
		}
	}
	return m
}

func orNone(names []string) string {
	if len(names) == 0 {
		return "there is none"
	}
	return "there is " + strings.Join(names, ", ")
}

// read is the choice v for resource, and it again with every answer that was not given.
func (s *Set) read(f *faults, resource string, v any) (choice, map[string]any) {
	const at = "/template"
	c := choice{byOthers: map[string]bool{}, open: map[string]bool{}, openParts: map[string]bool{}}
	if _, is := s.resources[resource]; !is {
		f.add(at, faultNoFit, "a ready-made rule is of a resource, and this decision has none: it is a table of values")
		return c, nil
	}
	m := members(f, v, at, "name", "everybody", "owners", "steps", "parts")
	if m == nil {
		return c, nil
	}
	view := s.View(resource)
	fit := strings.Join(namesOf(view.Templates), ", ")
	if fit == "" {
		fit = "none"
	}
	name, isText := m["name"].(string)
	switch {
	case m["name"] == nil:
		f.add(at+"/name", faultRequired, "a ready-made rule is chosen by its name; those that fit %s: %s", resource, fit)
	case !isText || !slices.Contains(namesOf(said), name):
		f.add(at+"/name", faultUnknown, "there is no ready-made rule of this name; those that fit %s: %s", resource, fit)
	case !slices.Contains(namesOf(view.Templates), name):
		f.add(at+"/name", faultNoFit, "%q does not fit %s: %s; those that fit: %s", name, resource, view.LeftOut.Why, fit)
	}
	if len(*f) > 0 {
		return c, nil
	}
	c.name = name
	out := map[string]any{"name": name}
	who := func(member, unsaid string) *people {
		given, is := m[member]
		if !is || given == unsaid {
			out[member] = unsaid
			return nil
		}
		p := s.people(f, view.People.Lists, given, at+"/"+member, unsaid)
		out[member] = given
		return p
	}
	if name != owners {
		c.everybody = who("everybody", whoeverSignsIn)
	} else if _, is := m["everybody"]; is {
		f.add(at+"/everybody", faultNotAsked, "%q says nothing of everybody", name)
	}
	c.owners = who("owners", theOwners)

	steps, answers := map[string]any{}, answersIn(f, m, at, "steps", stepsOf(view.Steps))
	for _, st := range view.Steps {
		at := at + "/steps/" + model.PointerToken(st.Name)
		one := given(f, answers, st.Name, at, "by", "changes_after")
		by := map[string]any{"by": anOwner}
		switch v, is := one["by"]; {
		case !is || v == anOwner:
		case v != somebodyElse:
			f.add(at+"/by", faultBadValue, "the answers are %s and %s", anOwner, somebodyElse)
		case st.By == nil:
			f.add(at+"/by", faultNotAsked, "an owner alone takes %s: whether somebody wrote the record is not known, or where one of the steps leads", st.Name)
		case !slices.Contains(st.By.Templates, name):
			f.add(at+"/by", faultNotAsked, "by %q an owner alone takes a step; it is asked by %s", name, strings.Join(st.By.Templates, ", "))
		default:
			c.byOthers[st.Name], by["by"] = true, somebodyElse
		}
		if open, asked := changesAfter(f, one, st.ChangesAfter, at); asked {
			c.open[st.Name], by["changes_after"] = open, open
		}
		steps[st.Name] = by
	}
	parts, answers := map[string]any{}, answersIn(f, m, at, "parts", edgesOf(view.Parts))
	for _, p := range view.Parts {
		at := at + "/parts/" + model.PointerToken(p.Edge)
		if open, asked := changesAfter(f, given(f, answers, p.Edge, at, "changes_after"), p.ChangesAfter, at); asked {
			c.openParts[p.Edge], parts[p.Edge] = open, map[string]any{"changes_after": open}
		}
	}
	if len(steps) > 0 {
		out["steps"] = steps
	}
	if len(parts) > 0 {
		out["parts"] = parts
	}
	return c, out
}

func stepsOf(steps []Step) (out []string) {
	for _, s := range steps {
		out = append(out, s.Name)
	}
	return out
}

func edgesOf(parts []Part) (out []string) {
	for _, p := range parts {
		out = append(out, p.Edge)
	}
	return out
}

// answersIn is the member of m that holds the answers about each of names.
func answersIn(f *faults, m map[string]any, at, member string, names []string) map[string]any {
	v, is := m[member]
	if !is {
		return nil
	}
	return members(f, v, at+"/"+member, names...)
}

// given is what answers has about name.
func given(f *faults, answers map[string]any, name, at string, known ...string) map[string]any {
	v, is := answers[name]
	if !is {
		return nil
	}
	return members(f, v, at, known...)
}

// changesAfter is the answer to q in one; asked is false where the question is none.
func changesAfter(f *faults, one map[string]any, q *Question, at string) (open, asked bool) {
	v, is := one["changes_after"]
	open, isBool := v.(bool)
	switch {
	case q == nil && is:
		f.add(at+"/changes_after", faultNotAsked, "nothing is decided there, so it is not asked whether a record may be changed after it")
	case is && !isBool:
		f.add(at+"/changes_after", condition.FaultWrongType, "true or false is expected")
	}
	return open, q != nil
}

// people is the list that v names, one of lists.
func (s *Set) people(f *faults, lists []List, v any, at, unsaid string) *people {
	if _, is := v.(map[string]any); !is {
		f.add(at, faultBadValue, "it is %q, or a list of people: {\"resource\", \"edge\"}, and \"only\" for some of them", unsaid)
		return nil
	}
	m := members(f, v, at, "resource", "edge", "only")
	i := slices.IndexFunc(lists, func(l List) bool { return m["resource"] == l.Resource && m["edge"] == l.Edge })
	if i < 0 {
		var there []string
		for _, l := range lists {
			there = append(there, l.Resource+" by "+l.Edge)
		}
		f.add(at, faultUnknown, "no such list of people: %s", orNone(there))
		return nil
	}
	l := lists[i]
	r := s.resources[l.Resource]
	written := s.written(r, model.Catalogue(r))
	p := &people{resource: l.Resource, edge: l.Edge, optional: mayBeEmpty(written[l.Edge])}
	if _, is := m["only"]; !is {
		return p
	}
	only := members(f, m["only"], at+"/only", "field", "value")
	for _, o := range l.Only {
		value, _ := only["value"].(string)
		if only["field"] == o.Field && slices.Contains(o.Values, value) {
			p.field, p.value, p.mayHaveNone = o.Field, value, mayBeEmpty(written[o.Field])
			return p
		}
	}
	f.add(at+"/only", faultUnknown, "%s is narrowed by a field and one of its values", l.Resource)
	return nil
}
