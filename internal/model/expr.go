// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ExprOp is the kind of an Expr.
type ExprOp string

const (
	ExprLit   = ExprOp("lit")   // Value, in the Record form; nil is NULL
	ExprOuter = ExprOp("outer") // Field of the record judged, at any depth of aggregates
	ExprRow   = ExprOp("row")   // Field of the record a where tests (the aggregated one): a column, or WritersField read as the set of ids (WriterIDs)
	ExprAdd   = ExprOp("+")
	ExprSub   = ExprOp("-")
	ExprMul   = ExprOp("*")
	ExprDiv   = ExprOp("/")    // truncated toward zero at 12 places; by zero it cannot be computed
	ExprAgg   = ExprOp("agg")  // Agg of Field over the live records of Resource that satisfy every filter
	ExprFail  = ExprOp("fail") // cannot be computed
	ExprFn    = ExprOp("fn")   // Fn of Args, one of call.go
	// The sets of set.go, read on the two sides of Intersects, Subset, Superset, SetEq and SetNe; ExprSize is a number.
	ExprSet   = ExprOp("set")          // the texts of Args, a set among them flattened: one NULL makes it NULL
	ExprChain = ExprOp("chain")        // Args[0], a text, read as the ids of a chain (ViaSep between them)
	ExprUnion = ExprOp("union")        // Args[0] ∪ Args[1]
	ExprMeet  = ExprOp("intersection") // Args[0] ∩ Args[1]
	ExprDiff  = ExprOp("difference")   // Args[0] \ Args[1]
	ExprSize  = ExprOp("size")         // the distinct members of Args[0]
	// The two lists, read only on the right of in and not_in and as the Args[0] of a path.
	ExprValues = ExprOp("values") // the non-empty Field of the live records of Resource that satisfy every filter
	ExprPath   = ExprOp("path")   // Args[0] and every ancestor along the edge Field of Resource (every descendant when Down); Key is a join resource's child edge, "" a self edge
)

// DefaultPathDepth is K, the most steps a path walks from its start: an id found K + 1 steps away makes the list not computable.
// The setting z0.policy.path_depth is K of an app.
// Law: Path.pathK_exact
const DefaultPathDepth = 64

// Agg is the function of an aggregate.
type Agg string

const (
	AggCount  = Agg("count")
	AggSum    = Agg("sum")
	AggMin    = Agg("min")
	AggMax    = Agg("max")
	AggMean   = Agg("mean")
	AggMedian = Agg("median")
)

// Aggs are the aggregates a condition may name.
var Aggs = []Agg{AggCount, AggSum, AggMin, AggMax, AggMean, AggMedian}

// Expr is a value computed when a record is judged. It is three-way: a value, NULL, or cannot be computed. A comparison reads "cannot
// be computed" as NULL, but `is_null` and `not_null` of it are unknown, never TRUE. Numbers are exact: a computed one is the text of a
// Decimal. Conds is the where of an aggregate as a rule states it; Resource.Scope turns it into Where.
type Expr struct {
	Op       ExprOp
	Type     Type // of the value; a computed number is a Decimal
	Value    any  // ExprLit
	Field    string
	Key      string  // ExprPath
	Down     bool    // ExprPath: walk the self edge in reverse, to the rows that point at the one reached
	Fn       Fn      // ExprFn
	Args     []*Expr // two, of an arithmetic; the arguments of a function; the from of a path
	Agg      Agg
	Resource string
	Conds    []Cond
	Where    []Where
}

// Closed says e needs no record to be known: a constant, or one that cannot be computed.
func (e *Expr) Closed() bool { return e.Op == ExprLit || e.Op == ExprFail }

// MarshalJSON writes e with keys of its own, for the digest of a cursor: a renamed Go field does not change it.
func (e *Expr) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Op    ExprOp  `json:"expr"`
		Type  string  `json:"type"`
		Value any     `json:"value,omitempty"`
		Field string  `json:"field,omitempty"`
		Key   string  `json:"key,omitempty"`
		Down  bool    `json:"down,omitempty"`
		Fn    Fn      `json:"fn,omitempty"`
		Args  []*Expr `json:"args,omitempty"`
		Agg   Agg     `json:"agg,omitempty"`
		Res   string  `json:"res,omitempty"`
		Where []wire  `json:"where,omitempty"`
	}{e.Op, Types[e.Type].Name, e.Value, e.Field, e.Key, e.Down, e.Fn, e.Args, e.Agg, e.Resource, digestWire(e.Where)})
}

// Canon is the canonical encoding of a checked or bound e: two with one Canon are one value on one record in one snapshot, so an
// aggregate or a list is counted, asked and compiled once for it. "" is never shared: an encoding that would not tell two values apart
// (a string that is not UTF-8 is written as U+FFFD).
func (e *Expr) Canon() string {
	b, err := json.Marshal(e)
	if err != nil || bytes.Contains(b, []byte(`\ufffd`)) || bytes.ContainsRune(b, utf8.RuneError) { // escaped or written, by the version of json
		return ""
	}
	return string(b)
}

// Correlated says e, a checked read, names the record judged, or reads an input that does (the input is in its tree): it runs once per record.
func (e *Expr) Correlated() bool {
	found := false
	WalkExprs([]Where{{Left: e}}, func(x *Expr) bool {
		found = found || x.Op == ExprOuter
		return !found
	})
	return found
}

// Read says e is a read of records: an aggregate or one of the two lists.
func (e *Expr) Read() bool { return e.Op == ExprAgg || e.IsList() }

// WalkExprs calls f on every *Expr of ws, at any depth, each before what is inside it; false skips the inside.
func WalkExprs(ws []Where, f func(*Expr) bool) {
	var expr func(e *Expr)
	var value func(v any)
	expr = func(e *Expr) {
		if e == nil || !f(e) {
			return
		}
		for _, a := range e.Args {
			expr(a)
		}
		WalkExprs(e.Where, f)
	}
	value = func(v any) {
		switch x := v.(type) {
		case *Expr:
			expr(x)
		case []any:
			for _, y := range x {
				value(y)
			}
		}
	}
	for _, w := range ws {
		expr(w.Left)
		value(w.Value)
		WalkExprs(w.Sub, f)
	}
}

// IsList says e is one of the two lists; nil is not.
func (e *Expr) IsList() bool { return e != nil && (e.Op == ExprValues || e.Op == ExprPath) }

// Compute is the value of e, bound (no record in it), for a Store: the from of a path. ok is false when it cannot be computed.
func (e *Expr) Compute(tx Tx) (v any, ok bool, err error) { return e.eval(tx, nil) }

// Numeric says t is a number: an Int or a Decimal, which an expression compares as one.
func Numeric(t Type) bool { return t == Int || t == Decimal }

// number is the exact value of a number in its Record form.
func number(v any) (*big.Rat, bool) {
	switch x := v.(type) {
	case string:
		return new(big.Rat).SetString(x)
	case json.Number:
		return new(big.Rat).SetString(x.String())
	}
	return nil, false
}

// numberText is the text of r, a finite decimal; one longer than a Decimal takes cannot be computed.
// ponytail: PostgreSQL computes on past it; only absurd magnitudes (a chain of multiplications) tell the two apart. docs/policy-reference.md says so,
// postgres/expr_ceiling_test.go pins it; the fix is a length test in the ok of the SQL of * and +.
func numberText(r *big.Rat) (string, bool) {
	if r.Num().BitLen() > 4*MaxDecimalText || r.Denom().BitLen() > 4*MaxDecimalText {
		return "", false
	}
	n, _ := r.FloatPrec()
	s := r.FloatString(n)
	return s, len(s) <= MaxDecimalText
}

var divScale = new(big.Int).Exp(big.NewInt(10), big.NewInt(12), nil)

// divide is x / y truncated toward zero at 12 places; y is not zero.
func divide(x, y *big.Rat) *big.Rat {
	q := new(big.Rat).Quo(x, y)
	n := new(big.Int).Mul(q.Num(), divScale)
	return new(big.Rat).SetFrac(n.Quo(n, q.Denom()), divScale)
}

// Arith is a op b of two numbers in their Record form, nil for NULL: a NULL in gives NULL; ok is false when it cannot be computed,
// as a division by zero cannot, whatever is divided.
func Arith(op ExprOp, a, b any) (v any, ok bool) {
	y, yok := number(b)
	if op == ExprDiv && yok && y.Sign() == 0 {
		return nil, false
	}
	if a == nil || b == nil {
		return nil, true
	}
	x, xok := number(a)
	if !xok || !yok {
		return nil, false
	}
	r := new(big.Rat)
	switch op {
	case ExprAdd:
		r.Add(x, y)
	case ExprSub:
		r.Sub(x, y)
	case ExprMul:
		r.Mul(x, y)
	case ExprDiv:
		r = divide(x, y)
	default:
		return nil, false
	}
	s, ok := numberText(r)
	if !ok {
		return nil, false
	}
	return s, true
}

// Aggregate is the value of g over rows matched records whose field holds vals, the NULLs left out (count reads rows alone). A count
// and a sum of none are 0; any other over no record, and any over a NULL, cannot be computed.
// Law: Cond3.empty_sum_zero
func Aggregate(g Agg, rows int, vals []any) (string, bool) {
	if g == AggCount {
		return strconv.Itoa(rows), true
	}
	if rows == 0 && g != AggSum || len(vals) != rows {
		return "", false
	}
	xs := make([]*big.Rat, len(vals))
	sum := new(big.Rat)
	for i, v := range vals {
		x, ok := number(v)
		if !ok {
			return "", false
		}
		xs[i] = x
		sum.Add(sum, x)
	}
	slices.SortFunc(xs, (*big.Rat).Cmp)
	n := len(xs)
	switch g {
	case AggSum:
		return numberText(sum)
	case AggMin:
		return numberText(xs[0])
	case AggMax:
		return numberText(xs[n-1])
	case AggMean:
		return numberText(divide(sum, big.NewRat(int64(n), 1)))
	case AggMedian:
		m := new(big.Rat).Add(xs[(n-1)/2], xs[n/2])
		return numberText(m.Quo(m, big.NewRat(2, 1)))
	}
	return "", false
}

// eval is the value of e on rec, the record judged; ok is false when it cannot be computed. An aggregate asks tx.
func (e *Expr) eval(tx Tx, rec Record) (v any, ok bool, err error) {
	switch e.Op {
	case ExprLit:
		return e.Value, true, nil
	case ExprFail:
		return nil, false, nil
	case ExprOuter:
		return asNumberText(rec[e.Field]), true, nil
	case ExprRow: // rec is the record the where tests
		switch v := rec[e.Field]; {
		case e.Field == WritersField:
			return WriterIDs(rec), true, nil
		case v == nil && ChainColumn(e.Field): // NULL there is a direct write: the empty chain
			return "", true, nil
		default:
			return asNumberText(v), true, nil
		}
	case ExprAgg:
		if tx == nil {
			return nil, false, errors.New("an aggregate needs the transaction")
		}
		s, ok, err := tx.Aggregate(e.Resource, e.Agg, e.Field, bindRecord(e.Where, rec))
		if err != nil || !ok {
			return nil, false, err
		}
		return s, true, nil
	case ExprAdd, ExprSub, ExprMul, ExprDiv:
		if len(e.Args) != 2 {
			return nil, false, fmt.Errorf("%q takes two values", e.Op)
		}
		a, aok, err := e.Args[0].eval(tx, rec)
		if err != nil {
			return nil, false, err
		}
		b, bok, err := e.Args[1].eval(tx, rec)
		if err != nil || !aok || !bok {
			return nil, false, err
		}
		v, ok = Arith(e.Op, a, b)
		return v, ok, nil
	case ExprFn:
		vals, computed := make([]any, len(e.Args)), true
		for i, a := range e.Args {
			x, aok, err := a.eval(tx, rec)
			if err != nil {
				return nil, false, err
			}
			vals[i], computed = x, computed && aok
		}
		if !computed {
			return nil, false, nil
		}
		v, ok = Call(e.Fn, vals)
		return v, ok, nil
	case ExprSet, ExprChain, ExprUnion, ExprMeet, ExprDiff, ExprSize:
		vals, computed := make([]any, len(e.Args)), true
		for i, a := range e.Args {
			x, aok, err := a.eval(tx, rec)
			if err != nil {
				return nil, false, err
			}
			vals[i], computed = x, computed && aok
		}
		if !computed {
			return nil, false, nil
		}
		return setValue(e.Op, vals), true, nil
	}
	return nil, false, fmt.Errorf("cannot compute %q", e.Op)
}

// asNumberText is v with a json.Number (an Int) as the text a computed number has, so both compare as Decimals.
func asNumberText(v any) any {
	if n, ok := v.(json.Number); ok {
		return n.String()
	}
	return v
}

// HasExpr says the value of a Where or a Cond, alone or a list, holds an *Expr.
func HasExpr(v any) bool {
	switch x := v.(type) {
	case *Expr:
		return true
	case []any:
		return slices.ContainsFunc(x, HasExpr)
	}
	return false
}

// evalExpr is Eval of a comparison with an expression on either side: both sides are computed (one that cannot be is NULL, but is_null
// and not_null of it are unknown), and the comparison of the two is the ordinary one.
func evalExpr(tx Tx, f Where, rec Record) (Tri, error) {
	left, ok := rec[f.Field], true
	var err error
	if f.Left != nil {
		if left, ok, err = f.Left.eval(tx, rec); err != nil {
			return TriFalse, err
		}
	}
	if f.Cmp == IsNull || f.Cmp == NotNull {
		if !ok {
			return TriUnknown, nil
		}
		return triOf((left == nil) == (f.Cmp == IsNull)), nil
	}
	value := func(x any) (any, error) {
		e, isExpr := x.(*Expr)
		if !isExpr {
			return asNumberText(x), nil
		}
		v, _, err := e.eval(tx, rec)
		return v, err
	}
	var want any
	if e, isExpr := f.Value.(*Expr); isExpr && e.IsList() {
		// a list that cannot be computed is never the empty one; the members hold no NULL, and over none the left is not read
		if tx == nil {
			return TriFalse, errors.New("a list needs the transaction")
		}
		members, ok, err := tx.Members(bindRecord([]Where{{Value: e}}, rec)[0].Value.(*Expr))
		if err != nil {
			return TriFalse, err
		}
		if !ok {
			return TriUnknown, nil
		}
		out := make([]any, len(members))
		for i, x := range members {
			out[i] = asNumberText(x)
		}
		want = out
	} else if list, isList := f.Value.([]any); isList {
		out := make([]any, len(list))
		for i, x := range list {
			if out[i], err = value(x); err != nil {
				return TriFalse, err
			}
		}
		want = out
	} else if want, err = value(f.Value); err != nil {
		return TriFalse, err
	}
	if f.ByID { // both sides texts, in lower case: that of an id is the id's, and that of a name that is no id is no id's
		// Law: Intersects.stamp_in_judge
		left, f.Type = lower(left), String
		if list, isList := want.([]any); isList {
			for i, x := range list {
				list[i] = lower(x) // want is a list of this function's own
			}
		}
	}
	if f.Cmp.IsSetCmp() {
		if !ok {
			return TriUnknown, nil
		}
		return SetCmp(f.Cmp, SetOf(left), SetOf(want)), nil
	}
	return Eval(nil, Where{Field: "left", Type: f.Type, Cmp: f.Cmp, Value: want}, Record{"left": asNumberText(left)})
}

// lower is a text in lower case; anything else as it is.
func lower(v any) any {
	if s, ok := v.(string); ok {
		return strings.ToLower(s)
	}
	return v
}

// bindRecord is ws with every ExprOuter, at any depth, turned into the value rec holds: what a Store asked about other records gets.
func bindRecord(ws []Where, rec Record) []Where {
	var expr func(e *Expr) *Expr
	expr = func(e *Expr) *Expr {
		if e == nil {
			return nil
		}
		if e.Op == ExprOuter {
			return &Expr{Op: ExprLit, Type: e.Type, Value: asNumberText(rec[e.Field])}
		}
		out := *e
		if e.Args != nil {
			out.Args = make([]*Expr, len(e.Args))
			for i, a := range e.Args {
				out.Args[i] = expr(a)
			}
		}
		out.Where = bindRecord(e.Where, rec)
		return &out
	}
	var value func(v any) any
	value = func(v any) any {
		switch x := v.(type) {
		case *Expr:
			return expr(x)
		case []any:
			out := make([]any, len(x))
			for i, y := range x {
				out[i] = value(y)
			}
			return out
		}
		return v
	}
	if ws == nil {
		return nil
	}
	out := make([]Where, len(ws))
	for i, w := range ws {
		w.Left, w.Value, w.Sub = expr(w.Left), value(w.Value), bindRecord(w.Sub, rec)
		out[i] = w
	}
	return out
}

// CondExpr is a comparison with an expression on either side: left is the expression tested, or nil to test field; each of vals is an
// *Expr (none for is_null and not_null).
func CondExpr(field string, left *Expr, op Cmp, vals ...any) Cond {
	return Cond{field: field, left: left, op: op, vals: slices.Clone(vals)}
}

// CondByID is CondExpr; with byID, an in or a not_in that compares who wrote a record with ids ([Where.ByID]).
func CondByID(field string, left *Expr, op Cmp, byID bool, vals ...any) Cond {
	c := CondExpr(field, left, op, vals...)
	c.byID = byID
	return c
}

// exprAtom is Scope of a CondExpr.
func (r Resource) exprAtom(c Cond, size *scopeSize) (Where, error) {
	w := Where{Cmp: c.op, ByID: c.byID}
	base, _ := c.op.Base()
	info, isRow := Cmps[base]
	if !isRow && c.op != IsNull && c.op != NotNull && !c.op.IsSetCmp() {
		return w, fmt.Errorf("the scope of %s compares an expression by %q", r.Name, c.op)
	}
	var types []Type // of the sides that have one
	var leftType Type
	if c.left == nil {
		t, err := r.fieldCmp(c.field, c.op)
		if err != nil {
			return w, err
		}
		w.Field, leftType, types = c.field, t, append(types, t)
	} else {
		left, err := r.expr(c.left, size)
		if err != nil {
			return w, err
		}
		w.Left, leftType = left, left.Type
		if left.typed() {
			types = append(types, left.Type)
		}
	}
	// the right of an in is a list of values, or ONE list expression
	var list bool
	if info.List && len(c.vals) == 1 {
		e, _ := c.vals[0].(*Expr)
		list = e.IsList()
	}
	vals := make([]any, len(c.vals))
	for i, v := range c.vals {
		e, ok := v.(*Expr)
		if !ok {
			return w, fmt.Errorf("the scope of %s mixes a constant %v with expressions", r.Name, v)
		}
		read := r.expr
		if list {
			read = size.root.list
		}
		x, err := read(e, size)
		if err != nil {
			return w, err
		}
		if x.typed() {
			types = append(types, x.Type)
		}
		vals[i] = x
	}
	// a set is compared with a set by a set comparison, and by nothing else: a set where a scalar stands is a mistake of the rule
	if sets := w.Left.IsSet() || slices.ContainsFunc(vals, func(v any) bool { return v.(*Expr).IsSet() }); sets != c.op.IsSetCmp() ||
		c.op.IsSetCmp() && (!w.Left.IsSet() || len(vals) != 1 || !vals[0].(*Expr).IsSet() && vals[0].(*Expr).Op != ExprFail) { // a NULL set is no value: ExprFail
		return w, fmt.Errorf("the scope of %s compares %q with a set on one side and not on the other", r.Name, c.op)
	}
	w.Type = String
	if c.byID {
		other, pair := map[Type]Type{String: Ref, Ref: String}[leftType]
		if !pair || !info.List || slices.ContainsFunc(vals, func(v any) bool { e := v.(*Expr); return e.typed() && e.Type != other }) {
			return w, fmt.Errorf("the scope of %s compares who wrote a record with something that is no list of ids", r.Name)
		}
		w.Type, types = leftType, nil
	}
	for i, t := range types {
		if Numeric(t) {
			t = Decimal
		}
		if i == 0 {
			w.Type = t
		} else if t != w.Type {
			return w, fmt.Errorf("the scope of %s compares a %s with a %s", r.Name, Types[w.Type].Name, Types[t].Name)
		}
	}
	if len(types) > 0 && slices.Contains(rangeOps, base) && !ordered(w.Type) {
		return w, fmt.Errorf("the scope of %s asks a %s to be %s a value", r.Name, Types[w.Type].Name, info.Words)
	}
	switch {
	case c.op == IsNull || c.op == NotNull:
	case list:
		w.Value = vals[0]
	case info.List:
		if len(vals) > MaxIn {
			return w, fmt.Errorf("the scope of %s has a list of %d values: at most %d", r.Name, len(vals), MaxIn)
		}
		w.Value = vals
	case len(vals) != 1:
		return w, fmt.Errorf("the scope of %s compares %q with %d values", r.Name, c.op, len(vals))
	default:
		w.Value = vals[0]
	}
	return w, nil
}

// typed says e has a type: a NULL constant and one that cannot be computed fit any.
func (e *Expr) typed() bool { return e.Op != ExprFail && (e.Op != ExprLit || e.Value != nil) }

// expr is e checked against r, the record judged, with the where of an aggregate turned into the filters of a Store. Every node counts
// against the bound of the tree, an aggregate against that of aggregates; an aggregate or a list met again, with all it reads, adds nothing.
func (r Resource) expr(e *Expr, size *scopeSize) (*Expr, error) {
	if e == nil {
		return nil, fmt.Errorf("the scope of %s has no expression", r.Name)
	}
	if e.Op == ExprAgg {
		return size.root.aggregate(e, size)
	}
	if err := size.add(1, 0); err != nil {
		return nil, err
	}
	out := *e
	out.Conds = nil
	switch e.Op {
	case ExprFail:
	case ExprLit:
		if s, ok := e.Value.(string); e.Value != nil && (e.Type == Decimal && (!ok || !validDecimal(s)) || e.Type != Decimal && !Types[e.Type].Check(e.Value)) {
			return nil, fmt.Errorf("the scope has the value %v, which is not %s", e.Value, Types[e.Type].Form)
		}
	case ExprOuter:
		t, err := size.root.fieldCmp(e.Field, Eq)
		if err != nil {
			return nil, err
		}
		if out.Type = t; Numeric(t) {
			out.Type = Decimal
		}
	case ExprRow: // r is the resource whose where this is
		if !size.inWhere {
			return nil, fmt.Errorf("the scope of %s reads a row outside the where of an aggregate: the record judged is read by its field", r.Name)
		}
		if e.Field == WritersField {
			if !r.Writers {
				return nil, fmt.Errorf("the scope reads the writers of %s, which keeps none", r.Name)
			}
			out.Type = String
			break
		}
		t, err := r.fieldCmp(e.Field, Eq)
		if err != nil {
			return nil, err
		}
		if out.Type = t; Numeric(t) {
			out.Type = Decimal
		}
	case ExprAdd, ExprSub, ExprMul, ExprDiv:
		if len(e.Args) != 2 {
			return nil, fmt.Errorf("the scope of %s has a %q that does not take two values", r.Name, e.Op)
		}
		out.Type, out.Args = Decimal, make([]*Expr, 2)
		for i, a := range e.Args {
			x, err := r.expr(a, size)
			if err != nil {
				return nil, err
			}
			if x.typed() && !Numeric(x.Type) {
				return nil, fmt.Errorf("the scope of %s computes with a %s", r.Name, Types[x.Type].Name)
			}
			out.Args[i] = x
		}
	case ExprFn:
		sig, known := fnSigs[e.Fn]
		if !known || len(e.Args) != len(sig.in) {
			return nil, fmt.Errorf("the scope of %s has a function %q that does not take %d values", r.Name, e.Fn, len(e.Args))
		}
		out.Type, out.Args = sig.out, make([]*Expr, len(e.Args))
		for i, a := range e.Args {
			x, err := r.expr(a, size)
			if err != nil {
				return nil, err
			}
			if x.typed() && (sig.in[i] == String && x.Type != String || sig.in[i] != String && !Numeric(x.Type)) {
				return nil, fmt.Errorf("the scope of %s gives %q a %s", r.Name, e.Fn, Types[x.Type].Name)
			}
			out.Args[i] = x
		}
		if _, ok := out.RoundScale(); e.Fn == FnRound && !ok { // S is written in the rule, so the twin is written once
			return nil, fmt.Errorf("the scope of %s rounds to a place count that is not a whole number from 0 to %d", r.Name, MaxRoundScale)
		}
	case ExprSet, ExprChain, ExprUnion, ExprMeet, ExprDiff, ExprSize:
		want, setIn := 1, false // the arguments: texts (a set among them) for a set and a chain, sets for the three operations and the size
		switch e.Op {
		case ExprUnion, ExprMeet, ExprDiff:
			want, setIn = 2, true
		case ExprSize:
			setIn = true
		case ExprSet:
			want = len(e.Args)
		}
		if len(e.Args) != want {
			return nil, fmt.Errorf("the scope of %s has a %q that does not take %d values", r.Name, e.Op, want)
		}
		if out.Type = String; e.Op == ExprSize {
			out.Type = Decimal
		}
		out.Args = make([]*Expr, len(e.Args))
		for i, a := range e.Args {
			x, err := r.expr(a, size)
			if err != nil {
				return nil, err
			}
			if setIn && !x.IsSet() && x.Op != ExprFail || !setIn && x.typed() && !x.IsSet() && x.Type != String && x.Type != Ref {
				return nil, fmt.Errorf("the scope of %s gives %q a value that is not text or a set", r.Name, e.Op)
			}
			out.Args[i] = x
		}
	default:
		return nil, fmt.Errorf("the scope of %s has an expression %q", r.Name, e.Op)
	}
	return &out, nil
}

// aggregate is expr of an aggregate, r being the record judged.
func (r Resource) aggregate(e *Expr, size *scopeSize) (*Expr, error) {
	return size.once(e, func(own *scopeSize) (*Expr, error) { return r.checkAggregate(e, own) })
}

func (r Resource) checkAggregate(e *Expr, size *scopeSize) (*Expr, error) {
	t, ok := r.Peers[e.Resource]
	if !ok {
		return nil, fmt.Errorf("the scope asks for records of %q, which is not a resource of the app", e.Resource)
	}
	if t.OnOutbox() {
		return nil, fmt.Errorf("the scope asks for records of %q, whose rows are the outbox's: no SERIALIZABLE transaction reads it", e.Resource)
	}
	if err := size.add(1, 0); err != nil {
		return nil, err
	}
	switch {
	case !slices.Contains(Aggs, e.Agg) || (e.Agg == AggCount) != (e.Field == ""):
		return nil, fmt.Errorf("the scope of %s has no aggregate %q of %q", r.Name, e.Agg, e.Field)
	case e.Agg != AggCount:
		ft, err := t.fieldCmp(e.Field, Eq)
		if err != nil {
			return nil, err
		}
		if !Numeric(ft) {
			return nil, fmt.Errorf("the scope asks the %s of %s.%s, which is not a number", e.Agg, t.Name, e.Field)
		}
	}
	where, err := t.where(e.Conds, size)
	if err != nil {
		return nil, err
	}
	return &Expr{Op: ExprAgg, Type: Decimal, Agg: e.Agg, Field: e.Field, Resource: t.Name, Where: where}, nil
}

// where is the where of an aggregate or of values over r: a tree of its own, whose depth starts again and whose nodes and aggregates
// are counted with the rest.
func (r Resource) where(conds []Cond, size *scopeSize) ([]Where, error) {
	was, wasIn := size.deny, size.inWhere
	size.deny, size.inWhere = false, true
	defer func() { size.deny, size.inWhere = was, wasIn }()
	return r.scope(conds, 1, size)
}

// list is expr of a list, which is read in two places only: the right of an in or not_in, and the from of a path. r is the record
// judged. A list counts against the bound of aggregates.
func (r Resource) list(e *Expr, size *scopeSize) (*Expr, error) {
	return size.once(e, func(own *scopeSize) (*Expr, error) { return r.checkList(e, own) })
}

func (r Resource) checkList(e *Expr, size *scopeSize) (*Expr, error) {
	t, ok := r.Peers[e.Resource]
	if !ok {
		return nil, fmt.Errorf("the scope asks for records of %q, which is not a resource of the app", e.Resource)
	}
	if t.OnOutbox() {
		return nil, fmt.Errorf("the scope asks for records of %q, whose rows are the outbox's: no SERIALIZABLE transaction reads it", e.Resource)
	}
	if err := size.add(1, 0); err != nil {
		return nil, err
	}
	if e.Op == ExprValues {
		ft, err := t.fieldCmp(e.Field, Eq)
		if err != nil {
			return nil, err
		}
		if Numeric(ft) {
			ft = Decimal
		}
		where, err := t.where(e.Conds, size)
		if err != nil {
			return nil, err
		}
		return &Expr{Op: ExprValues, Type: ft, Field: e.Field, Resource: t.Name, Where: where}, nil
	}
	// target is the resource the edge name of the walked resource points to
	target := func(name string) (string, error) {
		if _, err := t.fieldCmp(name, Eq); err != nil {
			return "", err
		}
		f, _ := t.Field(name)
		if f.Type != Ref || f.Target == "" {
			return "", fmt.Errorf("the scope walks %s.%s, which is not an edge", t.Name, name)
		}
		return f.Target, nil
	}
	edge, err := target(e.Field)
	if err != nil {
		return nil, err
	}
	child := t.Name // a self edge goes from a row of the resource
	if e.Key != "" {
		if child, err = target(e.Key); err != nil {
			return nil, err
		}
	}
	if edge != child {
		return nil, fmt.Errorf("the scope walks %s.%s, which does not point where the walk starts", t.Name, e.Field)
	}
	if len(e.Args) != 1 || e.Args[0] == nil {
		return nil, fmt.Errorf("the scope of %s has a path with no from", r.Name)
	}
	read := r.expr
	if e.Args[0].IsList() {
		read = r.list
	}
	from, err := read(e.Args[0], size)
	if err != nil {
		return nil, err
	}
	if from.typed() && from.Type != Ref {
		return nil, fmt.Errorf("the scope of %s walks from a %s, not an id", r.Name, Types[from.Type].Name)
	}
	return &Expr{Op: ExprPath, Type: Ref, Resource: t.Name, Key: e.Key, Down: e.Down, Field: e.Field, Args: []*Expr{from}}, nil
}
