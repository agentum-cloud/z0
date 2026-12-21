// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package prop

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/decision/apptest"
)

// itemFields are the declared fields of the fixture's item; stage, the last, is its one guarded field (a Strict Enum that the action submit
// moves), and rank the one a list filters and sorts by (Filter, Sort).
var itemFields = []string{"status", "amount", "flag", "owner", "label", "rank", "stage"}

// twinPending are the writes ("<hidden field> <kind of write>") by which develop still tells the twins apart, with the story that closes the
// leak. A listed one must still tell them apart (the test fails when it no longer does: delete the line); an unlisted one never may. Each is
// a line "twins <key>" of testdata/pending.txt, which only shrinks (TestPendingOnlyShrinks). 18.62 (MaskWrite) closed the seven it held.
var twinPending = map[string]string{}

// TestPendingOnlyShrinks: every write twinPending or pathPending lists is a line of testdata/pending.txt, and tools/mergegate fails a branch
// that adds a line to that file (W6-GATES M-4), so a new leak is closed, never listed.
func TestPendingOnlyShrinks(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("testdata/pending.txt")
	if err != nil {
		t.Fatal(err)
	}
	base := map[string]bool{}
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			base[l] = true
		}
	}
	for _, p := range []struct {
		name string
		m    map[string]string
	}{{"twins", twinPending}, {"paths", pathPending}} {
		for k := range p.m {
			if !base[p.name+" "+k] {
				t.Errorf("%q is not in testdata/pending.txt: a new leak is closed, not listed", p.name+" "+k)
			}
		}
	}
}

// TestTwinRecordsAnswerAlikeUnderAMask is MaskWrite's write_noninterference and batch_noninterference (z0-laws main, Z0laws/MaskWrite.lean)
// as a property: for every field of the item that a reader's mask hides, two records that differ only in that field answer the same random
// sequence of writes of that reader (a PATCH, a PUT of its own GET, a /batch patch, the action submit on its route or as /batch's op when
// it does not move the hidden field) with the same status, code, field list and masked body; a guarded hidden field keeps its stored value, and any other is either kept
// on both or written alike on both. The tables are drawn too: the reader's write rows may list fields and refuse by a shown field. A list of
// that reader filtered and sorted by the hidden rank (docs/policy-reference.md: a hidden field reads as empty wherever a client names it)
// places the twins alike before and after their values of rank are swapped. Seeded; a failure prints the seed, the field and the trial.
func TestTwinRecordsAnswerAlikeUnderAMask(t *testing.T) {
	t.Parallel()
	const seed, trials, steps = 20261215, 10, 5
	w := apptest.NewPooledWorld(t)
	rng := rand.New(rand.NewPCG(seed, trials))
	told := map[string]string{}
	writes, lists, sorted := 0, 0, 0
	for _, f := range itemFields {
		for trial := range trials {
			at := fmt.Sprintf("[seed %d, hidden %s, trial %d]", seed, f, trial)
			table := twinTable(rng, f)
			w.Install(table)
			a, b := makeTwins(w, rng, f, at)
			for step := range steps {
				why, kind, both := twinStep(w, rng, f, a, b)
				writes += 2
				if kind == "list" {
					lists++
				}
				if both {
					sorted++
				}
				if why == "" {
					continue
				}
				key := f + " " + kind
				why = fmt.Sprintf("%s step %d: %s\n%s", at, step, why, table)
				if _, ok := twinPending[key]; !ok {
					t.Fatalf("%s (%s)", why, key)
				}
				if told[key] == "" {
					told[key] = why
				}
				break // the twins are apart: the rest of the trial proves nothing
			}
		}
	}
	for key, story := range twinPending {
		if told[key] == "" {
			t.Errorf("the twins answer %q alike now: delete it from twinPending (%s)", key, story)
		} else {
			t.Logf("pending %q (%s): %s", key, story, told[key])
		}
	}
	// two writes a step: at least half the steps ran; the sort is seen only on a page that holds both twins
	if writes < len(itemFields)*trials*steps || lists < trials || sorted < 2 {
		t.Fatalf("the draw is too thin: %d writes committed or refused, %d lists, %d of them holding both twins", writes, lists, sorted)
	}
	t.Logf("%d lists, %d of them holding both twins", lists, sorted)
}

// twinTable is a table under which the reader bob's mask hides f: ann (the owner) does anything and sees everything, bob gets and lists every
// field but f, and bob's write rows are drawn: an allow of the writes (which may list the fields they change, f among them) and perhaps a deny
// that reads a shown field.
func twinTable(rng *rand.Rand, f string) string {
	shown := slices.DeleteFunc(slices.Clone(itemFields), func(x string) bool { return x == f })
	q := func(xs []string) string { b, _ := json.Marshal(xs); return string(b) }
	rows := []string{
		apptest.RowJSON("ann", "allow", `{"field":"$actor.id","eq":"ann"}`),
		apptest.RowJSON("read", "allow", `{"field":"$actor.id","eq":"bob"},{"field":"$request.action","in":["get","list"]}`, `"fields":`+q(shown)),
	}
	if rng.IntN(3) == 0 {
		x := shown[rng.IntN(len(shown))]
		cond := map[string]string{"status": `{"field":"status","eq":"open"}`, "amount": `{"field":"amount","gt":5}`, "flag": `{"field":"flag","eq":true}`,
			"owner": `{"field":"owner","eq":"cat"}`, "label": `{"field":"label","eq":"l1"}`, "rank": `{"field":"rank","gt":4}`, "stage": `{"field":"stage","eq":"review"}`}[x]
		rows = append(rows, apptest.RowJSON("refuse", "deny", `{"field":"$actor.id","eq":"bob"},{"field":"$request.action","in":["patch","update"]},`+cond))
	}
	extra := []string{}
	if rng.IntN(2) == 0 {
		var fs []string
		for _, x := range itemFields {
			if rng.IntN(2) == 0 {
				fs = append(fs, x)
			}
		}
		if len(fs) > 0 { // "fields" names at least one field: an empty list is a fault that closes the table
			extra = append(extra, `"fields":`+q(fs))
		}
	}
	rows = append(rows, apptest.RowJSON("write", "allow", `{"field":"$actor.id","eq":"bob"},{"field":"$request.action","in":["patch","update","submit"]}`, extra...))
	return apptest.TableJSON("", rows...)
}

// twin is a record of a pair: its id and version.
type twin struct{ id, version string }

// makeTwins makes two records, as ann, equal in every field and version but f.
func makeTwins(w *apptest.World, rng *rand.Rand, f, at string) (*twin, *twin) {
	w.T.Helper()
	body := map[string]any{}
	for _, x := range itemFields[:len(itemFields)-1] {
		if v := drawValue(rng, x, false); v != nil {
			body[x] = v
		}
	}
	make1 := func(b map[string]any) *twin {
		raw, _ := json.Marshal(b)
		code, out := w.Setup("ann", "POST", "/items", string(raw))
		if code != 201 {
			w.T.Fatalf("%s: create %s: %d %s", at, raw, code, out)
		}
		rec := decode(out)
		return &twin{rec["id"].(string), fmt.Sprint(rec["version"])}
	}
	a := maps.Clone(body)
	b := maps.Clone(body)
	switch f {
	case "stage": // stage is moved by submit only: a reaches the same version by a patch of the label
		ta := make1(a)
		ann(w, at, "PATCH", ta, `{"label":"l2"}`)
		b["label"] = "l2"
		tb := make1(b)
		ann(w, at, "POST", tb, "{}", "/submit")
		return ta, tb
	default:
		va := drawValue(rng, f, false)
		vb := drawValue(rng, f, false)
		for fmt.Sprint(va) == fmt.Sprint(vb) {
			vb = drawValue(rng, f, false)
		}
		a[f], b[f] = va, vb
		return make1(a), make1(b)
	}
}

// ann writes t as the owner of the table, which must commit.
func ann(w *apptest.World, at, method string, t *twin, body string, suffix ...string) {
	w.T.Helper()
	hdr := []string{"If-Match", `"` + t.version + `"`}
	if method == "PATCH" {
		hdr = append(hdr, "Content-Type", "application/merge-patch+json")
	}
	code, out := w.Setup("ann", method, "/items/"+t.id+strings.Join(suffix, ""), body, hdr...)
	if code/100 != 2 {
		w.T.Fatalf("%s: ann %s %s: %d %s", at, method, body, code, out)
	}
	t.version = fmt.Sprint(stored(w, t)["version"])
}

// drawValue is a value of field x; bad draws one its rules refuse now and then.
func drawValue(rng *rand.Rand, x string, bad bool) any {
	if bad && rng.IntN(6) == 0 {
		return map[string]any{"status": "bogus", "amount": "x", "flag": "no", "owner": strings.Repeat("o", 30), "label": 7, "rank": "x", "stage": "gone"}[x]
	}
	switch x {
	case "rank": // required: never NULL
		return []any{0, 2, 5, 9}[rng.IntN(4)]
	case "status":
		return []any{"new", "open", "closed", nil}[rng.IntN(4)]
	case "amount":
		return []any{0, 3, 6, 11, nil}[rng.IntN(5)]
	case "flag":
		return []any{true, false, nil}[rng.IntN(3)]
	case "owner":
		return []any{"ann", "bob", "cat", nil}[rng.IntN(4)]
	case "label":
		return []any{"l0", "l1", "l2", nil}[rng.IntN(4)]
	}
	return []any{"draft", "review"}[rng.IntN(2)]
}

// answer is what a write tells its caller: the status, the code and the fields of a problem, or the masked record of a success without its
// id and instants.
type answer struct {
	status int
	what   string
}

func answerOf(code int, out []byte) answer {
	m := decode(out)
	if code/100 != 2 {
		var fs []string
		errs, _ := m["errors"].([]any)
		for _, e := range errs {
			em, _ := e.(map[string]any)
			fs = append(fs, fmt.Sprint(em["field"], " ", em["code"]))
		}
		sort.Strings(fs)
		return answer{code, fmt.Sprint(m["code"], fs)}
	}
	if rs, ok := m["results"].([]any); ok && len(rs) == 1 { // a batch: its one result
		r, _ := rs[0].(map[string]any)
		m, _ = r["record"].(map[string]any)
	}
	for _, k := range []string{"id", "created_at", "updated_at"} {
		delete(m, k)
	}
	b, _ := json.Marshal(m)
	return answer{code, string(b)}
}

func decode(out []byte) map[string]any {
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	_ = dec.Decode(&m)
	return m
}

// twinStep sends one drawn write of bob to both twins and checks the answers and the stored f; it returns why they differ ("" when they agree)
// and the kind of the write (patch, put, batch, submit or batchsubmit), or of the read list, with whether its page held both twins.
func twinStep(w *apptest.World, rng *rand.Rand, f string, a, b *twin) (why, kind string, both bool) {
	w.T.Helper()
	before := [2]any{stored(w, a)[f], stored(w, b)[f]}
	body := map[string]any{}
	for range 1 + rng.IntN(3) {
		x := itemFields[rng.IntN(len(itemFields))]
		body[x] = drawValue(rng, x, true)
	}
	kinds := []string{"patch", "put", "batch"}
	if f != "stage" {
		kinds = append(kinds, "submit", "batchsubmit") // the action (its route, /batch's op) moves stage: exempt when stage is the hidden field
	}
	if f == "rank" {
		kinds = append(kinds, "list", "list")
	}
	kind = kinds[rng.IntN(len(kinds))]
	if kind == "list" {
		why, both = twinList(w, rng, f, a, b)
		return why, kind, both
	}
	if kind == "put" { // bob's own GET, edited
		_, out := w.Call("bob", "GET", "/items/"+a.id, "")
		got := decode(out)
		put := map[string]any{}
		for _, x := range itemFields {
			if v, ok := got[x]; ok {
				put[x] = v
			}
		}
		maps.Copy(put, body)
		if rng.IntN(2) == 0 {
			delete(put, f)
		}
		body = put
	}
	raw, _ := json.Marshal(body)
	send := func(t *twin) answer {
		var code int
		var out []byte
		switch kind {
		case "patch":
			code, out = w.Call("bob", "PATCH", "/items/"+t.id, string(raw), "If-Match", `"`+t.version+`"`, "Content-Type", "application/merge-patch+json")
		case "put":
			code, out = w.Call("bob", "PUT", "/items/"+t.id, string(raw), "If-Match", `"`+t.version+`"`)
		case "batch":
			code, out = w.Call("bob", "POST", "/batch", fmt.Sprintf(`{"operations":[{"resource":"items","op":"patch","id":%q,"if_match":%s,"body":%s}]}`, t.id, t.version, raw))
		case "batchsubmit":
			code, out = w.Call("bob", "POST", "/batch", fmt.Sprintf(`{"operations":[{"resource":"items","op":"submit","id":%q,"if_match":%s}]}`, t.id, t.version))
		default:
			code, out = w.Call("bob", "POST", "/items/"+t.id+"/submit", "{}", "If-Match", `"`+t.version+`"`)
		}
		if code/100 == 2 {
			t.version = fmt.Sprint(stored(w, t)["version"])
		}
		return answerOf(code, out)
	}
	ra, rb := send(a), send(b)
	if ra != rb {
		return fmt.Sprintf("a %s of %s answers\n  %d %s\n  %d %s", kind, raw, ra.status, ra.what, rb.status, rb.what), kind, false
	}
	after := [2]any{stored(w, a)[f], stored(w, b)[f]}
	_, named := body[f]
	switch {
	case after == before:
	case f == "stage":
		return fmt.Sprintf("a %s of %s moved the guarded hidden stage: %v -> %v", kind, raw, before, after), kind, false
	case fmt.Sprint(after[0]) != fmt.Sprint(after[1]):
		return fmt.Sprintf("a %s of %s changed the hidden %s apart: %v -> %v", kind, raw, f, before, after), kind, false
	case ra.status/100 == 2 && named && fmt.Sprint(after[0]) != fmt.Sprint(body[f]):
		return fmt.Sprintf("a %s of %s wrote the hidden %s as %v, not as the body says", kind, raw, f, after[0]), kind, false
	}
	return "", kind, false
}

// twinList lists the items as bob, filtered and sorted by the hidden f, then again after ann swapped the twins' values of f; it returns why
// the twins' places (in the page or not, which first) moved or their masked records differ ("" when neither), and whether the first page
// held both twins (only then is their order, the sort, seen).
func twinList(w *apptest.World, rng *rand.Rand, f string, a, b *twin) (string, bool) {
	w.T.Helper()
	filter, ops := "", []string{"", "_ne", "_gt", "_gte", "_lt", "_lte"}
	if i := rng.IntN(len(ops) + 1); i < len(ops) { // else no filter: the page holds both twins, and the sort alone places them
		filter = fmt.Sprintf("%s%s=%v&", f, ops[i], drawValue(rng, f, false))
	}
	q := fmt.Sprintf("/items?limit=200&%ssort=%s%s", filter, []string{"", "-"}[rng.IntN(2)], f)
	places := func() (string, string) { // the twins in page order, and why their masked records differ
		code, out := w.Call("bob", "GET", q, "")
		if code != 200 {
			w.T.Fatalf("bob's list %s: %d %s", q, code, out)
		}
		var page struct{ Items []map[string]any }
		dec := json.NewDecoder(bytes.NewReader(out))
		dec.UseNumber()
		_ = dec.Decode(&page)
		var p string
		seen := map[string]answer{}
		for _, it := range page.Items {
			for role, t := range map[string]*twin{"a": a, "b": b} {
				if it["id"] == t.id {
					p += role
					raw, _ := json.Marshal(it)
					seen[role] = answerOf(200, raw)
				}
			}
		}
		if len(seen) == 2 && seen["a"] != seen["b"] {
			return p, fmt.Sprintf("a list %s shows the twins as %v and %v", q, seen["a"], seen["b"])
		}
		return p, ""
	}
	was, why := places()
	if why != "" {
		return why, len(was) == 2
	}
	va, vb := stored(w, a)[f], stored(w, b)[f]
	swap, _ := json.Marshal(map[string]any{f: vb})
	ann(w, "twin list", "PATCH", a, string(swap))
	swap, _ = json.Marshal(map[string]any{f: va})
	ann(w, "twin list", "PATCH", b, string(swap))
	is, why := places()
	if why == "" && is != was {
		why = fmt.Sprintf("a list %s places the twins (%v, %v) as %q, swapped as %q", q, va, vb, was, is)
	}
	return why, len(was) == 2
}

// stored is the record as ann (who sees every field) reads it.
func stored(w *apptest.World, t *twin) map[string]any {
	w.T.Helper()
	code, out := w.Call("ann", "GET", "/items/"+t.id, "")
	if code != 200 {
		w.T.Fatalf("ann's get of %s: %d %s", t.id, code, out)
	}
	return decode(out)
}
