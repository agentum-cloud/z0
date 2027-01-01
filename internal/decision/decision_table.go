// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// A table has no row limit. Its document is bounded by [condition.MaxBytes]; the reads of a permission table per action ([Plan.Worst]),
// and those of a value table over all its rows, counted at save ([valueReads]).

const (
	allow, deny = "allow", "deny"
	keyForm     = model.RowKeyForm
)

var keyRe = regexp.MustCompile(keyForm)

// key reads the "key" member: a name of the form of keyRe, new among keys.
func key(o *obj, f *faults, keys map[string]bool) string {
	k := o.str("key", 1, 64)
	_, p, _ := o.get("key")
	switch {
	case k == "":
	case !keyRe.MatchString(k):
		f.add(p, FaultBadValue, "a key is a lower-case letter, then lower-case letters, digits, - and _, at most 64 in all")
	case keys[k]:
		f.add(p, condition.FaultDuplicateKey, "the key %q is used twice here", k)
	}
	keys[k] = true
	return k
}

// The hit policies of a decision table: the first row that matches, or the output value that ranks first.
const (
	hitFirst    = "FIRST"
	hitPriority = "PRIORITY"
)

// A DecisionTable is the table JSON of a decision version. For a permission table (Resource set) the rows are those of [Table];
// for a value table Then is unused and Values holds what row i gives.
type DecisionTable struct {
	Table
	Hit     string
	Params  map[string]string // the inputs the caller gives, by name, with their type; Inputs holds a zero literal in their place
	Outputs []output          // of a value table
	Default map[string]any    // of a value table; nil: none
	Values  []map[string]any
	// Warnings are what the save says of a table it keeps (an uncorrelated read no index narrows); nil for none.
	Warnings []Warning
}

// An output of a value table: a type, or the closed list of values a PRIORITY table ranks, first first.
type output struct {
	Name, Type string
	Values     []string
}

// kindOf is the kind a caller input of the type typ is read as: the name of the type, an id a ref; a kind that is no such type, as it is.
func kindOf(typ string) string {
	if t, ok := model.DecisionParamType(typ); ok {
		return model.Types[t].Name
	}
	return typ
}

// CheckDecisionTable reads the table JSON of a version of a decision and checks it against the catalogue: the permission table of
// resource, or with resource "" a value table. Every fault is in the *[condition.Error].
func CheckDecisionTable(cat App, resource string, data []byte) (DecisionTable, error) {
	if len(data) > condition.MaxBytes { // the largest table: one compile, one cache entry
		var f faults
		f.add("", FaultTooLong, "a table is at most %d bytes, this has %d", condition.MaxBytes, len(data))
		return DecisionTable{}, f.err()
	}
	return checkTableDoc(cat, resource, data, false)
}

// checkSavedTable is CheckDecisionTable of the table of a stored version, whose bytes its save measured: they are not measured again
// (condition.ReadSaved), so a table saved near condition.MaxBytes is computed, whatever its encoding again measures. It keeps the original order semantics. All catalogue checks run,
// so a version that the catalogue no longer takes fails closed.
func checkSavedTable(cat App, resource string, data []byte) (DecisionTable, error) {
	return checkTableDoc(cat, resource, data, true)
}

// checkTableDoc is CheckDecisionTable after the measure of the bytes, with compatibility limited to a previously stored version.
func checkTableDoc(cat App, resource string, data []byte, stored bool) (DecisionTable, error) {
	read := condition.Read
	if stored {
		read = condition.ReadSaved
	}
	var t DecisionTable
	root, faultsRead, ok := read(data)
	f := faults(faultsRead)
	if !ok || len(f) > 0 {
		return t, f.err()
	}
	o := object(&f, root, "")
	if o == nil {
		return t, f.err()
	}
	res := model.Resource{Name: "value table"}
	perm := resource != ""
	if perm {
		var ok bool
		if res, ok = cat.Resources[resource]; !ok {
			f.add("", FaultUnknownName, "the app has no resource %q", resource)
			return t, f.err()
		}
		t.Resource = resource
		t.Hit = o.enum("hit", hitPriority)
	} else {
		t.Hit = o.enum("hit", hitFirst, hitPriority)
	}
	readDecisionInputs(&f, o, &t, perm, stored)
	if perm {
		t.FieldsOutput = readOutputs(&f, o)
		if dv, p, ok := o.get("default"); ok {
			if d := object(&f, dv, p); d != nil {
				d.enum("effect", deny)
				d.done()
			}
		}
	} else {
		readValueOutputs(&f, o, &t)
		if dv, p, ok := o.get("default"); ok {
			t.Default = readValues(&f, dv, p, t.Outputs, false)
		}
	}
	if rv, p, ok := o.get("rows"); !ok {
		f.add(p, FaultRequired, `"rows" is required`)
	} else if rv.Kind != condition.ArrayValue {
		f.add(p, condition.FaultWrongType, "an array is expected, not %s", rv.Kind)
	} else {
		keys := map[string]bool{}
		for i, r := range rv.Elems {
			rp := fmt.Sprintf("%s/%d", p, i)
			if perm {
				t.Rows = append(t.Rows, readRow(&f, r, rp, keys, t.FieldsOutput))
			} else {
				readValueRow(&f, r, rp, keys, &t)
			}
		}
	}
	o.done()
	if len(f) > 0 {
		return t, f.err()
	}
	checkTable(&f, cat, res, t.Table, "")
	if len(f) == 0 {
		reads, lists := checkReads(&f, cat, res, t.Inputs, "")
		t.Warnings = slices.Concat(reads, checkNulls(cat, res, t.Table), checkRows(cat, res, t.Table, lists), checkHidden(cat, res, t.Table),
			checkSinks(cat, res, t.Table))
	}
	if len(f) > 0 {
		return t, f.err()
	}
	if !perm {
		checkOutputs(&f, cat, t)
		if reads, nodes := valueReads(t); reads > model.MaxScopeAggregates || nodes > model.MaxScopeNodes {
			f.add("/rows", FaultTooMany, "the rows and their output terms read core %d times in %d conditions, each with its inputs inlined and the rows "+
				"summed: at most %d reads and %d conditions; an input the caller gives (a type in place of a value) reads nothing, so a table that needs "+
				"more takes what it reads as such an input", reads, nodes, model.MaxScopeAggregates, model.MaxScopeNodes)
		}
		return t, f.err()
	}
	plan := Compile(cat, res, t.Table)
	if ptr, msg := boundsFault(plan, t.Table); msg != "" {
		f.add(ptr, FaultTooMany, "%s", msg)
	} else if !stored {
		t.Warnings = append(t.Warnings, plan.idle(newWork())...)
	}
	return t, f.err()
}

// valueReads is what the rows of a value table make core read, counted at save, since evaluate judges every row as its own statement (one or
// two Reader.List calls, eval.go's triOn) and asks a read shared by rows once per row: for each row, its when and each of its output terms with
// every computed input inlined (a caller input and a fact stay names: the NULLs of Inputs, or NULL facts, would make two reads one), the
// distinct reads of each, nested ones too and correlated or not, and, when it reads anything, its conditions, each copy counted; all summed
// over the rows, with no dedup across trees. It is neither model.Resource.ScopeCount (correlated reads only: a value table judges no record)
// nor Plan.Worst (one union over the rows). The outputs of every row count, though FIRST computes one row's: one rule, as the whens'.
// Law: ValueBounds.value_work_bounded
func valueReads(t DecisionTable) (reads, nodes int) {
	c := readCounter{computed: map[string]readCount{}}
	ins, _ := condition.ParseInputs(t.Inputs) // checked; none when the table has none (nil)
	for _, in := range ins {
		if _, param := t.Params[in.Name]; !param {
			c.computed[in.Name] = c.value(in.Value) // after the inputs before it, as the bind inlines them
		}
	}
	add := func(rc readCount) {
		if len(rc.reads) > 0 {
			reads, nodes = reads+len(rc.reads), capped(nodes+rc.nodes)
		}
	}
	for _, r := range t.Rows {
		n, _ := condition.ParseNode(r.When) // checked; a row with no when (nil) is the zero node, which reads nothing
		add(c.node(n))
	}
	for _, vals := range t.Values { // what each row gives
		for _, o := range vals {
			if term, isTerm := o.(condition.Value); isTerm {
				add(c.value(term))
			}
		}
	}
	return reads, nodes
}

// checkOutputs checks each output term of a row of the value table t as a row's when is checked: it reads the table's inputs (a caller's or a
// computed one) and nothing else, no date (a row's rule), and its kind fits the output's type (wrong_type): an int takes a whole term (no
// division, no fraction), a decimal any number, a string a text, a bool a boolean.
func checkOutputs(f *faults, cat App, t DecisionTable) {
	var inputs []condition.Input
	if t.Inputs != nil {
		inputs, _ = condition.ParseInputs(t.Inputs) // checked by checkTable
	}
	decl := declOf(cat, model.Resource{Name: "value table"}, inputs)
	// Classify each declaration once. Following a reference recursively
	// would double the work at each x+x in a chain of whole inputs.
	integers := make(map[string]bool, len(inputs))
	for name, typ := range t.Params {
		integers[name] = typ == "int"
	}
	for _, in := range inputs {
		if _, param := t.Params[in.Name]; !param {
			integers[in.Name] = whole(in.Value, integers)
		}
	}
	for i, vals := range t.Values {
		for _, out := range t.Outputs {
			term, isTerm := vals[out.Name].(condition.Value)
			if !isTerm {
				continue
			}
			p := fmt.Sprintf("/rows/%d/then/%s", i, model.PointerToken(out.Name))
			term.Each(func(v *condition.Value) {
				refuseDate(f, v, p)
				if v.Kind == condition.Ref && v.Slot != condition.InputSlot {
					f.add(p, FaultKindMismatch, "an output term reads the inputs of the table alone, not %s", v.RefText())
				}
			})
			kind, err := term.Check(decl, inputs...)
			switch {
			case err != nil:
				outputFaults(f, p, err)
			case !fitsOutput(out.Type, kind, whole(term, integers)):
				f.add(p, condition.FaultWrongType, "the term of the output %q computes a %s, not a whole number of an int, a number of a decimal, a text of "+
					"a string or a boolean of a bool, as the output is a %s", out.Name, cmp.Or(kind, "NULL"), out.Type)
			}
		}
	}
}

// fitsOutput says a term of the kind kind, whole or not, is a value of an output of the type typ: a NULL ("") of any.
func fitsOutput(typ, kind string, whole bool) bool {
	number := kind == model.Types[model.Int].Name || kind == model.Types[model.Decimal].Name
	switch typ {
	case "int":
		return kind == "" || number && whole
	case "decimal":
		return kind == "" || number
	}
	return kind == "" || kind == typ
}

// whole says the term v computes a whole number: an integer literal, a caller input of type int, a computed input whose value is whole (a
// count among them), and +, - and * of whole numbers; a division, a fraction and every function may not.
func whole(v condition.Value, integers map[string]bool) bool {
	switch v.Kind {
	case condition.Nil:
		return true
	case condition.Literal:
		return !v.Str && !v.IsBool && !strings.ContainsAny(v.Text, ".eE")
	case condition.Aggregate:
		return model.Agg(v.Fn) == model.AggCount
	case condition.Arith:
		return v.Fn != string(model.ExprDiv) && whole(v.Args[0], integers) && whole(v.Args[1], integers)
	case condition.Ref: // of an input: checkOutputs refuses any other
		return integers[v.Field]
	}
	return false
}

// readCount is one tree of a row with its computed inputs inlined: a key that names it (two equal trees, one key), its distinct reads by key,
// nested ones too, and its conditions (the atoms and the all, any and not, those of the where of each read in it too), each copy counted.
type readCount struct {
	key   string
	reads map[string]struct{}
	nodes int
}

// readCounter counts the trees of one table; computed holds each computed input inlined, by name. An input is counted once and named by its
// key wherever it is used, so a chain of inputs that use the one before twice costs its length, never 2^length.
type readCounter struct {
	computed    map[string]readCount
	compareRows bool // the keys tell rows apart by what they say: an input by what it is, and a number by its value
}

// capped bounds a count of conditions far past model.MaxScopeNodes: inlined copies can multiply.
func capped(n int) int { return min(n, 1<<30) }

// add counts sub inside rc, and writes its key, a digest of a fixed length, in rc's.
func (rc *readCount) add(sub readCount, b *strings.Builder) {
	b.WriteString(sub.key)
	maps.Copy(rc.reads, sub.reads)
	rc.nodes = capped(rc.nodes + sub.nodes)
}

func digest(s string) string { sum := sha256.Sum256([]byte(s)); return hex.EncodeToString(sum[:]) }

// value counts v: a reference to a computed input (only a reference has a slot) is that input inlined; an aggregate, a values and a path
// read is one read.
func (c readCounter) value(v condition.Value) readCount {
	if in, ok := c.computed[v.Field]; ok && v.Slot == condition.InputSlot {
		return in
	}
	out := readCount{reads: map[string]struct{}{}}
	text := v.Text
	if c.compareRows && v.Kind == condition.Literal && !v.Str && !v.IsBool { // 1.50 is 1.5: the row says the same
		if n, ok := versionlife.CanonNumber(text); ok {
			text = n
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "v%d|%q|%t|%t|%t|%q|%q|%q|%d|%t|%q|%q|%q|%q|%t|%d(", v.Kind, text, v.IsBool, v.Bool, v.Str, v.Slot, v.Step, v.Field, v.Dur,
		v.List, v.Typ, v.Fn, v.Resource, v.Key, v.Down, len(v.Args)) // the keys of the args, then that of the where: each is one digest long
	for _, a := range v.Args {
		out.add(c.value(a), &b)
	}
	if v.Where != nil {
		out.add(c.node(*v.Where), &b)
	}
	out.key = digest(b.String())
	if v.Kind == condition.Aggregate || v.Kind == condition.Values || v.Kind == condition.Path {
		out.reads[out.key] = struct{}{}
	}
	return out
}

// node counts n: one condition, its field inlined when it names a computed input, its values and its children.
func (c readCounter) node(n condition.Node) readCount {
	out := readCount{reads: map[string]struct{}{}, nodes: 1}
	var b strings.Builder
	field := n.Field
	if _, ok := c.computed[strings.TrimPrefix(field, "$input.")]; c.compareRows && ok && strings.HasPrefix(field, "$input.") {
		field = "$input."
	}
	fmt.Fprintf(&b, "n%q|%q|%d|%d(", n.Op, field, len(n.Vals), len(n.Subs))
	if name, ok := strings.CutPrefix(n.Field, "$"+condition.InputSlot+"."); ok {
		if in, ok := c.computed[name]; ok {
			out.add(in, &b)
		}
	}
	for _, v := range n.Vals {
		out.add(c.value(v), &b)
	}
	for _, s := range n.Subs {
		out.add(c.node(s), &b)
	}
	out.key = digest(b.String())
	return out
}

// readDecisionInputs reads the inputs: {"name","value"} computed from data as core reads them, or in a value table {"name","type"}
// given by the caller, which is an input whose value is a literal.
func readDecisionInputs(f *faults, o *obj, t *DecisionTable, perm, stored bool) {
	v, p, ok := o.get("inputs")
	if !ok {
		return
	}
	if v.Kind != condition.ArrayValue {
		f.add(p, condition.FaultWrongType, "an array is expected, not %s", v.Kind)
		return
	}
	list := []any{}
	for i, e := range v.Elems {
		m, _ := anyOf(e).(map[string]any)
		if _, typed := m["type"]; !typed {
			list = append(list, anyOf(e))
			continue
		}
		eo := object(f, e, fmt.Sprintf("%s/%d", p, i))
		name := eo.str("name", 1, 63)
		typ := eo.enum("type", model.DecisionParams()...)
		eo.done()
		if perm {
			f.add(eo.ptr, FaultBadValue, "a permission table takes no input from the caller: a request has none to give")
		}
		if t.Params == nil {
			t.Params = map[string]string{}
		}
		t.Params[name] = typ
		list = append(list, map[string]any{"name": name, "type": kindOf(typ)})
	}
	if len(list) == 0 {
		return
	}
	b, _ := json.Marshal(list) // a decoded value marshals
	in, err := condition.ParseInputs(b)
	if err != nil {
		outputFaults(f, p, err)
		return
	}
	if !stored {
		checkInputOrder(f, in)
	}
	t.Inputs, _ = json.Marshal(in)
}

func readValueOutputs(f *faults, o *obj, t *DecisionTable) {
	v, p, ok := o.get("outputs")
	if !ok || v.Kind != condition.ArrayValue || len(v.Elems) == 0 || len(v.Elems) > 16 {
		f.add(p, FaultBadValue, `"outputs" is a list of 1 to 16 outputs`)
		return
	}
	names := map[string]bool{}
	for i, e := range v.Elems {
		eo := object(f, e, fmt.Sprintf("%s/%d", p, i))
		if eo == nil {
			continue
		}
		out := output{Name: eo.str("name", 1, 63)}
		if names[out.Name] {
			f.add(eo.ptr, condition.FaultDuplicateKey, "the output %q is declared twice", out.Name)
		}
		names[out.Name] = true
		if values, has := eo.strs("values", false, 64, 63); has {
			out.Type, out.Values = "string", values
		} else {
			out.Type = eo.enum("type", "int", "decimal", "string", "bool")
		}
		eo.done()
		t.Outputs = append(t.Outputs, out)
	}
	// ponytail: PRIORITY ranks one output; DMN's ranking over several is for when a table needs it.
	if t.Hit == hitPriority && (len(t.Outputs) != 1 || len(t.Outputs[0].Values) == 0) {
		f.add(p, FaultBadValue, `a PRIORITY table has one output, with "values" in the order they rank`)
	}
}

// readValues reads what a row or the default gives: for every output a literal of its kind, or, in a row (terms) and for an output with no closed
// list of values, a term of the table's inputs (an object: the save checks its kind once the inputs are read, checkOutputs), and nothing else.
func readValues(f *faults, v condition.JSON, ptr string, outputs []output, terms bool) map[string]any {
	o := object(f, v, ptr)
	if o == nil {
		return nil
	}
	got := map[string]any{}
	for _, out := range outputs {
		e, p, ok := o.get(out.Name)
		if !ok {
			f.add(p, FaultRequired, "a value for %q is required", out.Name)
			continue
		}
		if e.Kind == condition.ObjectValue && terms && out.Values == nil {
			term, err := condition.ParseValue(bytesOf(e))
			if err != nil {
				outputFaults(f, p, err)
			}
			got[out.Name] = term
			continue
		}
		fits := false
		switch out.Type {
		case "int":
			_, err := json.Number(e.Str).Int64()
			fits = e.Kind == condition.NumberValue && err == nil
		case "decimal":
			fits = e.Kind == condition.NumberValue
		case "bool":
			fits = e.Kind == condition.BoolValue
		case "string":
			fits = e.Kind == condition.StringValue && (out.Values == nil || slices.Contains(out.Values, e.Str))
		}
		switch {
		case fits:
		case e.Kind == condition.ObjectValue && terms: // an output with a closed list takes one of its values, never a term (ValueOut)
			f.add(p, condition.FaultWrongType, "the output %q takes one of its values, no term", out.Name)
		default:
			f.add(p, FaultBadValue, "no value of the output %q", out.Name)
		}
		got[out.Name] = anyOf(e)
	}
	o.done()
	return got
}

func readValueRow(f *faults, v condition.JSON, ptr string, keys map[string]bool, t *DecisionTable) {
	o := object(f, v, ptr)
	if o == nil {
		return
	}
	r := readWhen(f, o, keys)
	var values map[string]any
	if tv, p, ok := o.get("then"); !ok {
		f.add(p, FaultRequired, `"then" is required`)
	} else {
		values = readValues(f, tv, p, t.Outputs, true)
	}
	o.done()
	t.Rows, t.Values = append(t.Rows, r), append(t.Values, values)
}
