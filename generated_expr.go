// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
)

// exprs binds the GeneratedAs and the Check of each field of rs over its own record and compiles them to SQL (GeneratedSQL, FoldFrom,
// CheckSQL). rs is linked: a field is written in place, so every copy of its resource (the peers) holds it. The error of a field is led by
// its place, as every fault of a declaration is.
func exprs(rs []model.Resource, wheres map[string]where) []error {
	var errs []error
	for i := range rs {
		r := rs[i]
		for j := range r.Fields {
			f := &r.Fields[j]
			fault := func(what string, err error) {
				errs = append(errs, wheres[r.Name].at(f.Name, fmt.Sprintf("resource %q: field %q: %s: %v", r.Name, f.Name, what, err)))
			}
			if (f.GeneratedAs != "" || f.CheckExpr != "") && (r.Unstored || r.ReadOnly) { // never compiled, else dropped with the table
				fault("GeneratedAs or Check", errors.New("the resource has no table (Unstored or ReadOnly) to hold the column or the constraint"))
				continue
			}
			if f.GeneratedAs != "" {
				if err := generatedAs(r, f); err != nil {
					fault("GeneratedAs", err)
				}
			}
			if f.CheckExpr != "" {
				if err := check(r, f); err != nil {
					fault("Check", err)
					continue
				}
			}
			if f.Type == model.Decimal && (f.Min != nil || f.Max != nil) && !f.Secret { // a Secret's column is sealed: its bound is the engine's alone; a resource with no table emits no CHECK
				if err := bounds(r, f); err != nil { //mutant:equivalent drop-cond bounds never fails today: its field is r's own and its values whole numbers
					fault("Min or Max", err) //mutant:equivalent drop-call bounds never fails today: its field is r's own and its values whole numbers
				}
			}
		}
	}
	return errs
}

// bounds adds the Min and Max of f, a Decimal field of r, to the CHECK of its table, beside its Check: the engine refuses a body past them
// with the 400 of an Int's bound, and the database refuses a write the module's own SQL makes. numeric compares exactly; NULL passes.
func bounds(r model.Resource, f *model.Field) error {
	var cs []model.Cond
	if f.Min != nil {
		cs = append(cs, model.CondCmp(f.Name, model.Gte, strconv.FormatInt(*f.Min, 10)))
	}
	if f.Max != nil {
		cs = append(cs, model.CondCmp(f.Name, model.Lte, strconv.FormatInt(*f.Max, 10)))
	}
	ws, err := r.Scope(cs)
	if err != nil { //mutant:equivalent drop-cond the field is r's own, so it scopes
		return err
	}
	sql, err := postgres.CheckSQL(r, ws)
	if err != nil { //mutant:equivalent drop-cond a comparison of a scoped numeric column with a whole number always compiles
		return err
	}
	if f.CheckSQL != "" {
		sql = "(" + sql + ") AND (" + f.CheckSQL + ")"
	}
	f.CheckSQL = sql
	return nil
}

// generatedAs binds the GeneratedAs of f, a field of r, and writes its SQL into f, or the field its fold reads.
func generatedAs(r model.Resource, f *model.Field) error {
	v, err := condition.ParseValue([]byte(f.GeneratedAs))
	if err != nil {
		return err
	}
	if v.Fn == condition.FnFold { // a Call: no other value has that name
		return foldOf(r, f, v)
	}
	e, kind, err := condition.RecordValue(v, condition.FieldsOf(r))
	if err != nil {
		return err
	}
	if err := ownFields(r, e); err != nil {
		return err
	}
	number := f.Type == model.Int || f.Type == model.Decimal
	switch { // a value of the grammar always has a kind: a NULL literal is no value of it
	case number != (kind == model.Types[model.Int].Name || kind == model.Types[model.Decimal].Name),
		!number && kind != model.Types[model.String].Name && kind != model.Types[model.Text].Name:
		return fmt.Errorf("it computes a %s, and the field is a %s", kind, model.Types[f.Type].Name)
	case number:
		if s := scale(r, e); s == unbounded || s > f.Scale { // an Int has the Scale 0
			return fmt.Errorf("it computes %s digits after the point and the column keeps %d: PostgreSQL would round the value it stores, so wrap it in round(…, %d)",
				map[bool]string{true: "any number of", false: fmt.Sprint(s)}[s == unbounded], f.Scale, f.Scale)
		}
	}
	f.GeneratedSQL, err = postgres.ColumnSQL(r, e)
	return err
}

// foldOf takes the one form of GeneratedAs that is no SQL, the fold of a String field of r: z0 writes it, as the folded text of a Search field.
func foldOf(r model.Resource, f *model.Field, v condition.Value) error {
	if v.Args[0].Slot != condition.RecordSlot { // the parse gives fold one argument; a literal has no slot
		return fmt.Errorf(`fold has no SQL twin: it stands alone, over one String field, {"fold":[{"ref":"$record.title"}]}`)
	}
	src, ok := r.Field(v.Args[0].Field)
	switch {
	case !ok || src.Type != model.String || src.Secret || src.Generated:
		return fmt.Errorf("fold reads a String field of %s that is not Secret or Generated, not %q", r.Name, v.Args[0].Field)
	case f.Type != model.String && f.Type != model.Text:
		return fmt.Errorf("a fold is a text, and the field is a %s", model.Types[f.Type].Name)
	}
	f.FoldFrom = src.Name
	return nil
}

// ownFields refuses a column of the record that is no field of r a generated value may read: a system column, a hint (z0 writes it
// after), another Generated field (PostgreSQL refuses it). A Secret, a Digest and a JSON or File field the bind refused already.
func ownFields(r model.Resource, e *model.Expr) error {
	if e.Op == model.ExprOuter {
		if fl, ok := r.Field(e.Field); !ok || fl.Generated || fl.Hint != "" {
			return fmt.Errorf("it reads %q, which is a system column, a hint or a Generated field: a generated value reads the fields a write gives", e.Field)
		}
	}
	for _, a := range e.Args {
		if err := ownFields(r, a); err != nil {
			return err
		}
	}
	return nil
}

// scale is the most digits after the point e computes (Seams.generated_scale_exact: what a cast to a column of that scale keeps exactly), -1
// when nothing bounds it (a division). A literal has the places it is written with, a field its column's, + and - the more of two, * the sum,
// round(x, S) S, length 0, abs, min and max those of their arguments.
// Law: Seams.generated_scale_exact
func scale(r model.Resource, e *model.Expr) int {
	at := func(i int) int { return scale(r, e.Args[i]) }
	switch e.Op {
	case model.ExprLit:
		s, _ := e.Value.(string)
		_, places, _ := strings.Cut(s, ".")
		return len(places)
	case model.ExprOuter:
		fl, _ := r.Field(e.Field)
		return fl.Scale // 0 for an Int
	case model.ExprAdd, model.ExprSub:
		return widest(at(0), at(1))
	case model.ExprMul:
		if a, b := at(0), at(1); a >= 0 && b >= 0 {
			return a + b
		}
	case model.ExprFn:
		switch e.Fn {
		case model.FnRound:
			s, _ := e.RoundScale()
			return s
		case model.FnAbs:
			return at(0)
		case model.FnMin, model.FnMax:
			return widest(at(0), at(1))
		case model.FnLength:
			return 0
		}
	case model.ExprFail:
		return 0 // stored NULL
	}
	return unbounded
}

// unbounded is the scale of a value nothing bounds (a division): any negative number says it.
const unbounded = -1 //mutant:equivalent const-swap every negative number is the unbounded scale: scale and widest test the sign alone

// widest is the larger of two scales, unbounded when either is.
func widest(a, b int) int {
	if a < 0 || b < 0 {
		return unbounded
	}
	return max(a, b)
}

// check binds the Check of f, a field of r, and writes its SQL into f.
func check(r model.Resource, f *model.Field) error {
	if r.Private && (f.Pattern != "" || f.Enum != nil) {
		return fmt.Errorf("the table of a Private resource has a check of the Pattern or the Enum of %q already", f.Name)
	}
	n, err := condition.ParseNode([]byte(f.CheckExpr))
	if err != nil {
		return err
	}
	c, err := condition.RecordNode(n, condition.FieldsOf(r))
	if err != nil {
		return err
	}
	if _, constant := model.ConstOf(c); constant {
		return fmt.Errorf("it tests no field of the record")
	}
	ws, scoped := r.Scope([]model.Cond{c}) // a scope refused has no filter, which CheckSQL refuses too
	f.CheckSQL, err = postgres.CheckSQL(r, ws)
	return errors.Join(scoped, err)
}
