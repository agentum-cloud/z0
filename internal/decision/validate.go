// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// checkTable is the check of the inputs and the rows of one table of res.
func checkTable(f *faults, cat App, res model.Resource, t Table, tp string) {
	var inputs []condition.Input
	if t.Inputs != nil {
		var err error
		if inputs, err = condition.ParseInputs(t.Inputs); err != nil {
			outputFaults(f, tp+"/inputs", err)
			return
		}
	}
	for i := range inputs {
		inputs[i].Value.Each(func(v *condition.Value) {
			refuseDate(f, v, fmt.Sprintf("%s/inputs/%d", tp, i))
		})
	}
	for _, rel := range related(inputs) {
		if r, ok := cat.Resources[rel]; !ok {
			f.add(tp+"/inputs", FaultUnknownName, "the app has no resource %q to read", rel)
		} else if r.Private {
			f.add(tp+"/inputs", FaultUnknownName, "the resource %q is Private: no condition reads it", rel)
		}
	}
	if res.Private {
		checkPrivate(f, t, tp)
	}
	decl := declOf(cat, res, inputs)
	if t.Inputs != nil {
		probe, err := condition.ParseNode([]byte(`{"field":"$request.action","eq":"get"}`)) // the inputs are checked once, with a condition that reads none of them
		if err == nil {
			err = probe.Check(decl, inputs...)
		}
		if err != nil {
			outputFaults(f, tp, err)
			return
		}
	}
	for j, r := range t.Rows {
		rp := fmt.Sprintf("%s/rows/%d", tp, j)
		for k, name := range r.Then.Fields {
			if name == "created_by" || name == "updated_by" { // a read may show or hide a stamp; a write never counts one changed (addChanged)
				continue
			}
			if fl, ok := res.Field(name); !ok || fl.Secret || isSystem(name) {
				f.add(fmt.Sprintf("%s/then/fields/%d", rp, k), FaultUnknownName, "%q is no field of %s a row may give", name, t.Resource)
			}
		}
		if r.When != nil {
			checkWhen(f, cat, res, r.When, decl, inputs, rp+"/when")
		}
	}
}

// checkWhen is the check of the condition of one row, at the pointer ptr.
func checkWhen(f *faults, cat App, res model.Resource, when []byte, decl map[string][]condition.Field, inputs []condition.Input, ptr string) {
	c, err := condition.ParseNode(when)
	if err == nil {
		err = c.Check(decl, inputs...)
	}
	if err != nil {
		outputFaults(f, ptr, err)
	}
	c.AtomsAt(ptr, func(a *condition.Node, at string) { checkAtom(f, cat, res, a, at) })
	c.EachValue(func(v *condition.Value) { refuseDate(f, v, ptr) })
	if field, action := readsGenerated(res, inputs, &c); field != "" {
		f.add(ptr, FaultKindMismatch, "%s", generatedFault(field, action))
	}
}

// storedWrites are the writes that build no record before the store: the delete, the erase and the restore judge the stored one.
var storedWrites = []string{string(model.OpDelete), string(model.OpErase), string(model.OpRestore)}

// readsGenerated is the first Generated field of res that the row of condition when reads where it may judge a write, and the first such
// action; field "" for none. The rule judges a write on the record z0 builds, and the database gives a Generated value after it (a generated column,
// a trigger, the fold z0 writes at the store), so such a row would judge a value that is not the one stored. A row reads g when it names g
// bare at its top (in the where of a read a bare name is a field of the rows read), $record.g or $new.g anywhere (a value or an atom's field,
// in a where too), or an input that reads one of them, directly or through an earlier input. $old.g is the stored value, and a row that judges
// no write (actionIs FALSE at each: FALSE, never NULL) reads what is stored. It may refuse more than the law needs, never less.
// Law: Seams.judge_sees_stored
func readsGenerated(res model.Resource, inputs []condition.Input, when *condition.Node) (field, action string) {
	gen := map[string]bool{}
	for _, fl := range res.Fields {
		if fl.Generated {
			gen[fl.Name] = true
		}
	}
	if len(gen) == 0 {
		return "", ""
	}
	for _, o := range model.Catalogue(res) { // the writes: create, update, patch, each action, activate, regenerate; a read (get, list, evaluate) changes nothing
		if may, _ := actionIs(when, o.Name); may && o.Effect != model.EffectRead && !slices.Contains(storedWrites, o.Name) {
			action = o.Name
			break
		}
	}
	if action == "" {
		return "", ""
	}
	marked := map[string]string{} // the Generated field each input reads
	read := func(name string, top bool) string {
		rest, bound := strings.CutPrefix(name, "$")
		slot, f, _ := strings.Cut(rest, ".")
		switch {
		case !bound && top && gen[name]:
			return name
		case bound && (slot == condition.RecordSlot || slot == "new") && gen[f]:
			return f
		case bound && slot == condition.InputSlot:
			return marked[f]
		}
		return ""
	}
	for _, in := range inputs {
		eachValueName(in.Value, func(name string, top bool) { marked[in.Name] = cmp.Or(marked[in.Name], read(name, top)) })
	}
	eachName(*when, func(name string, top bool) { field = cmp.Or(field, read(name, top)) })
	return field, action // with no field the action says nothing: a caller reads the field
}

// generatedFault is the detail of a row readsGenerated finds.
func generatedFault(field, action string) string {
	return fmt.Sprintf("the row may judge a %s and reads %s, a Generated field: the database gives its value after the rule judges the write, so "+
		"the row would judge a value that is not the one stored; read $old.%s, the stored value, or name the actions the row judges (get and list read what is stored)",
		action, field, field)
}

// Each bare field belongs to the outer record only outside the where of a read.
func eachName(n condition.Node, fn func(name string, top bool)) {
	n.Reads("", func(site condition.ReadSite) { fn(site.Name, site.Top) })
}

func eachValueName(v condition.Value, fn func(name string, top bool)) {
	v.Reads("", func(site condition.ReadSite) { fn(site.Name, site.Top) })
}

// declOf is what a row of a table of res reads, as its check declares it: the slots of a request, and the resources the inputs read.
func declOf(cat App, res model.Resource, inputs []condition.Input) map[string][]condition.Field {
	decl := map[string][]condition.Field{}
	for name, s := range withRelated(Facts{}.env(res), cat, inputs).Slots {
		decl[name] = s.Fields
	}
	decl["request"] = slices.DeleteFunc(slices.Clone(decl["request"]), func(fi condition.Field) bool { return fi.Name == handlerRef })
	return decl
}

// checkPrivate refuses in the table t of a Private resource everything a row could read of a record: an input (a read of any table: an
// aggregate, values, a path), a field a row gives, and in a when any name but the principal's and the request's ($actor.*, $request.* but
// $request.writers, which are the record's): a field of the record, $record.*, $old.*, $new.*, $input.*. Its rows then answer one value for
// every record (FieldBlind), so the cascade asks them once for all its children. The actions a row may name are the delete and the erase
// (model.Resource.Actions), so a get or a list row is refused as no value of $request.action.
// Law: SetWrite.privateKid_of_fieldBlind
func checkPrivate(f *faults, t Table, tp string) {
	if t.Inputs != nil {
		f.add(tp+"/inputs", FaultKindMismatch, "the table of %s, a Private resource, reads nothing: no input", t.Resource)
	}
	for j, r := range t.Rows {
		rp := fmt.Sprintf("%s/rows/%d", tp, j)
		if len(r.Then.Fields) > 0 {
			f.add(rp+"/then/fields", FaultKindMismatch, "the table of %s, a Private resource, gives no field: none of its records is shown", t.Resource)
		}
		if r.When == nil {
			continue
		}
		c, err := condition.ParseNode(r.When)
		if err != nil {
			continue // checkTable reports it
		}
		var bad []string
		c.Atoms(func(a *condition.Node) {
			if !ofRequest(a.Field) {
				bad = append(bad, a.Field)
			}
		})
		c.EachValue(func(v *condition.Value) {
			switch {
			case v.Kind == condition.Ref && !ofRequest(v.RefText()):
				bad = append(bad, v.RefText())
			case v.Kind == condition.Aggregate || v.Kind == condition.Values || v.Kind == condition.Path:
				bad = append(bad, v.Fn)
			}
		})
		if len(bad) > 0 {
			f.add(rp+"/when", FaultKindMismatch, "the table of %s, a Private resource, reads the principal and the request alone, not %s", t.Resource, strings.Join(slices.Compact(bad), ", "))
		}
	}
}

// ofRequest says name is of the principal or of the request, and of no record: all that a row of a Private resource reads.
func ofRequest(name string) bool {
	return (strings.HasPrefix(name, "$actor.") || strings.HasPrefix(name, "$request.")) && name != "$request.writers"
}

// refuseDate refuses the function date in a table: a flow's when, end, criteria and until take it, a permission table
// does not.
func refuseDate(f *faults, v *condition.Value, ptr string) {
	if v.Kind == condition.Call && v.Fn == condition.FnDate {
		f.add(ptr, FaultKindMismatch, "%s is no function of a permission table: it is computed by Go alone", condition.FnDate)
	}
}

// A Warning is what a save says of a table it keeps: the shape of a fault, its Field a JSON Pointer. A version holds them in "warnings".
type Warning struct {
	Code   string   `json:"code"`
	Field  string   `json:"field"`
	Detail string   `json:"detail"`
	By     []string `json:"by,omitempty"`
}

// checkReads finds the reads of the inputs (an aggregate or values; a path is narrowed by its walk) that no index narrows, by
// [model.Resource.Narrowed], the function the store narrows the read by: a correlated one (it names the record judged, so it runs once for each
// record) is a fault, another (it runs once a request) a warning, both [condition.FaultUnindexedRead]. It also
// returns the inputs a List binds: a values or a path that names no record judged.
func checkReads(f *faults, cat App, judged model.Resource, raw []byte, tp string) (warns []Warning, lists map[string]bool) {
	if raw == nil {
		return nil, nil
	}
	inputs, err := ParseInputs(raw)
	if err != nil {
		return nil, nil // reported by checkTable
	}
	correlated, lists := map[string]bool{}, map[string]bool{}
	for i, in := range inputs {
		v := in.Value
		correlated[in.Name] = reads(v, correlated)
		lists[in.Name] = !correlated[in.Name] && (v.Kind == condition.Values || v.Kind == condition.Path)
		v.Walk(fmt.Sprintf("%s/inputs/%d/value", tp, i), func(x *condition.Value, at string) {
			if x.Kind == condition.Path && x.Key != "" && !joinPair(cat.Resources[x.Resource], x.Key, x.Field) {
				edge := func(s string) string { return strings.TrimSuffix(s, "_id") }
				f.add(fmt.Sprintf("%s/inputs/%d", tp, i), FaultKindMismatch, "a path with a key walks a resource that declares the unique pair of its "+
					"key and edge, which a write keeps within the depth of a walk: declare z0.Unique(%q, %q) in Indexes() of %s",
					edge(x.Key), edge(x.Field), x.Resource)
			}
			v := *x
			if v.Kind != condition.Aggregate && v.Kind != condition.Values {
				return
			}
			res := cat.Resources[v.Resource]
			ws, field := whereOf(v.Where, judged, inputs[:i])
			if res.Narrowed(ws) {
				return
			}
			p, ofEach := strings.TrimSuffix(at, "/value"), reads(v, correlated) // (the read, not the input around it)
			detail := fmt.Sprintf("the read of %s by %s finds its records by no index: declare one, z0.Fields(%q) in Indexes() of %s", v.Resource, field, field, v.Resource)
			if i := slices.IndexFunc(ws, func(w model.Where) bool { return res.Indexed(w.Field) }); i >= 0 { // it is there, and another one would not help
				// (short: an answer cuts a long detail)
				detail = fmt.Sprintf("the read of %s by %s finds its records by no index: %s leads one, but %s does not narrow, `eq` to a value or to a field of the record does",
					v.Resource, ws[i].Field, ws[i].Field, comparison(ws[i]))
				if j := slices.IndexFunc(ws, func(w model.Where) bool { _, ok := model.Narrow(w); return ok }); j >= 0 { // (Narrowed was false, so its field leads none)
					detail += fmt.Sprintf("; with z0.Fields(%q) in Indexes() of %s, %s does", ws[j].Field, v.Resource, ws[j].Field)
				}
				if ofEach {
					detail += "; or list by who asks first, then count by a field of the record with `eq` (docs/policy-reference.md, \"A list by who asks, then the count\")"
				}
			}
			if ofEach {
				f.add(p, condition.FaultUnindexedRead, "%s; it names the record judged, so it would run once for each record", detail)
				return
			}
			warns = append(warns, Warning{condition.FaultUnindexedRead, p, detail + "; it reads no record judged, so it runs once a request", nil})
		})
	}
	return warns, lists
}

// FaultNullUnguarded is a comparison of a field that can be empty that nothing beside it decides for NULL. It is never refused (a NULL
// never lifts a deny row: a row that cannot be computed refuses), but the access it loses goes without notice, so the save warns.
const FaultNullUnguarded = "null_unguarded"

// checkNulls warns null_unguarded once for each deny row and each where of a read that compares a field that can be NULL ([nullable]; in
// a where also a `$record.f` ref) with anything but `eq null` or `ne null`, where no sibling decides it: `F ne null` in an all around it
// (FALSE), `F eq null` in an any (TRUE). An allow row is never warned. The text of a where a deny row reads says that `ne null` there
// leaves the empty records out and may lift the deny.
func checkNulls(cat App, res model.Resource, t Table) (warns []Warning) {
	var inputs []condition.Input
	if t.Inputs != nil {
		inputs, _ = ParseInputs(t.Inputs) // a fault is reported by checkTable
	}
	denied := map[string]bool{} // the inputs a deny row reads, and the inputs they read
	mark := func(v *condition.Value) {
		if v.Kind == condition.Ref && v.Slot == condition.InputSlot {
			denied[v.Field] = true
		}
	}
	inRow := func(name string) bool {
		name = strings.TrimPrefix(strings.TrimPrefix(name, "$old."), "$new.")
		return !strings.HasPrefix(name, "$") && nullable(res, name)
	}
	for j, r := range t.Rows {
		if r.Then.Effect != deny || r.When == nil {
			continue
		}
		c, err := condition.ParseNode(r.When)
		if err != nil {
			continue
		}
		c.EachValue(mark)
		c.Atoms(func(a *condition.Node) {
			if in, ok := strings.CutPrefix(a.Field, "$input."); ok {
				denied[in] = true
			}
		})
		if ptr, names := unguarded(c, fmt.Sprintf("/rows/%d/when", j), inRow); ptr != "" {
			warns = append(warns, Warning{FaultNullUnguarded, ptr, fmt.Sprintf("%s can be empty: then the deny row cannot be computed and "+
				"refuses, and the access is lost without notice; if that is not meant, decide the empty case beside it (`eq null` in an any, "+
				"or `ne null` in an all, which lets the empty records through)", strings.Join(names, ", ")), nil})
		}
	}
	for i := len(inputs) - 1; i >= 0; i-- {
		if denied[inputs[i].Name] {
			inputs[i].Value.Each(mark)
		}
	}
	for i, in := range inputs {
		in.Value.Walk(fmt.Sprintf("/inputs/%d/value", i), func(v *condition.Value, at string) {
			if v.Kind != condition.Aggregate && v.Kind != condition.Values || v.Where == nil {
				return
			}
			read := cat.Resources[v.Resource]
			inWhere := func(name string) bool {
				if f, ok := strings.CutPrefix(name, "$record."); ok {
					return nullable(res, f)
				}
				return !strings.HasPrefix(name, "$") && nullable(read, name)
			}
			ptr, names := unguarded(*v.Where, at+"/"+v.Fn+"/where", inWhere)
			if ptr == "" {
				return
			}
			detail := fmt.Sprintf("%s can be empty: one record of %s with it empty makes the read not computable, ", strings.Join(names, ", "), v.Resource)
			if denied[in.Name] {
				detail += "and the deny row that reads it refuses every request; a `ne null` here leaves those records out of the read and " +
					"may lift the deny, so decide which the rule means"
			} else {
				detail += "and the allow row that reads it grants nothing; `ne null` beside it in an all leaves those records out"
			}
			warns = append(warns, Warning{FaultNullUnguarded, ptr, detail, nil})
		})
	}
	return warns
}

// The warnings of an atom scan of a row's when ([checkRows]); unknown_handler is refused at save and only a warning at start.
const (
	WarnPersonNotDirect = "person_not_direct"
	WarnHandlerAlone    = "handler_alone"
	WarnUnknownHandler  = "unknown_handler"
)

// checkRows is what an atom scan of each row says, with no analysis of its conjunctions: person_not_direct, an allow row on a high-impact
// action whose when names kind person and no $request.token (a delegation or a run of that person passes it too); handler_alone, an allow
// row that names $request.handler and no $request.action (every Hook of the resources the handler writes runs with it); unknown_handler, a
// $request.handler value of any row that no handler of the app registers (with cat.Handlers nil, a catalogue built for a test, none); and
// unindexed_read, an allow row of a get or a list that tests `F in` a list input (lists, from [checkReads]) where F leads no index: a List binds the
// members, PostgreSQL answers each branch of an OR of such rows by its own index, so that branch reads the table. An index of who wrote a record serves no
// list of ids: the column is read in lower case.
func checkRows(cat App, res model.Resource, t Table, lists map[string]bool) (warns []Warning) {
	var kinds map[string]string
	if t.Inputs != nil {
		inputs, _ := ParseInputs(t.Inputs) // checked
		kinds, _ = condition.InputKinds(declOf(cat, res, inputs), inputs)
	}
	for j, r := range t.Rows {
		c, err := condition.ParseNode(r.When)
		if r.When == nil || err != nil {
			continue
		}
		ptr := fmt.Sprintf("/rows/%d/when", j)
		var person, token, handler, action bool
		var acts, cols, wrote []string
		c.AtomsAt(ptr, func(a *condition.Node, at string) {
			if a.Op == model.In && len(a.Vals) == 1 && a.Vals[0].Kind == condition.Ref && a.Vals[0].Slot == condition.InputSlot &&
				lists[a.Vals[0].Field] && !strings.HasPrefix(a.Field, "$") {
				switch {
				case (a.Field == "created_by" || a.Field == "updated_by") && kinds[a.Vals[0].Field] == "[]ref":
					wrote = append(wrote, a.Field)
				case !res.Indexed(a.Field):
					cols = append(cols, a.Field)
				}
			}
			var lits []string
			for _, v := range a.Vals {
				if v.Kind == condition.Literal && v.Str {
					lits = append(lits, v.Text)
				}
			}
			switch a.Field {
			case "$request.kind":
				person = person || slices.Contains(lits, string(model.KindPerson))
			case "$request.token":
				token = true
			case "$request.action":
				action, acts = true, append(acts, lits...)
			case "$request.handler":
				handler = true
				for i, v := range a.Vals {
					if cat.Handlers != nil && v.Kind == condition.Literal && v.Str && !slices.Contains(cat.Handlers, v.Text) {
						detail := fmt.Sprintf("%q is no value of $request.handler (%s)", v.Text, strings.Join(cat.Handlers, ", "))
						warns = append(warns, Warning{WarnUnknownHandler, a.Operand(at, i), detail, nil})
					}
				}
			}
		})
		if r.Then.Effect != allow {
			continue
		}
		if !action {
			acts = actions(res)
		}
		if slices.Contains(acts, "get") || slices.Contains(acts, "list") {
			for _, col := range cols {
				warns = append(warns, Warning{condition.FaultUnindexedRead, ptr, fmt.Sprintf("the row tests %s in a list that names no record judged, and %s leads no "+
					"index, so that branch of a list reads the table: declare one, z0.Fields(%q) in Indexes() of %s", col, col, col, t.Resource), nil})
			}
			for _, col := range wrote {
				// Law: Intersects.bare_column_exact_iff
				warns = append(warns, Warning{condition.FaultUnindexedRead, ptr, fmt.Sprintf("the row tests %s in a list of ids that names no record judged, and an index of %s does "+
					"not serve that, for it is read in lower case: that branch of a list reads the table, unless you make an index by hand, outside the migrations: CREATE INDEX CONCURRENTLY ON %s (lower(%s)) WHERE %s",
					col, col, res.Table().Name, col, model.LiveSQL), nil})
			}
		}
		if person && !token && slices.ContainsFunc(acts, func(a string) bool { return highImpact(res, a) }) {
			warns = append(warns, Warning{WarnPersonNotDirect, ptr, "the row allows a high-impact action to kind person with no $request.token: " +
				"a delegation or a run of that person passes it too; add {\"field\":\"$request.token\",\"in\":[\"session\",\"access\",\"key\",\"oauth\"]} " +
				"and {\"not\":{\"field\":\"$actor.via\",\"intersects\":{\"ref\":\"$actor.via\"}}} if only the person's own login may", nil})
		}
		if handler && !action {
			warns = append(warns, Warning{WarnHandlerAlone, ptr, "the row names $request.handler and no $request.action: every Hook of the " +
				"resources the handler writes runs with it; name the actions it allows", nil})
		}
	}
	return warns
}

// WarnReadsHidden is a row that reads a field some get or list row of the same table can hide ([checkHidden]).
const WarnReadsHidden = "reads_hidden"

// checkHidden warns reads_hidden for each row of t whose when reads a field that some allow get or list row of t leaves out of its fields
// ([Plan.hides], over every caller): a row that may judge a patch or an update and reads f, $old.f or $new.f tells the principals it judges
// that field's bit with every answer (the write's answer is that row's yes or no, never the value), and a get or list row that lists fields
// and reads one it leaves out gives the bit away through the get. It warns and never refuses (refusing such a table is a product decision);
// a scan of the atoms over any caller, so it may warn too often.
// Law: MaskWrite.write_declassify
func checkHidden(cat App, res model.Resource, t Table) (warns []Warning) {
	p := Compile(cat, res, t)
	if p.Closed != "" || !p.readable() { // no get row, so none that can hide a field
		return nil
	}
	hides := p.hides()
	if len(hides) == 0 {
		return nil
	}
	for j := range p.rows {
		r := &p.rows[j]
		if r.when == nil {
			continue
		}
		write := slices.ContainsFunc([]model.Op{model.OpPatch, model.OpUpdate}, func(op model.Op) bool { may, _ := actionIs(r.when, string(op)); return may })
		get := r.then.Effect == allow && r.then.HasFields && mayRead(r.when)
		var names []string
		r.when.Atoms(func(a *condition.Node) {
			refs := []string{a.Field}
			a.EachValue(func(v *condition.Value) {
				if v.Kind == condition.Ref {
					refs = append(refs, v.RefText())
				}
			})
			for _, ref := range refs {
				name, stored := strings.CutPrefix(ref, "$old.")
				if !stored {
					name, stored = strings.CutPrefix(ref, "$new.")
				}
				switch {
				case strings.HasPrefix(name, "$"), !slices.Contains(hides, name), slices.Contains(names, name):
				case write, get && !stored && !slices.Contains(r.then.Fields, name):
					names = append(names, name)
				}
			}
		})
		if names != nil {
			warns = append(warns, Warning{WarnReadsHidden, fmt.Sprintf("/rows/%d/when", j), fmt.Sprintf("the row reads %s, which a get "+
				"row of this table can hide: every answer of the row tells the principals it judges whether its condition on that field holds",
				strings.Join(names, ", ")), nil})
		}
	}
	return warns
}

// WarnWriteAfterDecided is an allow row that lets a write through at a state no action leads out of ([checkSinks]).
const WarnWriteAfterDecided = "write_after_decided"

// checkSinks warns write_after_decided for each allow row of t that may judge a patch, an update or a delete with no atom on the state f,
// where f is a field of res an action moves from its From: the row then holds at a sink of f, a state some action leads to and none leads
// out of (the deciding state: approved, paid, cancelled), so the write is allowed after the state that decided it. An atom $old.f reads the
// stored state on a write, and so does f (a write is judged on the record it finds as well as on the one it leaves); $new.f does only when f is
// Strict (only an action moves it, so a write leaves it as it is; else a patch moves it). A write is kept when some state field has each sink of
// that field kept by a deny row with such an atom on it that may hold there on that write (one frozen row, or one row
// per sink; a field with no sink freezes nothing), or by one that cannot be false on that write, whatever it reads (no delete at all), and a
// row with a top-level conjunct on $request.handler is the module's code, not a principal's grant: neither warns. An action is no write here: its own From guards
// it, and a free action (prioritize an escalated ticket) is meant to run late. An atom scan, as checkRows is: it never refuses, and a row whose atom
// on f leaves a sink in still saves quiet.
func checkSinks(cat App, res model.Resource, t Table) (warns []Warning) {
	p := Compile(cat, res, t)
	if p.Closed != "" {
		return nil
	}
	states := stateFields(res)
	names := func(f string) []string { // $old.f and f; $new.f only when f is Strict (else a patch moves it)
		if d, _ := res.Field(f); d.Strict {
			return []string{"$old." + f, f, "$new." + f}
		}
		return []string{"$old." + f, f}
	}
	reads := func(r *planRow, f string) (found bool) {
		ns := names(f)
		r.when.Atoms(func(a *condition.Node) { found = found || slices.Contains(ns, a.Field) })
		return found
	}
	handler := func(r *planRow) bool { // a top-level conjunct only: one inside an any or a not leaves the row to other callers
		top := []condition.Node{*r.when}
		if r.when.Op == model.All {
			top = r.when.Subs
		}
		return slices.ContainsFunc(top, func(a condition.Node) bool {
			return a.Field == "$request.handler" && (a.Op == model.Eq || a.Op == model.In)
		})
	}
	writes := []string{string(model.OpPatch), string(model.OpUpdate), string(model.OpDelete)}
	// The deny rows freeze the write w when, for some state field g, each sink of g is kept by one that reads g and may hold there on w, the
	// action and the state read together ($old.status eq new holds at none; one row on paid and one on cancelled hold at both), or by
	// one that cannot be false there, whether or not it reads g.
	// ponytail: a deny on any state field freezes every one; a flag sink (a bill's due) is kept by the deny on its status only through a
	// cross-field invariant the scan cannot see, so asking for a deny on f itself warns there. Narrow it when the lint reads invariants.
	frozen := func(w string) bool {
		return slices.ContainsFunc(states, func(g string) bool {
			sinks := sinksOf(res, g)
			return len(sinks) > 0 && !slices.ContainsFunc(sinks, func(s string) bool { // no sink left open
				is := map[string]string{"$request.action": w}
				for _, n := range names(g) {
					is[n] = s
				}
				return !slices.ContainsFunc(p.rows, func(r planRow) bool {
					may, mayNot := namesAre(r.when, is) // no when: it holds
					return r.then.Effect == deny && may && (!mayNot || reads(&r, g))
				})
			})
		})
	}
	for _, f := range states {
		sinks := sinksOf(res, f)
		if len(sinks) == 0 {
			continue
		}
		for j := range p.rows {
			r := &p.rows[j]
			if r.then.Effect != allow || r.when != nil && (reads(r, f) || handler(r)) {
				continue
			}
			var open []string
			for _, w := range writes {
				if may, _ := actionIs(r.when, w); may && !frozen(w) {
					open = append(open, w)
				}
			}
			if open == nil {
				continue
			}
			ptr := fmt.Sprintf("/rows/%d/when", j)
			if r.when == nil {
				ptr = fmt.Sprintf("/rows/%d", j)
			}
			warns = append(warns, Warning{WarnWriteAfterDecided, ptr, fmt.Sprintf("a write allowed after the deciding state: the row allows %s at %s "+
				"%s, which no action leads out of, and reads no $old.%s; name the states it allows in, {\"field\":\"$old.%s\",\"in\":[...]} (a create "+
				"has no $old: beside it, in an any), or add a deny row on $old.%s", strings.Join(open, ", "), f, strings.Join(sinks, ", "), f, f, f), nil})
		}
	}
	return warns
}

// stateFields are the fields of r an action moves from a From, each once, in the order of the actions.
func stateFields(r model.Resource) (out []string) {
	for _, m := range r.Actions {
		if m.Field != "" && len(m.From) > 0 && !slices.Contains(out, m.Field) {
			out = append(out, m.Field)
		}
	}
	return out
}

// sinksOf are the states of the field f of r that an action leads to and none leads out of: the To of an action on f that no action on f
// has in its From, and that no action on f with Any leaves (Any leaves every state but its To), sorted.
func sinksOf(r model.Resource, f string) (out []string) {
	leaves := func(s string) bool {
		return slices.ContainsFunc(r.Actions, func(m model.Action) bool {
			return m.Field == f && (slices.Contains(m.From, s) || m.Any && m.To != s)
		})
	}
	for _, m := range r.Actions {
		if m.Field == f && m.To != "" && !leaves(m.To) && !slices.Contains(out, m.To) {
			out = append(out, m.To)
		}
	}
	slices.Sort(out)
	return out
}

// highImpact says the action a of r is declared high impact: an action that carries HighImpact, or a delete (and its erase) r lists in HighImpact.
func highImpact(r model.Resource, a string) bool {
	if m, ok := r.ActionByName(a); ok {
		return m.HighImpact
	}
	return (a == string(model.OpDelete) || a == string(model.OpErase)) && slices.Contains(r.HighImpact, model.OpDelete)
}

// unguarded is the pointer of the first atom of n (at ptr) that compares a name null says can be NULL with anything but `eq null` or `ne
// null`, no sibling around it deciding that name, and every such name of n; "" for none.
func unguarded(n condition.Node, ptr string, null func(string) bool) (first string, names []string) {
	var walk func(n condition.Node, ptr string, decided map[string]bool)
	walk = func(n condition.Node, ptr string, decided map[string]bool) {
		if n.Op == model.Not { // opaque: what a sibling decides does not reach inside a negation, and what is decided inside does not come out
			walk(n.Subs[0], ptr+"/not", nil)
			return
		}
		if n.Op == model.All || n.Op == model.Any {
			decides := model.Ne // FALSE decides an all
			if n.Op == model.Any {
				decides = model.Eq // TRUE an any
			}
			inner := map[string]bool{}
			for k := range decided {
				inner[k] = true
			}
			for _, s := range n.Subs {
				if s.Op == decides && isNullTest(s) {
					inner[s.Field] = true
				}
			}
			for k, s := range n.Subs {
				walk(s, fmt.Sprintf("%s/%s/%d", ptr, n.Op, k), inner)
			}
			return
		}
		if isNullTest(n) {
			return
		}
		compared := []string{n.Field}
		for _, v := range n.Vals {
			if v.Kind == condition.Ref && v.Slot == condition.RecordSlot {
				compared = append(compared, v.RefText())
			}
		}
		for _, name := range compared {
			if null(name) && !decided[name] {
				if first == "" {
					first = ptr
				}
				if !slices.Contains(names, name) {
					names = append(names, name)
				}
			}
		}
	}
	walk(n, ptr, nil)
	return first, names
}

// isNullTest says the atom n is `eq null` or `ne null`, which is never NULL.
func isNullTest(n condition.Node) bool {
	return (n.Op == model.Eq || n.Op == model.Ne) && len(n.Vals) == 1 && n.Vals[0].Kind == condition.Nil
}

// nullable says the column name of r can hold NULL: a system column that may, or an Optional field, with a Default or not (a patch can
// still set it to null); only a field that is not Optional (NOT NULL) is never NULL.
func nullable(r model.Resource, name string) bool {
	for _, c := range r.Columns() {
		if c.Name == name {
			return c.Null
		}
	}
	return false
}

// joinPair says r declares the unique pair of the edges key and field, in either order: the pair whose links a write checks for depth
// (engine checkDepth), so the walk of a path with that key stays within K.
func joinPair(r model.Resource, key, field string) bool {
	return slices.ContainsFunc(r.Uniques, func(u model.Unique) bool {
		c, p, ok := r.JoinPair(u.Names)
		return ok && (c == key && p == field || c == field && p == key)
	})
}

// reads says v names the record judged ($record.f, as a value or as the field of an atom of a where) or an input that does: a correlated
// read.
func reads(v condition.Value, correlated map[string]bool) (found bool) {
	eachValueName(v, func(name string, _ bool) {
		slot, f, _ := strings.Cut(strings.TrimPrefix(name, "$"), ".")
		found = found || strings.HasPrefix(name, "$") && (slot == condition.RecordSlot || slot == condition.InputSlot && correlated[f])
	})
	return found
}

// whereOf is the top-level conjuncts of a where in the shape the binder gives them, as far as model.Narrow reads it: `field eq v` with v
// a constant (a literal, a reference to the request, the actor or a literal input, a now), a column of the record judged ($record.f), or
// a computed value; field is the first column compared, for the fault. judged is the resource of $record, $old and $new.
func whereOf(n *condition.Node, judged model.Resource, before []condition.Input) (ws []model.Where, field string) {
	if n == nil {
		return nil, "a field"
	}
	conj := []condition.Node{*n}
	if n.Op == model.All {
		conj = n.Subs
	}
	field = "a field"
	for _, a := range conj {
		if a.Op == model.All || a.Op == model.Any || a.Op == model.Not || strings.HasPrefix(a.Field, "$") || len(a.Vals) == 0 {
			continue
		}
		if field == "a field" {
			field = a.Field
		}
		var val any = "constant"
		switch x := a.Vals[0]; {
		case len(a.Vals) > 1: // the list of an `in`, which narrows nothing
		case x.Kind == condition.Nil:
			val = nil
		case x.Kind == condition.Ref && x.Slot == condition.RecordSlot:
			val = &model.Expr{Op: model.ExprOuter, Field: x.Field}
		case x.Kind == condition.Ref && x.Slot == condition.InputSlot:
			for _, in := range before {
				if in.Name == x.Field && in.Value.Kind != condition.Literal {
					val = &model.Expr{Op: model.ExprAgg} // a computed value: not a constant of the bind
				}
			}
		case x.Kind == condition.Arith || x.Kind == condition.Call:
			val = &model.Expr{Op: model.ExprAdd}
		}
		w := model.Where{Field: a.Field, Cmp: a.Op, Value: val}
		if x := a.Vals[0]; (a.Field == "created_by" || a.Field == "updated_by") && x.Kind == condition.Ref && slices.Contains([]string{condition.RecordSlot, "old", "new"}, x.Slot) {
			g, edge := judged.Field(x.Field)
			if w.ByID = x.Field == "id" || edge && g.Type == model.Ref; w.ByID { // who wrote it beside an id: the column is read in lower case
				w.Type = model.String
			}
		}
		ws = append(ws, w)
	}
	return ws, field
}

// comparison is what w is, for the fault of a read that it does not narrow.
func comparison(w model.Where) string {
	switch {
	case w.Cmp != model.Eq:
		return fmt.Sprintf("`%s`", w.Cmp)
	case w.ByID:
		return "`eq` to an id, for who wrote it is read in lower case beside one,"
	case w.Value == nil:
		return "`eq` to null"
	}
	return "`eq` to a value that is worked out"
}

// checkAtom is what the shared check does not know: the closed domains and names of the app. A name outside them would leave a deny row
// that never fires.
func checkAtom(f *faults, cat App, res model.Resource, a *condition.Node, ptr string) {
	field, setValue := a.Field, false
	a.EachValue(func(v *condition.Value) { setValue = setValue || v.Kind == condition.SetVal && v.Fn != "size" })
	if !res.Writers {
		a.Reads(ptr, func(read condition.ReadSite) { // a ref inside a set value too
			if read.Name == "$request.writers" {
				f.add(read.Pointer, FaultUnknownName, "%s keeps no writers", res.Name)
			}
		})
	}
	domain := closedValues(cat, res, field)
	if field == "$request.handler" || domain == nil && field != "$request.scopes" {
		return
	}
	code := FaultBadValue
	if a.Op == "has" || a.Op == "lacks" || a.Op.IsSetCmp() || setValue && (a.Op == model.Eq || a.Op == model.Ne) { // a scope is a name of the app
		code = FaultUnknownName
	}
	var member func(v condition.Value, at string) // the members of a set value are of the field's domain too
	member = func(v condition.Value, at string) {
		if v.Kind == condition.Literal && v.Str && !slices.Contains(domain, v.Text) {
			if as := res.FileOps()[v.Text]; field == "$request.action" && as != nil {
				f.add(at, code, "no request is judged as %q, so the row would never count: the rules are asked about it as %s, name that", v.Text, strings.Join(as, " or "))
			} else {
				f.add(at, code, "%q is no value of %s (%s)", v.Text, field, strings.Join(domain, ", "))
			}
		}
		if v.Kind == condition.SetVal && v.Fn != "size" {
			for i, m := range v.Args {
				member(m, fmt.Sprintf("%s/%s/%d", at, v.Fn, i))
			}
		}
	}
	for i, v := range a.Vals {
		member(v, a.Operand(ptr, i))
	}
}

// How deep a condition of a permission table may nest. The rows are joined under two levels of their own, the deny rows apart from the allow rows, and under one more
// where they list fields ([permitted]); the where of an input is a tree of its own, a level below what reads it (model.Resource.where).
const (
	rowDepth   = model.MaxScopeDepth - 2
	whereDepth = model.MaxScopeDepth - 1
)

// levels is how deep n nests: 0 for a comparison.
func levels(n *condition.Node) (deep int) {
	for i := range n.Subs {
		deep = max(deep, levels(&n.Subs[i]))
	}
	if len(n.Subs) > 0 {
		deep++
	}
	return deep
}

// tooDeep names the input or the row of t that nests deeper than its place takes, the first there is, with how it is written flatter. (The scope of an action is
// refused as one tree, which says of none that it was this one.)
func tooDeep(t Table) (ptr, msg string) {
	if t.Inputs != nil {
		inputs, _ := condition.ParseInputs(t.Inputs) // checked
		for i, in := range inputs {
			deep := 0
			in.Value.Each(func(v *condition.Value) {
				if v.Where != nil {
					deep = max(deep, levels(v.Where))
				}
			})
			if deep > whereDepth {
				return fmt.Sprintf("/inputs/%d/value", i), fmt.Sprintf("the where of the input %q nests %d deep, and it may nest at most %d: %s", in.Name, deep, whereDepth, condition.Flatter)
			}
		}
	}
	for i, r := range t.Rows {
		if r.When == nil {
			continue
		}
		n, _ := condition.ParseNode(r.When) // checked
		most, how, name := rowDepth, `, as {"all": [<a>, {"any": [<b>, <c>]}]}`, fmt.Sprintf("the row %q", r.Key)
		if r.Then.HasFields {
			most, how, name = rowDepth-1, "", name+", which lists fields,"
		}
		if deep := levels(&n); deep > most {
			return fmt.Sprintf("/rows/%d/when", i), fmt.Sprintf("the when of %s nests %d deep, and it may nest at most %d%s: %s; what needs more is two rows", name, deep, most, how, condition.Flatter)
		}
	}
	return "/rows", "the rows that list fields are joined deeper than a rule may nest: give fewer rows a list of fields"
}

// boundsFault says why core refuses the scope of an action of res at its worst ([Plan.Worst]), and where: the row or the input that nests too deep, else the rows,
// with the action; or "": what saves is never refused at run time for its size. Every action of the closed domain is counted: the operations, the declared actions and the scope actions.
func boundsFault(p *Plan, t Table) (ptr, msg string) {
	res := p.res
	if p.Closed != "" {
		return "/rows", p.Closed
	}
	for _, a := range actions(res) {
		if _, _, err := p.Worst(a); err != nil {
			if errors.Is(err, model.ErrTooNested) {
				return tooDeep(t)
			}
			return "/rows", fmt.Sprintf("the action %s: %v. For a row per person, keep the limit in a record and let one row read it", a, err)
		}
	}
	return "", ""
}

// FieldsOf lists the fields of r as a condition reads them: its vocabulary (the system columns, then the declared fields and the edges;
// a JSON field with its kind and no comparison), and last the Secrets, each marked Secret, so a condition that names one is refused as
// secret_field and not as an unknown field.
func FieldsOf(r model.Resource) []condition.Field { return condition.FieldsOf(r) }

// actions are the names a row may test for an action of r: every operation that the rules are asked about by its name (its reads, evaluate, among them).
func actions(r model.Resource) []string {
	out := r.ActionVocab()
	slices.Sort(out)
	return slices.Compact(out)
}

func closedValues(cat App, res model.Resource, field string) []string {
	var domain []string
	switch field {
	case "$request.handler":
		return cat.Handlers
	case "$request.action":
		domain = actions(res)
	case "$request.kind":
		domain = Kinds
	case "$request.token":
		domain = TokenKinds
	case "$request.scopes":
		domain = cat.ScopeNames()
	case "$request.amr": // the methods a module declared (z0.Plugin.LoginMethods); with none an open string: core names no method of a login
		domain = cat.LoginMethods
	}
	return domain
}
