// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package template

import (
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// The operations that a line of a rule may name for any resource, in the order in which a person thinks of them.
var (
	usual      = []string{"get", "list", "create", "update", "patch", "delete", "restore", "erase"}
	reads      = usual[:2]
	writes     = []string{"create", "update", "patch"}
	edits      = writes[1:]
	changes    = []string{"update", "patch", "delete"}
	partWrites = []string{"create", "update", "patch", "delete", "restore"}
)

// A step is an action of the resource beside the operations that every resource has.
type step struct {
	name     string
	field    string   // the field whose state it changes; "" for a step that sets none, which is an edit by another name
	to       string   // the state it ends in; "" where it sets none, or chooses it by what it is given
	from     []string // the states it begins in; none where that is any
	takes    []Taken  // what it is given
	back     bool     // it leads to the state in which a record is made, so nothing is decided by it
	optional bool     // a record may have no state at all
	byHand   bool     // whoever may write the record may write the state too, but for the edge of the step: the field is no Strict one, so a line has to keep it
	loose    bool     // what it does can be written without it, and no line can tell the two apart: it chooses the state itself, or sets none and fills in a field as any
}

// decides says the step leads to a state that something was decided by.
func (s step) decides() bool { return s.to != "" && !s.back }

// A whole is what a record of the resource is a part of, by an edge that is a Part(): the deed of a line. A part is a record of its own with a rule of its own, and a yes to
// the whole is worth nothing where its parts may be changed after it.
type whole struct {
	edge, resource string
	optional       bool      // a record may be a part of none
	decided        []decided // the states that the steps of the whole lead to, by the field
	within         []string  // what the whole is a part of itself: no line of a part of a part can ask about that
}

type decided struct {
	field    string
	values   []string
	optional bool
}

// ruled is what a rule of one resource can speak of, read from the forms the catalogue has for it.
type ruled struct {
	has     []string // the operations of usual that the resource has
	steps   []step   // in the order of the catalogue
	writers bool     // it keeps who wrote each record
	wholes  []whole
}

func (s *Set) ruled(name string) ruled {
	out := s.alone(name)
	for i, w := range out.wholes {
		of := s.alone(w.resource)
		for _, st := range of.steps {
			if !st.decides() {
				continue
			}
			at := slices.IndexFunc(w.decided, func(d decided) bool { return d.field == st.field })
			if at < 0 {
				w.decided, at = append(w.decided, decided{field: st.field}), len(w.decided)
			}
			if d := &w.decided[at]; !slices.Contains(d.values, st.to) {
				d.values = append(d.values, st.to)
			}
			w.decided[at].optional = w.decided[at].optional || st.optional
		}
		for _, outer := range of.wholes {
			w.within = append(w.within, outer.resource)
		}
		out.wholes[i] = w
	}
	return out
}

// alone is ruled with nothing said of what the wholes decide.
func (s *Set) alone(name string) ruled {
	r := s.resources[name]
	ops := model.Catalogue(r)
	written := s.written(r, ops)
	var out ruled
	for _, u := range usual {
		if slices.ContainsFunc(ops, func(o model.Operation) bool { return o.Name == u }) {
			out.has = append(out.has, u)
		}
	}
	slices.SortStableFunc(ops, func(a, b model.Operation) int { return strings.Compare(a.Path, b.Path) }) // as the catalogue lists them
	for _, o := range ops {
		// (what reads, and what takes the bytes of a file, is judged as a read and as a change of the record)
		if o.Action == nil || o.Op != model.OpPatch || o.Effect == model.EffectRead {
			continue
		}
		state, isWritten := written[o.Action.Field]
		st := step{name: o.Name, field: o.Action.Field, to: o.To, from: o.From, optional: mayBeEmpty(state), byHand: isWritten && state["strict"] != true}
		st.back = st.to != "" && state["default"] == st.to
		byAnEdit := false
		if o.Body == model.BodyAction {
			for _, d := range model.ActionDocs(r, s.plurals, *o.Action) {
				field, _ := d["name"].(string)
				label, _ := d["label"].(string)
				st.takes = append(st.takes, Taken{field, label})
				_, is := written[field]
				byAnEdit = byAnEdit || is && d["strict"] != true
			}
		}
		st.loose = st.field == "" && byAnEdit || st.field != "" && st.to == "" && st.byHand
		out.steps = append(out.steps, st)
	}
	_, declared := r.Field(model.WritersName)
	out.writers = r.Writers && !declared // (a field that the application calls so is none)
	for _, v := range r.Vocabulary() {
		if v.Part != "" {
			out.wholes = append(out.wholes, whole{edge: v.Name, resource: v.Part, optional: mayBeEmpty(written[v.Name])})
		}
	}
	return out
}

// written is what a person writes of a record, by the name of the field: the entries of the forms of an edit and of a new one, the latter where both have it.
func (s *Set) written(r model.Resource, ops []model.Operation) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, f := range []struct {
		body model.BodyKind
		form func(model.Resource) map[string]any
	}{{model.BodyPatch, model.PatchSchema}, {model.BodyRecord, model.ReplaceSchema}, {model.BodyCreate, model.CreateSchema}} {
		if !slices.ContainsFunc(ops, func(o model.Operation) bool { return o.Body == f.body }) {
			continue
		}
		for _, d := range model.FieldDocs(r, s.plurals, f.form(r)) {
			if name, _ := d["name"].(string); d["readOnly"] != true {
				out[name] = d
			}
		}
	}
	return out
}

// mayBeEmpty says a record may have nothing in the field of this entry of a form, as far as the declaration says: a Default is no proof, for the value may be taken away, but
// where only a step changes the field it is there to stay. A line that compares such a field asks for the filled ones, or one empty record is enough to have it refuse everybody.
func mayBeEmpty(d map[string]any) bool {
	return d["required"] != true && (d["strict"] != true || d["default"] == nil)
}

// editing is what "may it still be changed" is about: those of ops that the resource has, and each step that sets no state, which is an edit by another name.
func (r ruled) editing(ops []string) []string {
	out := r.those(ops)
	for _, s := range r.steps {
		if s.field == "" {
			out = append(out, s.name)
		}
	}
	return out
}

func (r ruled) those(ops []string) []string {
	return slices.DeleteFunc(slices.Clone(ops), func(o string) bool { return !slices.Contains(r.has, o) })
}

// staysOpen are the steps that stay open to a record that nobody may change any more: those that set a state, which are the stages of its life. After a step they are those
// that begin where it ends; of a part, whose own state nobody knows here (nil), all of them.
func (r ruled) staysOpen(after *step) []string {
	out := []string{}
	for _, s := range r.steps {
		if s.field != "" && (after == nil || s.field != after.field || len(s.from) == 0 || slices.Contains(s.from, after.to)) {
			out = append(out, s.name)
		}
	}
	return out
}

// asksStays says whether it is asked if a record may still be changed after s: where s sets a state that is not the one it began in, and a record can be changed at all.
func (r ruled) asksStays(s step) bool { return s.decides() && len(r.editing(changes)) > 0 }

// asksParts says whether it is asked if a part may still be changed once w is decided.
func (r ruled) asksParts(w whole) bool { return len(w.decided) > 0 && len(r.editing(partWrites)) > 0 }

// mayBeOthers says whether somebody who did not write a record may be given a step: where it is known who wrote it, and where every step leads to a state that is known, for
// the lines that keep an edit out of the steps name it.
func (r ruled) mayBeOthers() bool {
	return r.writers && !slices.ContainsFunc(r.steps, func(s step) bool { return s.field != "" && s.to == "" })
}

// loose is a step that can be written without it, nil for none.
func (r ruled) loose() *step {
	if i := slices.IndexFunc(r.steps, func(s step) bool { return s.loose }); i >= 0 {
		return &r.steps[i]
	}
	return nil
}
