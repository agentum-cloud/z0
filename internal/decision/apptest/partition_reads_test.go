// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/model"
)

// The other ways to ask what a person may do or see: z0.Allowed from app code, the controls of a record, a step-up challenge, the documents
// of the service, an expanded edge, a count of what other people have recorded. None of them tells a person that a record of another
// partition exists.

const hypermedia = "application/vnd.z0+json"

// hm gets path as tok in the hypermedia form and returns the status and the body decoded.
func (w *ptWorld) hm(tok, path string) (int, map[string]any) {
	w.T.Helper()
	code, out := w.Call(tok, "GET", path, "", "Accept", hypermedia)
	var doc map[string]any
	_ = json.Unmarshal(out, &doc)
	return code, doc
}

// itemIDs are the ids of the _items of a hypermedia page, sorted, and the names of the controls of each.
func itemIDs(doc map[string]any) (ids []string, controls map[string][]string) {
	controls = map[string][]string{}
	items, _ := doc["_items"].([]any)
	for _, it := range items {
		m, _ := it.(map[string]any)
		id, _ := m["id"].(string)
		ids = append(ids, id)
		cs, _ := m["_controls"].(map[string]any)
		for name := range cs {
			controls[id] = append(controls[id], name)
		}
		slices.Sort(controls[id])
	}
	slices.Sort(ids)
	return ids, controls
}

// The answer of z0.Allowed to app code that asks for a person is the answer of a real request of the person: yes for a record or a create of
// a partition the person may enter, a refusal for another's. It is asked from inside a request, as a Hook asks.
func TestAllowedAnswersNoAcrossPartitions(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		persons := map[string]z0.Principal{
			"lan": {Actor: w.lan, Kind: z0.KindPerson}, "bea": {Actor: w.bea, Kind: z0.KindPerson},
			"mai": {Actor: w.mai, Kind: z0.KindPerson}, "zed": {Actor: w.zed, Kind: z0.KindPerson},
			"mai for lan": {Actor: w.mai, Via: w.lan, Kind: z0.KindAgent},
		}
		want := map[string][4]bool{ // get A, get B, create in A, create in B
			"lan": {true, false, true, false}, "bea": {false, true, false, true}, "mai": {true, true, true, true},
			"zed": {false, false, false, false}, "mai for lan": {true, false, true, false},
		}
		var ran bool
		got := map[string][4]bool{}
		w.Spy("invoice", func(next model.Rule) model.Rule {
			return func(ctx context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
				if ran || req.Actor != w.lan {
					return next(ctx, rd, req)
				}
				ran = true
				recA, _, errA := rd.Get("invoice", w.invA)
				recB, _, errB := rd.Get("invoice", w.invB)
				if errA != nil || errB != nil {
					t.Error(errA, errB)
				}
				for who, p := range persons {
					var a [4]bool
					for i, q := range []z0.Request{
						{Resource: "invoice", Op: z0.OpGet, Old: recA}, {Resource: "invoice", Op: z0.OpGet, Old: recB},
						{Resource: "invoice", Op: z0.OpCreate, New: map[string]any{"total": int64(1), "firm_id": w.A}},
						{Resource: "invoice", Op: z0.OpCreate, New: map[string]any{"total": int64(1), "firm_id": w.B}},
					} {
						err := z0.Allowed(ctx, q, p)
						if err != nil && !strings.Contains(err.Error(), "forbidden") {
							t.Errorf("%s asks %d: %v, want yes or a refusal", who, i, err)
						}
						a[i] = err == nil
					}
					got[who] = a
				}
				return next(ctx, rd, req)
			}
		})
		if code := w.status(w.lan, "GET", "/invoices/"+w.invA, ""); code != 200 || !ran {
			t.Fatalf("the question was never asked: %d %v", code, ran)
		}
		for who, a := range want {
			if got[who] != a {
				t.Errorf("%s: z0.Allowed says (get A, get B, create in A, create in B) %v, want %v", who, got[who], a)
			}
		}
	})
}

// The controls of a record are the ones its person may use, and the records of another partition are neither listed nor offered: a get of one
// is the 404 of an id that names nothing and holds no control, and no page names an id or a firm of another partition.
func TestControlsAreNotOfferedAcrossPartitions(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		write := []string{"delete", "patch", "update"}
		for _, c := range []struct {
			who, tok string
			want     []string
			other    []string // the ids that must not be named
		}{
			{"lan", w.lan, []string{w.invA}, []string{w.B, w.invB}},
			{"bea", w.bea, []string{w.invB}, []string{w.A, w.invA}},
			{"mai", w.mai, sortedIDs(w.invA, w.invB), nil},
			{"zed", w.zed, nil, []string{w.A, w.B, w.invA, w.invB}},
		} {
			code, doc := w.hm(c.tok, "/invoices")
			ids, controls := itemIDs(doc)
			if code != 200 || !slices.Equal(ids, c.want) {
				t.Errorf("%s lists %v (%d), want %v", c.who, ids, code, c.want)
			}
			for _, id := range ids {
				if !slices.Equal(controls[id], write) {
					t.Errorf("%s: the record %s offers %v, want %v", c.who, id, controls[id], write)
				}
			}
			out, _ := json.Marshal(doc)
			for _, id := range c.other {
				if bytes.Contains(out, []byte(id)) {
					t.Errorf("%s: the page of the invoices names %s of another partition", c.who, id)
				}
			}
		}
		for _, c := range []struct{ who, tok, id string }{{"lan", w.lan, w.invB}, {"bea", w.bea, w.invA}, {"zed", w.zed, w.invA}} {
			code, doc := w.hm(c.tok, "/invoices/"+c.id)
			if _, has := doc["_controls"]; code != 404 || has {
				t.Errorf("%s gets an invoice of another partition: %d %v, want a 404 with no control", c.who, code, doc)
			}
		}
		// the firms a person is offered are the firms of its seats
		for _, c := range []struct {
			tok  string
			want []string
		}{{w.lan, []string{w.A}}, {w.bea, []string{w.B}}, {w.mai, sortedIDs(w.A, w.B)}, {w.zed, nil}} {
			_, doc := w.hm(c.tok, "/firms")
			if ids, _ := itemIDs(doc); !slices.Equal(ids, c.want) {
				t.Errorf("the firms offered: %v, want %v", ids, c.want)
			}
		}
	})
}

// A step-up is the answer to a person who may do the thing with a stronger login: it is given for a record of the person's partitions and
// never for another's, where no login would help and the answer is the 404 or 403 of an id that names nothing.
func TestTheStepUpNeverChallengesAcrossPartitions(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		w.Put("invoice", TableJSON("", RowJSON("mfa", "deny", `{"all":[{"field":"$request.action","in":["create","patch","update","delete"]},{"field":"$request.amr","lacks":"mfa"}]}`),
			RowJSON("all", "allow", `{"field":"$request.action","ne":null}`)))
		challenged := func(code int, hdr map[string][]string) bool {
			return code == 401 && strings.Contains(strings.Join(hdr["Www-Authenticate"], " "), "insufficient_user_authentication")
		}
		tags := map[string]string{w.invA: w.etagOf(w.lan, "/invoices/"+w.invA), w.invB: w.etagOf(w.bea, "/invoices/"+w.invB)} // made by a person who may get it
		patch := func(tok, id string) (int, map[string][]string) {
			code, _, hdr := w.Do(tok, "PATCH", "/invoices/"+id, `{"total":42}`, "If-Match", tags[id])
			return code, hdr
		}
		own := func(tok, id string) { // a person of the partition is asked for a stronger login
			t.Helper()
			if code, hdr := patch(tok, id); !challenged(code, hdr) {
				t.Errorf("a patch of an invoice of the person's own partition: %d %v, want the step-up", code, hdr)
			}
		}
		own("pwd."+w.lan, w.invA)
		own("pwd."+w.mai, w.invB)
		for _, c := range []struct{ who, tok, id string }{{"lan", "pwd." + w.lan, w.invB}, {"bea", "pwd." + w.bea, w.invA}, {"zed", "pwd." + w.zed, w.invA}} {
			code, hdr := patch(c.tok, c.id)
			if code != 404 || len(hdr["Www-Authenticate"]) != 0 {
				t.Errorf("%s patches an invoice of another partition: %d %v, want 404 and no challenge", c.who, code, hdr)
			}
		}
		// a create into another partition is refused for a person who holds no login that would make it right
		if code, _, hdr := w.Do("pwd."+w.lan, "POST", "/invoices", fmt.Sprintf(`{"total":1,"firm_id":%q}`, w.B)); code != 403 || len(hdr["Www-Authenticate"]) != 0 {
			t.Errorf("lan creates in B with a password: %d %v, want a plain 403", code, hdr)
		}
	})
}

// The document of the service, its catalogue and the explorer are one for every person: none holds a record, a firm or a table of a
// partition, and none is shaped by who asks.
func TestOpenAPICatalogueAndExplorerAreTheSameForEveryPartition(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		for _, path := range []string{"/openapi.json", "/catalogue.json", "/_explorer"} {
			var first []byte
			for _, tok := range []string{w.lan, w.bea, w.mai, w.zed, worldOwner} {
				code, out := w.Call(tok, "GET", path, "")
				if code != 200 {
					t.Errorf("%s as %s: %d", path, tok, code)
					continue
				}
				if first == nil {
					first = out
				} else if !bytes.Equal(first, out) {
					t.Errorf("%s differs between the persons (%d and %d bytes)", path, len(first), len(out))
				}
				for _, id := range []string{w.A, w.B, w.invA, w.invB} {
					if bytes.Contains(out, []byte(id)) {
						t.Errorf("%s names %s", path, id)
					}
				}
			}
		}
	})
}

// A record that names a record of another partition (a row written around the API and around the composite key, which the database
// refuses: the test drops the key first) leaves the target out of its expansion for a person who may not get it, and holds it for one who may.
func TestExpandLeavesOutAnotherPartition(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		postgresOnly(t)
		if err := execSQL(t, `ALTER TABLE credits DROP CONSTRAINT credits_invoice_id_fkey`); err != nil {
			t.Fatal(err)
		}
		id := model.NewID()
		if err := execSQL(t, fmt.Sprintf(`INSERT INTO credits (id, version, created_at, updated_at, ref, firm_id, invoice_id) VALUES ('%s', 1, now(), now(), 'raw', '%s', '%s')`, id, w.A, w.invB)); err != nil {
			t.Fatal(err)
		}
		embedded := func(tok, path string) (int, string) {
			code, doc := w.hm(tok, path)
			parts := []any{doc["_embedded"]}
			items, _ := doc["_items"].([]any)
			for _, it := range items {
				m, _ := it.(map[string]any)
				parts = append(parts, m["_embedded"])
			}
			out, _ := json.Marshal(parts)
			return code, string(out)
		}
		for _, path := range []string{"/credits/" + id + "?expand=invoice", "/credits?expand=invoice"} {
			if code, got := embedded(w.lan, path); code != 200 || strings.Contains(got, w.invB) || strings.Contains(got, `"total":20`) {
				t.Errorf("lan expands the invoice of B in %s: %d %s", path, code, got)
			}
			if code, got := embedded(w.mai, path); code != 200 || !strings.Contains(got, w.invB) {
				t.Errorf("mai (A and B) expands the invoice of B in %s: %d %s, want it embedded", path, code, got)
			}
		}
	})
}

// A count that approves a request counts what the asker may see: a record that bea made in B approves nothing for a person of A alone, and
// counts for one who also holds B (the credit with the reference "ok" stands for the approval, and the table of a currency asks for one).
func TestASeatInBApprovesNothingInAForAnAOnlyActor(t *testing.T) {
	aggEach(t, func(t *testing.T, w *aggWorld) {
		w.putAllowWhen(`{"name":"n","value":{"count":{"resource":"credit","where":{"field":"ref","eq":"ok"}}}}`, `{"field":"$input.n","gte":1}`)
		w.create(w.bea, "/credits", fmt.Sprintf(`{"ref":"ok","firm_id":%q,"invoice_id":%q}`, w.B, w.invB))
		for _, c := range []struct {
			who, tok string
			want     bool
		}{{"lan (A alone)", w.lan, false}, {"bea (B)", w.bea, true}, {"mai (A and B)", w.mai, true}, {"zed (none)", w.zed, false}} {
			if got := w.gets(c.tok); got != c.want {
				t.Errorf("%s reads the currency with an approval in B: %v, want %v", c.who, got, c.want)
			}
		}
		w.create(w.lan, "/credits", fmt.Sprintf(`{"ref":"ok","firm_id":%q,"invoice_id":%q}`, w.A, w.invA))
		if !w.gets(w.lan) {
			t.Errorf("lan reads the currency with an approval in A: not allowed")
		}
	})
}
