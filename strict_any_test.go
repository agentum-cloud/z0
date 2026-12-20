// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// Story 18.62 (z0-laws Actions.lean: strict_any_by_action, strict_in_step, strict_in_keeps, strict_any_born): Strict on a field no
// action sets.

// Holder is what a Meter's Strict edge names.
type Holder struct{ Schema }

func (Holder) Fields() []Field { return []Field{String("name").MaxLen(20).Optional()} }

// Meter has Strict fields that no action sets: count (an Int at 0), locked (a Bool at false), level and flag (an Int and a Bool with no
// Default) and the edge holder (none). recount, an action with no Sets, and close, which a PATCH derives, hold them in their Input. Its
// Hook changes count, locked or holder_id when note names it, and on a recount whose note is "other:<id>" asks its Writer to patch the
// count of the meter id.
type Meter struct{ Schema }

func (Meter) Fields() []Field {
	return []Field{
		Enum("status").Values("open", "closed").Default("open").Strict(),
		Int("count").Default(0).Strict(),
		Bool("locked").Default(false).Strict(),
		Int("level").Optional().Strict(),
		Bool("flag").Optional().Strict(),
		String("note").MaxLen(60).Optional(),
	}
}

func (Meter) Edges() []Edge { return []Edge{To("holder", Holder{}).Optional().Strict()} }

func (Meter) Actions() []Action {
	in := []string{"count", "locked", "level", "flag", "holder_id"}
	return []Action{Act("close").Sets("status", "closed").From("open").Input(in...), Act("recount").Input(in...)}
}

func (Meter) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		switch note, _ := rec["note"].(string); {
		case strings.HasPrefix(note, "other:") && req.Action == "recount":
			return WriterFrom(ctx).Patch("meter", strings.TrimPrefix(note, "other:"), map[string]any{"count": json.Number("99")})
		case note == "count":
			rec["count"] = json.Number("7")
		case note == "locked":
			rec["locked"] = rec["locked"] != true
		case strings.HasPrefix(note, "holder:"):
			rec["holder_id"] = strings.TrimPrefix(note, "holder:")
		}
		return nil
	}
}

func init() {
	rowsOf[reflect.TypeOf(Meter{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(Holder{})] = "[" + allowRow + "]"
}

// meterFields are the fields of a Meter a PUT sends.
var meterFields = []string{"status", "count", "locked", "level", "flag", "holder_id", "note"}

// getMeter is the record at url, numbers as json.Number, and its If-Match.
func getMeter(t *testing.T, url string) (map[string]any, string) {
	t.Helper()
	c, _, b := hdo(t, "GET", url, "")
	var m map[string]any
	d := json.NewDecoder(strings.NewReader(b))
	d.UseNumber()
	if err := d.Decode(&m); err != nil || c != 200 {
		t.Fatalf("GET %s: %d %s", url, c, b)
	}
	return m, `"` + fmt.Sprint(m["version"]) + `"`
}

// putOf is the PUT body of rec's fields, with field set to the JSON v ("" leaves it out).
func putOf(rec map[string]any, field, v string) string {
	put := map[string]any{}
	for _, k := range meterFields {
		if x, ok := rec[k]; ok && k != field {
			put[k] = x
		}
	}
	if v != "" {
		put[field] = json.RawMessage(v)
	}
	b, _ := json.Marshal(put)
	return string(b)
}

func wantStrictRefused(t *testing.T, what string, c int, b string) {
	t.Helper()
	if c != 400 || !strings.Contains(b, model.CodeActionRefused) {
		t.Errorf("%s: %d %s, want 400 %s", what, c, b, model.CodeActionRefused)
	}
}

// Law: Actions.strict_any_born: a create (its body, the Default and the Hook's answer) holds an Int, a Bool and an edge at their start,
// compared by the field's type; a field with no Default starts empty.
func TestAStrictFieldNoActionSetsStartsAtItsStart(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Meter{}, Holder{}})
		_, _, b := hdo(t, "POST", ts.URL+"/holders", `{}`)
		h := idOf(t, b)
		for _, body := range []string{`{"count":5}`, `{"locked":true}`, `{"level":0}`, `{"flag":false}`, `{"holder_id":"` + h + `"}`, `{"note":"count"}`, `{"note":"holder:` + h + `"}`} {
			c, _, b := hdo(t, "POST", ts.URL+"/meters", body)
			wantStrictRefused(t, "a create with "+body, c, b)
		}
		for _, body := range []string{`{}`, `{"count":0,"locked":false,"level":null,"flag":null,"holder_id":null}`} {
			c, _, b := hdo(t, "POST", ts.URL+"/meters", body)
			if c != 201 {
				t.Errorf("a create at the start %s: %d %s", body, c, b)
				continue
			}
			rec, _ := getMeter(t, ts.URL+"/meters/"+idOf(t, b))
			if fmt.Sprint(rec["count"]) != "0" || rec["locked"] != false || rec["level"] != nil || rec["flag"] != nil || rec["holder_id"] != nil {
				t.Errorf("the record made by %s: %v", body, rec)
			}
		}
	})
}

// Law: Actions.strict_any_by_action and strict_in_keeps: an Int, a Bool and an edge no action sets change only by the route and
// Tx.Action of an action whose Input holds them; a PATCH (one that derives close, whose Input holds them, too), a Hook, a PUT and a
// /batch patch that change one are 400 action_refused, back to the start too, and a GET then a PUT of what it showed is fine. The
// edges of status, which close sets, are as they were.
func TestAStrictFieldNoActionSetsChangesOnlyByItsAction(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		a, ts := mk(t, []Interface{Meter{}, Holder{}})
		_, _, b := hdo(t, "POST", ts.URL+"/holders", `{}`)
		h := idOf(t, b)
		_, _, b = hdo(t, "POST", ts.URL+"/meters", `{}`)
		id := idOf(t, b)
		one := ts.URL + "/meters/" + id
		merge := func(v string) []string {
			return []string{"If-Match", v, "Content-Type", "application/merge-patch+json"}
		}
		for _, f := range []struct{ name, to, back, hook string }{
			{"count", `5`, `0`, "count"},
			{"locked", `true`, `false`, "locked"},
			{"holder_id", `"` + h + `"`, `null`, "holder:" + h},
		} {
			rec, v := getMeter(t, one)
			set := `{"` + f.name + `":` + f.to + `}`
			c, _, b := hdo(t, "PATCH", one, set, merge(v)...)
			wantStrictRefused(t, "PATCH "+set, c, b)
			c, _, b = hdo(t, "PATCH", one, `{"status":"closed","`+f.name+`":`+f.to+`}`, merge(v)...)
			wantStrictRefused(t, "a PATCH that derives close with "+set, c, b)
			c, _, b = hdo(t, "PATCH", one, `{"note":"`+f.hook+`"}`, merge(v)...)
			wantStrictRefused(t, "a PATCH whose Hook changes "+f.name, c, b)
			c, _, b = hdo(t, "PUT", one, putOf(rec, f.name, f.to), "If-Match", v)
			wantStrictRefused(t, "a PUT of "+set, c, b)
			c, _, b = hdo(t, "POST", ts.URL+"/batch", `{"operations":[{"resource":"meters","op":"patch","id":"`+id+`","if_match":`+strings.Trim(v, `"`)+`,"body":`+set+`}]}`)
			if c == 200 || !strings.Contains(b, model.CodeActionRefused) {
				t.Errorf("a batch patch of %s: %d %s", set, c, b)
			}
			if c, _, b := hdo(t, "POST", one+"/recount", set, "If-Match", v); c != 200 {
				t.Fatalf("recount %s: %d %s", set, c, b)
			}
			rec, v = getMeter(t, one)
			if got := fmt.Sprint(rec[f.name]); got != strings.Trim(f.to, `"`) {
				t.Errorf("%s after recount: %s", f.name, got)
			}
			c, _, b = hdo(t, "PATCH", one, `{"`+f.name+`":`+f.back+`}`, merge(v)...)
			wantStrictRefused(t, "a PATCH of "+f.name+" back to its start", c, b)
			c, _, b = hdo(t, "PUT", one, putOf(rec, f.name, ""), "If-Match", v)
			wantStrictRefused(t, "a PUT that leaves "+f.name+" out", c, b)
			if c, _, b := hdo(t, "PUT", one, putOf(rec, "", ""), "If-Match", v); c != 200 {
				t.Errorf("a GET then a PUT of what it showed (%s): %d %s", f.name, c, b)
			}
		}
		if err := Do(a.Context(t.Context()), As(ann), func(tx Tx) error {
			_, err := tx.Action("meter", id, "recount", map[string]any{"count": json.Number("9"), "locked": false, "holder_id": nil})
			return err
		}); err != nil {
			t.Errorf("Tx.Action recount: %v", err)
		}
		if rec, _ := getMeter(t, one); fmt.Sprint(rec["count"]) != "9" || rec["locked"] != false || rec["holder_id"] != nil {
			t.Errorf("the meter after Tx.Action: %v", rec)
		}
		// the edges of status, set by close: a plain PATCH makes the edge, nothing goes back; the route of close changes its Input
		_, v := getMeter(t, one)
		if c, _, b := hdo(t, "PATCH", one, `{"status":"closed"}`, merge(v)...); c != 200 {
			t.Fatalf("a PATCH that closes: %d %s", c, b)
		}
		_, v = getMeter(t, one)
		c, _, b := hdo(t, "PATCH", one, `{"status":"open"}`, merge(v)...)
		wantStrictRefused(t, "closed back to open", c, b)
		_, _, b = hdo(t, "POST", ts.URL+"/meters", `{}`)
		two := ts.URL + "/meters/" + idOf(t, b)
		if c, _, b := hdo(t, "POST", two+"/close", `{"level":3,"flag":true}`, "If-Match", `"1"`); c != 200 {
			t.Errorf("close with its Input: %d %s", c, b)
		} else if rec, _ := getMeter(t, two); fmt.Sprint(rec["level"]) != "3" || rec["flag"] != true || rec["status"] != "closed" {
			t.Errorf("the meter after close: %v", rec)
		}
	})
}

// Law: Actions.strict_any_by_action (review L-3 of 18.62): the Writer of a recount's Hook that patches the count of another meter makes a
// plain patch (the route's action names its own record alone), refused as an invalid write of the Hook, and the whole Do with it; the
// /batch operations of recount and of
// close, whose Inputs hold count, are those actions.
func TestAStrictFieldNoActionSetsHoldsInAWritersPatchAndMovesByABatchAction(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		a, ts := mk(t, []Interface{Meter{}, Holder{}})
		_, _, b := hdo(t, "POST", ts.URL+"/meters", `{}`)
		first := idOf(t, b)
		_, _, b = hdo(t, "POST", ts.URL+"/meters", `{}`)
		second := idOf(t, b)
		if c, _, b := hdo(t, "PATCH", ts.URL+"/meters/"+first, `{"note":"other:`+second+`"}`, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); c != 200 {
			t.Fatalf("PATCH note: %d %s", c, b)
		}
		err := Do(a.Context(t.Context()), As(ann), func(tx Tx) error {
			_, err := tx.Action("meter", first, "recount", map[string]any{"count": json.Number("3")})
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "the hook wrote an invalid meter") { // the Strict fault of a body the client never sent: a Hook's refusal
			t.Errorf("a recount whose Hook's Writer patches the count of another meter: the Do answered %v, want the hook's invalid write", err)
		}
		for _, id := range []string{first, second} {
			if rec, _ := getMeter(t, ts.URL+"/meters/"+id); fmt.Sprint(rec["count"]) != "0" {
				t.Errorf("the meter %s after the refused Do: %v", id, rec)
			}
		}
		_, v := getMeter(t, ts.URL+"/meters/"+second)
		recount := `{"operations":[{"resource":"meters","op":"recount","id":"` + second + `","if_match":` + strings.Trim(v, `"`) + `,"body":{"count":5}}]}`
		if c, _, b := hdo(t, "POST", ts.URL+"/batch", recount); c != 200 {
			t.Fatalf("a batch recount: %d %s", c, b)
		}
		rec, v := getMeter(t, ts.URL+"/meters/"+second)
		if fmt.Sprint(rec["count"]) != "5" {
			t.Errorf("count after the batch recount: %v", rec)
		}
		closing := `{"operations":[{"resource":"meters","op":"close","id":"` + second + `","if_match":` + strings.Trim(v, `"`) + `,"body":{"count":6}}]}`
		if c, _, b := hdo(t, "POST", ts.URL+"/batch", closing); c != 200 {
			t.Fatalf("a batch close with count: %d %s", c, b)
		}
		if rec, _ := getMeter(t, ts.URL+"/meters/"+second); fmt.Sprint(rec["count"]) != "6" || rec["status"] != "closed" {
			t.Errorf("the meter after the batch close: %v", rec)
		}
	})
}

// Badge holds a Strict Bool no action sets (vip, promote's Input), a required Immutable Int, a required HookSet String its Hook fills on the
// create, an Enum stage that pay and ship move (not Strict: a PATCH that makes an edge is that action) and a plain String memo. Lanyard, Medal
// and Pennant are the same record under other tables: the get row of a badge's and a lanyard's table hides all but note (memo is write-only
// there), a medal's and a pennant's shows them.
type Badge struct{ Schema }

func (Badge) Fields() []Field {
	return []Field{Bool("vip").Default(false).Strict(), Int("imm").Max(100).Immutable(), String("note").MaxLen(60).Optional(), String("hs").MaxLen(20).HookSet(), String("memo").MaxLen(20).Optional(),
		Enum("stage").Values("new", "paid", "shipped").Default("new")}
}

func (Badge) Actions() []Action {
	return []Action{Act("promote").Input("vip"), Act("pay").Sets("stage", "paid").From("new"), Act("ship").Sets("stage", "shipped").From("paid")}
}

func (Badge) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		if req.Op == OpCreate {
			rec["hs"] = "abc"
		}
		return nil
	}
}

type Lanyard struct{ Schema }

func (Lanyard) Fields() []Field   { return Badge{}.Fields() }
func (Lanyard) Actions() []Action { return Badge{}.Actions() }
func (Lanyard) Hook() Hook        { return Badge{}.Hook() }

type Medal struct{ Schema }

func (Medal) Fields() []Field   { return Badge{}.Fields() }
func (Medal) Actions() []Action { return Badge{}.Actions() }
func (Medal) Hook() Hook        { return Badge{}.Hook() }

type Pennant struct{ Schema }

func (Pennant) Fields() []Field   { return Badge{}.Fields() }
func (Pennant) Actions() []Action { return Badge{}.Actions() }
func (Pennant) Hook() Hook        { return Badge{}.Hook() }

// hiddenTable is the table of res whose get and list row shows note alone, and whose other row allows the actions writes (a JSON list).
func hiddenTable(res, writes string) string { return guardTable(res, `,"fields":["note"]`, writes) }

// guardTable is the table of res whose get and list row gives then (`,"fields":[...]`, or "" for every field), and whose other row allows
// the actions writes (a JSON list).
func guardTable(res, then, writes string) string {
	return `{"name":"m-` + res + `","resource":"` + res + `","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` +
		`{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"` + then + `}},` +
		`{"key":"write","when":{"field":"$request.action","in":` + writes + `},"then":{"effect":"allow"}}]}}`
}

// guards are the three guarded fields of a Badge: a wrong guess of its stored value, the right one and the code of the guard.
var guards = []struct{ field, wrong, right, code string }{
	{"vip", `false`, `true`, model.CodeActionRefused},
	{"imm", `41`, `42`, model.CodeImmutable},
	{"hs", `"abd"`, `"abc"`, model.CodeGenerated},
}

// promoted is a record of plural made with imm 42 (its Hook sets hs "abc") and promoted to vip, and its URL.
func promoted(t *testing.T, url, plural string) string {
	t.Helper()
	c, _, b := hdo(t, "POST", url+"/"+plural, `{"imm":42}`)
	if c != 201 {
		t.Fatalf("create a %s: %d %s", plural, c, b)
	}
	one := url + "/" + plural + "/" + idOf(t, b)
	if c, _, b := hdo(t, "POST", one+"/promote", `{"vip":true}`, "If-Match", `"1"`); c != 200 {
		t.Fatalf("promote a %s: %d %s", plural, c, b)
	}
	return one
}

// D235 (review H-1 and M-1 of 18.62): the guards that compare a write with the stored value (a Strict field no action sets, an Immutable
// field, a HookSet field) answer after the rule and the version, on a field the caller's mask shows. A caller the rule refuses the patch (a
// medal) gets the rule's 403 whatever the guess and whatever its If-Match; a caller the rule lets patch (a pennant) gets the 412 of a stale
// If-Match whatever the guess, then the guard's 400 for a changed value and a 200 for the stored one; a pennant's PUT that leaves out the
// required Immutable imm it was shown is 400 required, as before 18.62.
func TestAGuardAnswersAfterTheRuleAndTheVersion(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		seed := WithSeed([]byte("[" + guardTable("medal", "", `["create","promote"]`) + "," + guardTable("pennant", "", `["create","promote","patch","update"]`) + "]"))
		_, ts := mk(t, []Interface{Medal{}, Pennant{}}, seed)
		for _, plural := range []string{"medals", "pennants"} {
			one := promoted(t, ts.URL, plural)
			rec, v := getMeter(t, one)
			if rec["vip"] != true || fmt.Sprint(rec["imm"]) != "42" || rec["hs"] != "abc" {
				t.Fatalf("the get of a %s hides a field: %v", plural, rec)
			}
			for _, g := range guards {
				for _, guess := range []string{g.wrong, g.right} {
					body := `{"` + g.field + `":` + guess + `}`
					for _, ifMatch := range []string{`"99"`, v} {
						c, _, b := hdo(t, "PATCH", one, body, "If-Match", ifMatch, "Content-Type", "application/merge-patch+json")
						want, code := 403, ""
						switch {
						case plural == "medals":
						case ifMatch != v:
							want = 412
						case guess == g.wrong:
							want, code = 400, g.code
						default:
							want = 200
						}
						if c != want || !strings.Contains(b, code) {
							t.Errorf("a %s: PATCH %s with If-Match %s: %d %s, want %d %s", plural, body, ifMatch, c, b, want, code)
						}
						if c == 200 {
							_, v = getMeter(t, one)
						}
					}
				}
			}
		}
		one := promoted(t, ts.URL, "pennants")
		_, v := getMeter(t, one)
		if c, _, b := hdo(t, "PUT", one, `{"vip":true,"hs":"abc"}`, "If-Match", v); c != 400 || !strings.Contains(b, `"/imm"`) || !strings.Contains(b, model.CodeRequired) {
			t.Errorf("a PUT that leaves out the required Immutable imm a pennant's get shows: %d %s, want 400 %s", c, b, model.CodeRequired)
		}
	})
}

// Review M-2 of 18.62 (z0-laws MaskWrite: named_outside_unknown, put_of_get_keeps, write_only_writes): a guarded field the caller's mask
// hides is outside its write. A write that names one (by PATCH, PUT, a /batch patch or update, or Tx.Patch) gets the answer of a member that
// is no field of the resource, whatever the guess and whatever the If-Match, whether the rows let the caller patch (a lanyard) or not (a
// badge); a PUT that leaves them out keeps the stored value of each, the required imm and hs and vip off its Default too, so a GET then a PUT
// of what it showed succeeds, and no hidden guarded value changes. The hidden memo, which no guard reads, is written by a PATCH and a PUT as
// before.
func TestAFieldTheMaskHidesIsOutsideTheWrite(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		seed := WithSeed([]byte("[" + hiddenTable("badge", `["create","promote"]`) + "," + hiddenTable("lanyard", `["create","promote","patch","update","pay","ship"]`) + "]"))
		a, ts := mk(t, []Interface{Badge{}, Lanyard{}}, seed)
		stored := func(resource, url string) model.Record {
			t.Helper()
			var rec model.Record
			if err := a.store.View(t.Context(), func(tx model.Tx) (err error) {
				rec, _, err = tx.Get(resource, url[strings.LastIndex(url, "/")+1:])
				return err
			}); err != nil {
				t.Fatal(err)
			}
			return rec
		}
		unchanged := func(what, resource, url string) {
			t.Helper()
			if rec := stored(resource, url); rec["vip"] != true || fmt.Sprint(rec["imm"]) != "42" || rec["hs"] != "abc" {
				t.Errorf("%s: the hidden fields changed: %v", what, rec)
			}
		}
		for _, res := range []string{"badge", "lanyard"} {
			one := promoted(t, ts.URL, res+"s")
			id := one[strings.LastIndex(one, "/")+1:]
			rec, v := getMeter(t, one)
			if rec["vip"] != nil || rec["imm"] != nil || rec["hs"] != nil {
				t.Fatalf("the get of a %s shows a hidden field: %v", res, rec)
			}
			for _, g := range guards {
				for _, guess := range []string{g.wrong, g.right} {
					for _, ifMatch := range []string{`"99"`, v} {
						c, _, b := hdo(t, "PATCH", one, `{"`+g.field+`":`+guess+`}`, "If-Match", ifMatch, "Content-Type", "application/merge-patch+json")
						uc, _, ub := hdo(t, "PATCH", one, `{"nofield":`+guess+`}`, "If-Match", ifMatch, "Content-Type", "application/merge-patch+json")
						if c != 400 || c != uc || b != strings.ReplaceAll(ub, "nofield", g.field) {
							t.Errorf("a %s: PATCH %s=%s with If-Match %s: %d %s, want the answer of a member that is no field: %d %s", res, g.field, guess, ifMatch, c, b, uc, ub)
						}
					}
					batch := `{"operations":[{"resource":"` + res + `s","op":"patch","id":"` + id + `","if_match":` + strings.Trim(v, `"`) + `,"body":{"` + g.field + `":` + guess + `}}]}`
					if c, _, b := hdo(t, "POST", ts.URL+"/batch", batch); c != 400 || !strings.Contains(b, model.CodeUnknownField) {
						t.Errorf("a %s: a batch patch of %s=%s: %d %s, want 400 %s", res, g.field, guess, c, b, model.CodeUnknownField)
					}
					err := Do(a.Context(t.Context()), As(ann), func(tx Tx) error {
						_, err := tx.Patch(res, id, map[string]any{g.field: json.RawMessage(guess)})
						return err
					})
					if err == nil || !strings.Contains(err.Error(), "unknown field") {
						t.Errorf("a %s: Tx.Patch of %s=%s: %v, want an unknown field", res, g.field, guess, err)
					}
				}
			}
			unchanged("the patches of a "+res, res, one)
			if res == "badge" {
				continue
			}
			if c, _, b := hdo(t, "PUT", one, putOf(rec, "", ""), "If-Match", v); c != 200 { // the GET showed note alone: vip, imm and hs are kept, none at its Default
				t.Errorf("a GET then a PUT of what it showed: %d %s", c, b)
			}
			unchanged("a PUT of what the GET showed", res, one)
			for _, g := range guards {
				_, v = getMeter(t, one)
				for _, guess := range []string{g.wrong, g.right} {
					c, _, b := hdo(t, "PUT", one, `{"note":"seen","`+g.field+`":`+guess+`}`, "If-Match", v)
					uc, _, ub := hdo(t, "PUT", one, `{"note":"seen","nofield":`+guess+`}`, "If-Match", v)
					if c != 400 || c != uc || b != strings.ReplaceAll(ub, "nofield", g.field) {
						t.Errorf("a PUT that names %s=%s: %d %s, want the answer of a member that is no field: %d %s", g.field, guess, c, b, uc, ub)
					}
					batch := `{"operations":[{"resource":"lanyards","op":"update","id":"` + id + `","if_match":` + strings.Trim(v, `"`) + `,"body":{"note":"seen","` + g.field + `":` + guess + `}}]}`
					if c, _, b := hdo(t, "POST", ts.URL+"/batch", batch); c != 400 || !strings.Contains(b, model.CodeUnknownField) {
						t.Errorf("a batch update that names %s=%s: %d %s, want 400 %s", g.field, guess, c, b, model.CodeUnknownField)
					}
				}
			}
			unchanged("the PUTs that name a hidden guarded field", res, one)
			_, v = getMeter(t, one)
			if c, _, b := hdo(t, "PATCH", one, `{"memo":"patched"}`, "If-Match", v, "Content-Type", "application/merge-patch+json"); c != 200 || stored(res, one)["memo"] != "patched" {
				t.Errorf("a PATCH of the write-only memo: %d %s, stored %v", c, b, stored(res, one))
			}
			_, v = getMeter(t, one)
			if c, _, b := hdo(t, "PUT", one, `{"memo":"put"}`, "If-Match", v); c != 200 || stored(res, one)["memo"] != "put" {
				t.Errorf("a PUT of the write-only memo: %d %s, stored %v", c, b, stored(res, one))
			}
			unchanged("the writes of memo", res, one)
		}
	})
}

// lanyardAt is a lanyard made with imm 42 and moved by the actions moves, by their routes, and its URL.
func lanyardAt(t *testing.T, url string, moves ...string) string {
	t.Helper()
	c, _, b := hdo(t, "POST", url+"/lanyards", `{"imm":42}`)
	if c != 201 {
		t.Fatalf("create a lanyard: %d %s", c, b)
	}
	one := url + "/lanyards/" + idOf(t, b)
	for i, m := range moves {
		if c, _, b := hdo(t, "POST", one+"/"+m, `{}`, "If-Match", fmt.Sprintf(`"%d"`, i+1)); c != 200 {
			t.Fatalf("%s a lanyard: %d %s", m, c, b)
		}
	}
	return one
}

// rawSet writes set into the stored record of resource at url, past the engine: a value a limit raised since would refuse.
func rawSet(t *testing.T, a *App, resource, url string, set map[string]any) {
	t.Helper()
	if err := a.store.Do(t.Context(), func(tx model.Tx) error {
		rec, _, err := tx.Get(resource, url[strings.LastIndex(url, "/")+1:])
		if err != nil {
			return err
		}
		for k, v := range set {
			rec[k] = v
		}
		return tx.Update(resource, rec)
	}); err != nil {
		t.Fatal(err)
	}
}

// MaskWrite Go-must 2 (review M-3 of the law): an Enum field a declared action moves is guarded, so where the caller's mask hides it a plain
// write that names it, an edge of pay or ship included, answers unknown_field whatever the stored value: lanyards at new, paid and shipped
// give one answer to every value, by PATCH and by a /batch patch; only the action's route moves it, and the PUT of the GET keeps it.
func TestAHiddenMovedEnumIsOutsideAPlainWrite(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Lanyard{}}, WithSeed([]byte("["+hiddenTable("lanyard", `["create","patch","update","pay","ship"]`)+"]")))
		stages := map[string]string{"new": lanyardAt(t, ts.URL), "paid": lanyardAt(t, ts.URL, "pay"), "shipped": lanyardAt(t, ts.URL, "pay", "ship")}
		answers := map[string]bool{}
		for at, one := range stages {
			id := one[strings.LastIndex(one, "/")+1:]
			rec, v := getMeter(t, one)
			for _, to := range []string{"new", "paid", "shipped"} {
				c, _, b := hdo(t, "PATCH", one, `{"stage":"`+to+`"}`, "If-Match", v, "Content-Type", "application/merge-patch+json")
				if c != 400 || !strings.Contains(b, model.CodeUnknownField) {
					t.Errorf("a lanyard at %s: PATCH stage=%s: %d %s, want 400 %s", at, to, c, b, model.CodeUnknownField)
				}
				answers[b] = true
				batch := `{"operations":[{"resource":"lanyards","op":"patch","id":"` + id + `","if_match":` + strings.Trim(v, `"`) + `,"body":{"stage":"` + to + `"}}]}`
				if c, _, b := hdo(t, "POST", ts.URL+"/batch", batch); c != 400 || !strings.Contains(b, model.CodeUnknownField) {
					t.Errorf("a lanyard at %s: a batch patch of stage=%s: %d %s, want 400 %s", at, to, c, b, model.CodeUnknownField)
				}
			}
			if c, _, b := hdo(t, "PUT", one, putOf(rec, "", ""), "If-Match", v); c != 200 {
				t.Errorf("a lanyard at %s: a GET then a PUT of what it showed: %d %s", at, c, b)
			}
		}
		if len(answers) != 1 {
			t.Errorf("the PATCHes of a hidden stage answer by its stored value: %v", answers)
		}
	})
}

// MaskWrite Go-must 5 (check_all_breaks, check_outside_breaks, check_by_equality_breaks): Check skips, by provenance, a value that comes from
// the store where the caller's mask hides its field, never by comparing values. A lanyard's stored memo (write-only) and imm (outside) break
// limits raised since (written past the engine): a PATCH of note and the PUT of the GET succeed, where a pennant, which shows both, is
// refused; a PATCH that sends the hidden memo with a value that breaks its limit is refused, whether the stored memo is that value or another.
func TestCheckSkipsAHiddenStoredValueByProvenance(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		seed := WithSeed([]byte("[" + hiddenTable("lanyard", `["create","patch","update"]`) + "," + guardTable("pennant", "", `["create","patch","update"]`) + "]"))
		a, ts := mk(t, []Interface{Lanyard{}, Pennant{}}, seed)
		long := strings.Repeat("x", 25) // memo is MaxLen(20), imm Max(100)
		lan, twin := lanyardAt(t, ts.URL), lanyardAt(t, ts.URL)
		rawSet(t, a, "lanyard", lan, map[string]any{"memo": long, "imm": json.Number("500")})
		rawSet(t, a, "lanyard", twin, map[string]any{"memo": "ok"})
		c, _, b := hdo(t, "POST", ts.URL+"/pennants", `{"imm":42}`)
		if c != 201 {
			t.Fatalf("create a pennant: %d %s", c, b)
		}
		pen := ts.URL + "/pennants/" + idOf(t, b)
		rawSet(t, a, "pennant", pen, map[string]any{"memo": long, "imm": json.Number("500")})
		patch := func(url, body string) (int, string) {
			_, v := getMeter(t, url)
			c, _, b := hdo(t, "PATCH", url, body, "If-Match", v, "Content-Type", "application/merge-patch+json")
			return c, b
		}
		var sent []string
		for _, one := range []string{lan, twin} { // check_by_equality: the sent memo is checked, whatever is stored
			c, b := patch(one, `{"memo":"`+long+`"}`)
			if c != 400 || !strings.Contains(b, `"/memo"`) {
				t.Errorf("a PATCH of the hidden memo past its limit: %d %s, want 400 at /memo", c, b)
			}
			sent = append(sent, b)
		}
		if len(sent) == 2 && sent[0] != sent[1] {
			t.Errorf("a PATCH of the hidden memo answers by its stored value: %s and %s", sent[0], sent[1])
		}
		if c, b := patch(lan, `{"note":"a"}`); c != 200 { // check_all: the memo and imm the PATCH leaves out come from the store
			t.Errorf("a PATCH of note beside a hidden stored memo and imm past their limits: %d %s, want 200", c, b)
		}
		if c, b := patch(pen, `{"note":"a"}`); c != 400 || !strings.Contains(b, `"/memo"`) || !strings.Contains(b, `"/imm"`) {
			t.Errorf("a PATCH of note beside a shown stored memo and imm past their limits: %d %s, want 400 at both", c, b)
		}
		rec, v := getMeter(t, lan)
		if c, _, b := hdo(t, "PUT", lan, putOf(rec, "", ""), "If-Match", v); c != 200 { // check_outside: imm is kept, never checked
			t.Errorf("a GET then a PUT of what it showed, with a hidden imm past its limit: %d %s, want 200", c, b)
		}
		var stored model.Record
		if err := a.store.View(t.Context(), func(tx model.Tx) (err error) {
			stored, _, err = tx.Get("lanyard", lan[strings.LastIndex(lan, "/")+1:])
			return err
		}); err != nil || fmt.Sprint(stored["imm"]) != "500" {
			t.Errorf("the hidden imm after the PUT: %v %v", stored["imm"], err)
		}
	})
}

// MaskWrite Go-must 6 (review H-2 of 18.62, delta 2): a replace writes each hidden field that is not outside (the body's value, its Default or
// null), so it changes it by provenance. A lanyard whose get row shows note alone and whose edit row lists note: the PUT of what the GET showed
// would wipe the write-only memo, so the row refuses it (403) and memo keeps its value; a PATCH of note leaves memo out and commits, memo kept;
// a PATCH that names memo is refused, as before.
func TestAReplaceChangesAHiddenWriteOnlyField(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		rows := `{"key":"create","when":{"field":"$request.action","eq":"create"},"then":{"effect":"allow"}},` +
			`{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow","fields":["note"]}},` +
			`{"key":"edit","when":{"field":"$request.action","in":["patch","update"]},"then":{"effect":"allow","fields":["note"]}}`
		seed := WithSeed([]byte(`[{"name":"m-lanyard","resource":"lanyard","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + rows + `]}}]`))
		a, ts := mk(t, []Interface{Lanyard{}}, seed)
		c, _, b := hdo(t, "POST", ts.URL+"/lanyards", `{"imm":42,"note":"n","memo":"secret"}`)
		if c != 201 {
			t.Fatalf("create a lanyard: %d %s", c, b)
		}
		one := ts.URL + "/lanyards/" + idOf(t, b)
		memo := func(what string) {
			t.Helper()
			var rec model.Record
			if err := a.store.View(t.Context(), func(tx model.Tx) (err error) {
				rec, _, err = tx.Get("lanyard", one[strings.LastIndex(one, "/")+1:])
				return err
			}); err != nil || rec["memo"] != "secret" {
				t.Errorf("%s: the stored memo is %v (%v), want secret", what, rec["memo"], err)
			}
		}
		rec, v := getMeter(t, one)
		if c, _, b := hdo(t, "PUT", one, putOf(rec, "note", `"m"`), "If-Match", v); c != 403 {
			t.Errorf("a PUT of what the GET showed, which leaves the hidden memo out: %d %s, want 403", c, b)
		}
		memo("the refused PUT")
		if c, _, b := hdo(t, "PATCH", one, `{"memo":"x"}`, "If-Match", v, "Content-Type", "application/merge-patch+json"); c != 403 {
			t.Errorf("a PATCH of memo: %d %s, want 403", c, b)
		}
		if c, _, b := hdo(t, "PATCH", one, `{"note":"m"}`, "If-Match", v, "Content-Type", "application/merge-patch+json"); c != 200 {
			t.Errorf("a PATCH of note that leaves the hidden memo out: %d %s, want 200", c, b)
		}
		memo("the PATCH of note")
	})
}

// Coupon holds a Secret pin and a z0-made digest code with its hint beside a plain title and note.
type Coupon struct{ Schema }

func (Coupon) Fields() []Field {
	return []Field{String("title").MaxLen(20), String("note").MaxLen(20).Optional(), String("pin").MaxLen(20).Optional().Secret(),
		String("code").Digest("c_"), String("hint").HintOf("code", 6)}
}

// MaskWrite Go-must 6 (review M-4 of 18.62, delta 3): a replace keeps an unsent Secret or z0-made field (keepSecrets), so it does not change
// one the caller's mask hides. A coupon whose get row shows title and note and whose edit row lists note: the PUT of what the GET showed,
// with a new note, commits and keeps the stored pin, code and hint.
func TestAReplaceKeepsAHiddenSecretAndDigest(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		rows := `{"key":"create","when":{"field":"$request.action","eq":"create"},"then":{"effect":"allow"}},` +
			`{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow","fields":["title","note"]}},` +
			`{"key":"edit","when":{"field":"$request.action","in":["patch","update"]},"then":{"effect":"allow","fields":["note"]}}`
		seed := WithSeed([]byte(`[{"name":"m-coupon","resource":"coupon","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + rows + `]}}]`))
		f := newScoped(t, mk, []Interface{Coupon{}}, seed)
		const tok = "u|coupons:create coupons:read coupons:update"
		c, _, b := f.call(tok, "POST", "/coupons", `{"title":"t","note":"n","pin":"1234"}`)
		if c != 201 {
			t.Fatalf("create a coupon: %d %s", c, b)
		}
		id := idOf(t, b)
		rawSet(t, f.app, "coupon", "/coupons/"+id, map[string]any{"code": model.DigestHex("c_known"), "hint": "c_know"}) // as an activate leaves it
		stored := func() model.Record {
			t.Helper()
			var rec model.Record
			if err := f.app.store.Do(t.Context(), func(tx model.Tx) (err error) { // a write's read: the sealed pin opened
				rec, _, err = tx.Get("coupon", id)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			return rec
		}
		before := stored()
		c, _, b = f.call(tok, "GET", "/coupons/"+id, "")
		var rec map[string]any
		if err := json.Unmarshal([]byte(b), &rec); err != nil || c != 200 {
			t.Fatalf("GET a coupon: %d %s", c, b)
		}
		kept := []string{"pin", "code", "hint"}
		for _, name := range kept {
			if _, has := rec[name]; has {
				t.Fatalf("the GET shows the hidden %s: %s", name, b)
			}
		}
		if c, _, b := f.call(tok, "PUT", "/coupons/"+id, `{"title":"`+fmt.Sprint(rec["title"])+`","note":"n2"}`, "If-Match", `"`+fmt.Sprint(rec["version"])+`"`); c != 200 {
			t.Errorf("a PUT of what the GET showed with a new note, beside a hidden Secret and digest: %d %s, want 200", c, b)
		}
		after := stored()
		for _, name := range kept {
			if before[name] == nil || fmt.Sprint(after[name]) != fmt.Sprint(before[name]) {
				t.Errorf("the hidden %s after the PUT: %v, want %v", name, after[name], before[name])
			}
		}
		if after["note"] != "n2" {
			t.Errorf("the note after the PUT: %v, want n2", after["note"])
		}
	})
}

// Plaque is a Placard whose get row hides its edge: customer_id is write-only to its clients.
type Plaque struct{ Schema }

func (Plaque) Fields() []Field { return Placard{}.Fields() }
func (Plaque) Edges() []Edge   { return []Edge{To("customer", Customer{}).Optional()} }

// MaskWrite Go-must 6 (ref_by_value_breaks; RefScope amended): for a Ref the caller's mask hides, the write changes it when the body names it.
// A PATCH that sends the stored target again asks the token's customers:read as one that names another target does, so a right and a wrong
// guess get one answer; with customers:read it commits, and a PATCH that leaves it out asks nothing. (A shown Ref sent again asks nothing:
// TestAnUnchangedReferenceOfAWriteAsksNoReadScope.)
func TestAHiddenReferenceNamedAgainAsksItsReadScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		seed := WithSeed([]byte("[" + guardTable("plaque", `,"fields":["name"]`, `["create","patch","update"]`) + "," + guardTable("customer", "", `["create"]`) + "]"))
		f := newScoped(t, mk, []Interface{Customer{}, Plaque{}}, seed)
		var ids []string
		for _, name := range []string{"c", "o"} {
			_, _, b := f.call("admin|customers:create", "POST", "/customers", `{"name":"`+name+`"}`)
			ids = append(ids, idOf(t, b))
		}
		c, _, b := f.call("admin|plaques:create customers:read", "POST", "/plaques", `{"name":"p","customer_id":"`+ids[0]+`"}`)
		if c != 201 {
			t.Fatalf("the plaque: %d %s", c, b)
		}
		path := "/plaques/" + idOf(t, b)
		version := 1
		patch := func(tok, body string) (int, string) {
			c, _, b := f.call(tok, "PATCH", path, body, "If-Match", `"`+strconv.Itoa(version)+`"`, "Content-Type", "application/merge-patch+json")
			if c == 200 {
				version++
			}
			return c, b
		}
		var guesses []string
		for _, id := range ids {
			c, b := patch("u|plaques:patch", `{"customer_id":"`+id+`"}`)
			if c != 400 || !strings.Contains(b, `"unknown_reference"`) {
				t.Errorf("a PATCH that names the hidden Ref (%s), no customers:read: %d %s, want 400 unknown_reference", id, c, b)
			}
			guesses = append(guesses, b)
		}
		if guesses[0] != guesses[1] {
			t.Errorf("the right and the wrong guess of a hidden Ref answer apart: %s and %s", guesses[0], guesses[1])
		}
		if c, b := patch("u|plaques:patch customers:read", `{"customer_id":"`+ids[0]+`"}`); c != 200 {
			t.Errorf("a PATCH that names the hidden Ref, with customers:read: %d %s, want 200", c, b)
		}
		if c, b := patch("u|plaques:patch", `{"name":"n"}`); c != 200 {
			t.Errorf("a PATCH that leaves the hidden Ref out: %d %s, want 200", c, b)
		}
	})
}
