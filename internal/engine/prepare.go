// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/agentum-cloud/z0/internal/model"
)

// FieldError is one fault of a record: Field is a JSON Pointer (RFC 6901) to the
// member at fault, Code says which fault, Detail is a sentence for a person.
type FieldError = model.FieldError

// Invalid is a request the data cannot take, such as a record that fails its
// checks. Errs say every fault at once, up to MaxFaults; Msg is the sentence of the
// only fault, or the number of them; Total is the number of faults found. Code is the code of the problem, "" for the usual one.
type Invalid struct {
	Msg   string
	Errs  []FieldError
	Total int
	Code  string
}

func (e *Invalid) Error() string { return e.Msg }

// MaxFaults caps Errs: a body of a million unknown members is answered with the first 20 and the
// count, not a megabyte of problem document.
const MaxFaults = 20

func newInvalid(errs []FieldError) *Invalid {
	msg, total := errs[0].Detail, len(errs)
	if n := len(errs); n > MaxFaults {
		msg = fmt.Sprintf("%d fields are invalid; the first %d are in errors", n, MaxFaults)
		errs = errs[:MaxFaults]
	} else if n > 1 {
		msg = fmt.Sprintf("%d fields are invalid; see errors", n)
	}
	return &Invalid{Msg: msg, Errs: errs, Total: total}
}

// Prepare turns a body into the record a write takes, in place: the system fields,
// which the store sets, are dropped and the values put in their canonical form
// (see model.Types). A whole record (patch false) then gets its defaults and is
// held to its fields by Check; a patch is checked after it is merged.
func Prepare(r model.Resource, rec model.Record, patch bool) error {
	return prepare(r, rec, patch, nil)
}

// prepare is Prepare, with the fields that skip says (when it is not nil) left out of the check.
func prepare(r model.Resource, rec model.Record, patch bool, skip func(model.Field) bool) error {
	if _, ok := r.DigestField(); ok { // the window of a pending key is measured on created_at: a client cannot name it (any other resource drops a system field)
		if _, named := rec["created_at"]; named {
			return newInvalid([]FieldError{{Field: "/created_at", Code: model.CodeGenerated, Detail: `field "created_at" is made by z0 and cannot be written`}})
		}
	}
	model.StripSystem(rec)
	normalize(r, rec)
	if patch {
		return nil
	}
	for _, f := range r.Fields {
		if f.Default != nil && rec[f.Name] == nil {
			rec[f.Name] = model.DefaultValue(f)
		}
	}
	return check(r, rec, skip)
}

// noFile names no file (the nil UUID): the claim of it never succeeds, so a malformed File value is answered as a file that is not there.
const noFile = "00000000-0000-0000-0000-000000000000"

// normalize puts the string values of rec, and the Int values, in their canonical form. An Int is written as its number:
// -0 is 0 and +1 is 1, as PostgreSQL gives them back, so every store answers the same text. A number that is no Int
// (1e0, a fraction, too large) is left for Check to refuse.
func normalize(r model.Resource, rec model.Record) {
	for _, f := range r.Fields {
		if f.Type == model.JSON && rec[f.Name] != nil {
			rec[f.Name] = model.NormalizeJSON(rec[f.Name])
			continue
		}
		switch v := rec[f.Name].(type) {
		case map[string]any:
			if f.Type == model.File { // a client that read a record and writes it back sends the metadata: only its id counts, the rest is derived
				id, _ := v["id"].(string)
				if _, ok := model.UUIDBytes(id); !ok {
					id = noFile // malformed: the one answer of every file that cannot be claimed
				}
				rec[f.Name] = model.NormalizeValue(f, id)
			}
		case string:
			rec[f.Name] = model.NormalizeValue(f, v)
		case json.Number:
			if i, err := v.Int64(); err == nil && f.Type == model.Int {
				rec[f.Name] = json.Number(strconv.FormatInt(i, 10))
			}
		}
	}
}

// PrepareCreate is Prepare for a create, which may carry the id the client chose:
// a UUID version 4 in lower case (model.ClientID), else the fault /id
// invalid_id, listed with the other faults of the record. A good id stays in rec;
// StampCreate uses it. The resource of an actor (model.Resource.Actor) takes none from a client: only an own write (a Do's) may name its id.
func PrepareCreate(r model.Resource, rec model.Record, own bool) error {
	chosen, has := rec["id"]
	id, ok := model.ClientID(chosen)
	detail := `field "id" must be a UUID version 4 in lower case`
	// Law: Accounts.actor_tags_disjoint
	if ok && r.Actor && !own {
		ok, detail = false, `field "id" cannot be written: z0 draws the id of a `+r.Name+`, which becomes an actor`
	}
	named := checkGenerated(r, nil, rec)                                                          // the client's body, before prepare puts the defaults in
	err := prepare(r, rec, false, func(f model.Field) bool { return f.HookSet || f.ServerSet() }) // the hook gives these their value: checked after it; z0 makes a digest and its hint (checkGenerated refuses a body that names them)
	if err == nil {
		err = named // the other faults of the body come first, as they did when this ran in OpCreate
	}
	if !has {
		return err
	}
	if ok {
		rec["id"] = id
		return err
	}
	faults := []FieldError{{Field: "/id", Code: model.CodeInvalidID, Detail: detail}}
	if inv, isInv := errors.AsType[*Invalid](err); isInv {
		faults = append(faults, inv.Errs...)
	} else if err != nil {
		return err
	}
	return newInvalid(faults)
}

// PrepareBody prepares the body of an operation row of kind kind the way the engine expects it (the one place REST's routes, /batch and
// the approval request's Hook share); the error is an *Invalid. named is a replace's (PrepareReplace), which OpUpdate takes; nil for the
// other kinds, whose Op takes the names from the body itself.
func PrepareBody(r model.Resource, kind model.BodyKind, rec model.Record) (named Names, err error) {
	switch kind {
	case model.BodyCreate:
		return nil, PrepareCreate(r, rec, false)
	case model.BodyPatch, model.BodyAction:
		return nil, Prepare(r, rec, true) // a patch is checked after it is merged
	}
	return PrepareReplace(r, rec)
}

// checkImmutable judges two kinds of field: it is the fault of a write that gives an Immutable field of r (code immutable), or a Strict
// field no action sets (StrictIn, code action_refused), other than open another value than old has (SameValue over the field's type;
// none is the same as none). open is the Input of the action the route names (namedInput), never a derived one's. checkActions asks it on
// the record the engine ends with, after the hook, the rule and the version, so a body, a merge, a hook and a Hook's own write are all
// held to it, and a caller the rule refuses learns nothing of the stored value. effectFault asks it of its view too.
// Law: Actions.strict_any_by_action
func checkImmutable(r model.Resource, old, rec model.Record, open []string) error {
	var errs []FieldError
	for _, f := range r.Fields {
		switch strict := r.StrictIn(f); {
		case !f.Immutable && !strict, slices.Contains(open, f.Name), model.SameValue(f, old[f.Name], rec[f.Name]):
		case strict:
			errs = append(errs, FieldError{Field: "/" + f.Name, Code: model.CodeActionRefused, Detail: fmt.Sprintf("field %q is Strict: only an action whose Input holds it changes it, by its route", f.Name)})
		default:
			errs = append(errs, FieldError{Field: "/" + f.Name, Code: model.CodeImmutable, Detail: fmt.Sprintf("field %q cannot be changed after the record is created", f.Name)})
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return newInvalid(errs)
}

// checkGenerated is the fault of a body that names a Generated or HookSet field of r: on a create (old nil) with any value, else with
// a value other than old's (a replace may repeat what a get showed). The body is the client's: PrepareCreate asks it before the defaults go in,
// checkActions (its guard) after the rule and the version (a replace and a patch ask madeFaults first, and a field the caller's mask hides is
// outside the write), and the activate and the regenerate, whose body names no such field, with old nil.
func checkGenerated(r model.Resource, old, body model.Record) error {
	errs := madeFaults(r, body)
	for _, f := range r.Fields {
		if v, named := body[f.Name]; (f.Generated || f.HookSet) && !f.ServerSet() && named && (old == nil || !model.SameValue(f, old[f.Name], v)) {
			who := "the database"
			if f.HookSet {
				who = "the module"
			}
			errs = append(errs, FieldError{Field: "/" + f.Name, Code: model.CodeGenerated, Detail: fmt.Sprintf("field %q is set by %s and cannot be written", f.Name, who)})
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return newInvalid(errs)
}

// madeFaults are the faults of a body that names a field z0 makes (a digest and its hint, Field.ServerSet): refused with any value, a repeat
// of the stored one included. They read no stored value, so a replace and a patch ask them first, before the merge and the Hook.
func madeFaults(r model.Resource, body model.Record) (errs []FieldError) {
	for _, f := range r.Fields {
		if _, named := body[f.Name]; named && f.ServerSet() {
			errs = append(errs, FieldError{Field: "/" + f.Name, Code: model.CodeGenerated, Detail: fmt.Sprintf("field %q is made by z0 and shown once, in the answer of POST /%s", f.Name, r.Plural)})
		}
	}
	return errs
}

// PrepareReplace is Prepare for a replace (PUT): a Secret field the body leaves out is not required, as the client cannot read it
// back; OpUpdate keeps the stored value. A Secret sent as null is removed (refused when required). A guarded field (one a guard reads the
// stored value of: Strict, Immutable, HookSet, Generated, a moved Enum, a File...) is left to OpUpdate as the body has it, with no Default and
// no Check: whether the caller's mask hides it decides whether it is outside the write (refused when named, kept as stored) or takes the
// body's value or its Default, and only OpUpdate knows the caller. Any other Default goes into rec, which is the record the write makes and
// the input an approval request holds. named is the set of the fields the client's body names, taken before the Defaults: the set check A
// asks the token for (OpUpdate), as a Default is no member the client named (the rows still judge its value).
// Law: MaskWrite.put_of_get_keeps
func PrepareReplace(r model.Resource, rec model.Record) (named Names, err error) {
	named = Names{}
	empty := map[string]bool{} // the guarded members the body leaves out (false) or sends as null (true)
	for _, f := range r.Fields {
		v, sent := rec[f.Name]
		if sent {
			named[f.Name] = struct{}{}
		}
		if guarded(r, f) && v == nil {
			empty[f.Name] = sent
		}
	}
	err = prepare(r, rec, false, func(f model.Field) bool {
		_, sent := rec[f.Name] // prepare calls skip after it has put the Defaults into rec, so sent is always true for a field that has a Default
		return guarded(r, f) || f.Secret && !sent || f.ServerSet()
	})
	for name, sent := range empty {
		if sent {
			rec[name] = nil
		} else {
			delete(rec, name)
		}
	}
	return named, err
}

// keepSecrets is rec with each Secret or HookSet field it leaves out, and each Generated field and each field outside the caller's write
// (outsideOf), set as old has it.
func keepSecrets(r model.Resource, old, rec model.Record, outside map[string]bool) model.Record {
	for _, f := range r.Fields {
		if _, sent := rec[f.Name]; keeps(f, sent, outside) {
			if v, ok := old[f.Name]; ok {
				rec[f.Name] = v
			} else {
				delete(rec, f.Name) // none stored: what the body held goes
			}
		}
	}
	return rec
}

// keeps says a replace leaves f as it is stored, whether its body sends it or not: outside are the fields outside the caller's write.
func keeps(f model.Field, sent bool, outside map[string]bool) bool {
	return f.Generated || outside[f.Name] || (f.Secret || f.HookSet || f.ServerSet()) && !sent
}

// Check holds rec to the declared fields: no unknown key, required present, types
// match, the limits kept. Its error is an *Invalid that lists every fault, the
// declared fields in their order and then the unknown members in theirs.
func Check(r model.Resource, rec model.Record) error { return check(r, rec, nil) }

// check is Check without the fields that skip says (when it is not nil) are left to another check: they still count as known.
func check(r model.Resource, rec model.Record, skip func(model.Field) bool) error {
	var errs []FieldError
	add := func(name, code, format string, args ...any) {
		errs = append(errs, FieldError{Field: "/" + name, Code: code, Detail: fmt.Sprintf(format, args...)})
	}
	known := map[string]bool{}
	for _, f := range r.Fields {
		known[f.Name] = true
		if skip != nil && skip(f) {
			continue
		}
		v, present := rec[f.Name]
		switch {
		case !present || v == nil:
			if !f.Optional {
				add(f.Name, model.CodeRequired, "field %q is required", f.Name)
			}
		case f.Type == model.JSON:
			for _, jf := range model.JSONFaults(v) {
				errs = append(errs, FieldError{Field: "/" + f.Name + jf.Field, Code: jf.Code, Detail: fmt.Sprintf("field %q: %s", f.Name, jf.Detail)})
			}
		case model.Forbidden(f.Type, v) != "":
			add(f.Name, model.CodeForbiddenCharacter, "field %q contains %s", f.Name, model.Forbidden(f.Type, v))
		case !model.Types[f.Type].Check(v):
			add(f.Name, model.CodeWrongType, "field %q must be %s", f.Name, model.Types[f.Type].Form)
		default:
			if code, why := model.Violation(f, v); code != "" {
				add(f.Name, code, "field %q must %s", f.Name, why)
			}
		}
	}
	var unknown []string
	for k := range rec {
		if !known[k] {
			unknown = append(unknown, k)
		}
	}
	slices.Sort(unknown)
	for _, k := range unknown {
		errs = append(errs, FieldError{Field: "/" + k, Code: model.CodeUnknownField, Detail: fmt.Sprintf("unknown field %q", k)})
	}
	if errs == nil {
		return nil
	}
	return newInvalid(errs)
}
