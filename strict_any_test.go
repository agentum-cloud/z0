// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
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
	if c != 400 || !strings.Contains(b, model.CodeMoveRefused) {
		t.Errorf("%s: %d %s, want 400 %s", what, c, b, model.CodeMoveRefused)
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
			if c == 200 || !strings.Contains(b, model.CodeMoveRefused) {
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

// Badge holds, where the get row of its table hides them, a Strict Bool no action sets (vip, promote's Input), an Immutable Int and a
// HookSet String its Hook fills on the create. Lanyard is the same record under another table.
type Badge struct{ Schema }

func (Badge) Fields() []Field {
	return []Field{Bool("vip").Default(false).Strict(), Int("imm").Optional().Immutable(), String("note").MaxLen(60).Optional(), String("hs").MaxLen(20).Optional().HookSet()}
}

func (Badge) Actions() []Action { return []Action{Act("promote").Input("vip")} }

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

// hiddenTable is the table of res whose get and list row shows note alone, and whose other row allows the actions writes (a JSON list).
func hiddenTable(res, writes string) string {
	return `{"name":"m-` + res + `","resource":"` + res + `","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` +
		`{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow","fields":["note"]}},` +
		`{"key":"write","when":{"field":"$request.action","in":` + writes + `},"then":{"effect":"allow"}}]}}`
}

// D235 (review H-1 and M-1 of 18.62): the guards that compare a write with the stored value (a Strict field no action sets, an Immutable
// field, a HookSet field) answer after the rule and the version. A caller whose table hides the field and refuses the patch (a badge) gets
// the rule's 403 whatever the guess and whatever its If-Match; a caller the rule lets patch (a lanyard) gets the 412 of a stale If-Match
// whatever the guess, then the guard's 400 for a changed value and a 200 for the stored one.
func TestAGuardOfAHiddenFieldAnswersAfterTheRuleAndTheVersion(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		seed := WithSeed([]byte("[" + hiddenTable("badge", `["create","promote"]`) + "," + hiddenTable("lanyard", `["create","promote","patch"]`) + "]"))
		_, ts := mk(t, []Interface{Badge{}, Lanyard{}}, seed)
		for _, plural := range []string{"badges", "lanyards"} {
			c, _, b := hdo(t, "POST", ts.URL+"/"+plural, `{"imm":42}`)
			if c != 201 {
				t.Fatalf("create a %s: %d %s", plural, c, b)
			}
			one := ts.URL + "/" + plural + "/" + idOf(t, b)
			if c, _, b := hdo(t, "POST", one+"/promote", `{"vip":true}`, "If-Match", `"1"`); c != 200 {
				t.Fatalf("promote a %s: %d %s", plural, c, b)
			}
			rec, v := getMeter(t, one)
			if rec["vip"] != nil || rec["imm"] != nil || rec["hs"] != nil {
				t.Fatalf("the get of a %s shows a hidden field: %v", plural, rec)
			}
			for _, g := range []struct{ field, wrong, right, code string }{
				{"vip", `false`, `true`, model.CodeMoveRefused},
				{"imm", `41`, `42`, model.CodeImmutable},
				{"hs", `"abd"`, `"abc"`, model.CodeGenerated},
			} {
				for _, guess := range []string{g.wrong, g.right} {
					body := `{"` + g.field + `":` + guess + `}`
					for _, ifMatch := range []string{`"99"`, v} {
						c, _, b := hdo(t, "PATCH", one, body, "If-Match", ifMatch, "Content-Type", "application/merge-patch+json")
						want, code := 403, ""
						switch {
						case plural == "badges":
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
	})
}
