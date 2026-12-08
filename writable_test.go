// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	decide "github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
)

// Wslip is the resource of the tests of the `writable` member of the patch control.
type Wslip struct{ Schema }

func (Wslip) Fields() []Field {
	return []Field{String("title").MaxLen(20), String("note").MaxLen(20).Default(""), Int("amount"), Int("rank").Default(0), String("memo").MaxLen(20).Optional()}
}

// wRow is a row of the table of wslips: on these actions (a JSON list), with the conditions conds, giving fields (a JSON list, "" for none listed).
func wRow(key, effect, actions, fields string, conds ...string) string {
	all := append([]string{`{"field":"$request.action","in":` + actions + `}`}, conds...)
	then := `"effect":"` + effect + `"`
	if fields != "" {
		then += `,"fields":` + fields
	}
	return `{"key":"` + key + `","when":{"all":[` + strings.Join(all, ",") + `]},"then":{` + then + `}}`
}

const (
	wCreate = `{"key":"create","when":{"field":"$request.action","eq":"create"},"then":{"effect":"allow"}}`
	patchA  = `["patch"]`
	readA   = `["get","list"]`
	wTable  = `[{"name":"wslips","resource":"wslip","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
		`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + wCreate + `,`
	wBody = `{"title":"t","note":"n","amount":50,"rank":1}`
)

// wSeed is the seed of a table of wslips of rows (and the row that lets everyone create).
func wSeed(rows ...string) Option { return WithSeed([]byte(wTable + strings.Join(rows, ",") + `]}}]`)) }

// wApp serves wslips under the rows.
func wApp(t *testing.T, mk appMaker, rows ...string) *httptest.Server {
	t.Helper()
	_, ts := mk(t, []Interface{Wslip{}}, wSeed(rows...))
	return ts
}

func newWslip(t *testing.T, ts *httptest.Server, body string, hdr ...string) string {
	t.Helper()
	code, _, out := hdo(t, "POST", ts.URL+"/wslips", body, hdr...)
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(out), &rec); code != 201 || err != nil {
		t.Fatalf("create: %d %s", code, out)
	}
	return rec.ID
}

// patchOf is the patch control of the wslip as the document draws it: present says the control is offered, writable says its member is
// there, and names are its fields.
func patchOf(t *testing.T, ts *httptest.Server, id string, hdr ...string) (present, writable bool, names []string) {
	t.Helper()
	code, _, out := hdo(t, "GET", ts.URL+"/wslips/"+id, "", append([]string{"Accept", "application/vnd.z0+json"}, hdr...)...)
	var d struct {
		Controls map[string]map[string]json.RawMessage `json:"_controls"`
	}
	if code != 200 || json.Unmarshal([]byte(out), &d) != nil {
		t.Fatalf("get: %d %s", code, out)
	}
	c, present := d.Controls["patch"]
	raw, writable := c["writable"]
	if writable && (string(raw) == "null" || json.Unmarshal(raw, &names) != nil || names == nil) {
		t.Fatalf("the member is not a list: %s", out)
	}
	return present, writable, names
}

func wantWritable(t *testing.T, ts *httptest.Server, id string, want ...string) {
	t.Helper()
	present, writable, names := patchOf(t, ts, id)
	if !present || !writable || !slices.Equal(names, want) {
		t.Errorf("patch offered %v, writable member %v %v, want %v", present, writable, names, want)
	}
}

func wantNoMember(t *testing.T, ts *httptest.Server, id string) {
	t.Helper()
	if present, writable, names := patchOf(t, ts, id); !present || writable {
		t.Errorf("patch offered %v, writable member %v %v, want the control with no member", present, writable, names)
	}
}

type wPatch struct {
	id, body string
	code     int
	row      string // the key the refusal names; "" for none
}

func wantPatches(t *testing.T, ts *httptest.Server, cs ...wPatch) {
	t.Helper()
	for _, c := range cs {
		_, h, _ := hdo(t, "GET", ts.URL+"/wslips/"+c.id, "")
		code, _, out := hdo(t, "PATCH", ts.URL+"/wslips/"+c.id, c.body, "Content-Type", "application/merge-patch+json", "If-Match", h.Get("ETag"))
		if code != c.code || !strings.Contains(out, c.row) {
			t.Errorf("patch %s: %d %s, want %d %q", c.body, code, out, c.code, c.row)
		}
	}
}

// The member grants nothing: the patch is judged anew. Listed amount, a deny row on the amount the write leaves refuses it (403 with the
// row), a row on $new against $old refuses a raise; a field the member does not list (given by the patch rows, hidden by the get) passes.
func TestWritableHintOnly(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		for _, deny := range []struct{ key, cond, refused string }{
			{"cap", `{"field":"amount","gt":100}`, `{"amount":200}`},
			{"no-raise", `{"field":"$new.amount","gt":{"ref":"$old.amount"}}`, `{"amount":60}`},
		} {
			ts := wApp(t, mk,
				wRow("read", "allow", readA, `["title","amount","rank"]`),
				wRow("edit", "allow", patchA, `["title","amount","note"]`),
				wRow(deny.key, "deny", patchA, "", deny.cond))
			id := newWslip(t, ts, wBody)
			wantWritable(t, ts, id, "title", "amount")
			wantPatches(t, ts, wPatch{id, deny.refused, 403, deny.key}, wPatch{id, `{"amount":40}`, 200, ""}, wPatch{id, `{"note":"hidden"}`, 200, ""})
		}
	})
}

// The list is the union of the fields of the TRUE allow rows of the patch: a row that is false on the record, and one that cannot be
// judged, give nothing (and the unjudgeable one never frees). A shown field outside the list is refused by the default.
func TestWritableCovers(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		ts := wApp(t, mk,
			wRow("read", "allow", readA, ""),
			wRow("edit", "allow", patchA, `["title","amount"]`),
			wRow("edit-rank", "allow", patchA, `["rank"]`, `{"field":"note","eq":"x"}`),
			wRow("edit-memo", "allow", patchA, "", `{"field":"memo","eq":"x"}`))
		plain, ranked := newWslip(t, ts, wBody), newWslip(t, ts, `{"title":"t","note":"x","amount":50}`)
		wantWritable(t, ts, plain, "title", "amount")
		wantWritable(t, ts, ranked, "title", "amount", "rank")
		wantPatches(t, ts, wPatch{plain, `{"title":"u","amount":5}`, 200, ""}, wPatch{plain, `{"rank":3}`, 403, "default"},
			wPatch{plain, `{"note":"z"}`, 403, "default"}, wPatch{ranked, `{"rank":3}`, 200, ""}, wPatch{ranked, `{"note":"z"}`, 403, "default"})
	})
}

// A field the get hides is never listed, even one the patch rows give; a get that shows everything leaves the patch's list as it is.
func TestWritableMasked(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		hidden := wApp(t, mk, wRow("read", "allow", readA, `["title","amount","rank"]`), wRow("edit", "allow", patchA, `["title","note"]`))
		wantWritable(t, hidden, newWslip(t, hidden, wBody), "title")
		shown := wApp(t, mk, wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, `["title"]`))
		wantWritable(t, shown, newWslip(t, shown, wBody), "title")
	})
}

// No member when nothing limits a field: no row lists fields; a true free row beside a true limiting row, on the patch and on the get.
// One side limiting (the patch's rows, or the get's) makes the member.
func TestWritableFree(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		for _, c := range []struct {
			name string
			rows []string
			want []string // nil: no member
		}{
			{"none list", []string{wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, "")}, nil},
			{"free beside limiting", []string{wRow("read", "allow", readA, ""), wRow("read-t", "allow", readA, `["title"]`),
				wRow("edit", "allow", patchA, ""), wRow("edit-t", "allow", patchA, `["title"]`)}, nil},
			{"patch limits", []string{wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, `["title"]`)}, []string{"title"}},
			{"get limits", []string{wRow("read", "allow", readA, `["title","amount"]`), wRow("edit", "allow", patchA, "")}, []string{"title", "amount"}},
		} {
			ts := wApp(t, mk, c.rows...)
			id := newWslip(t, ts, wBody)
			if c.want == nil {
				wantNoMember(t, ts, id)
			} else {
				wantWritable(t, ts, id, c.want...)
			}
			if t.Failed() {
				t.Fatalf("case %q", c.name)
			}
		}
	})
}

// Fail closed: a control the rule leaves out has no member; a control that stays with no verdict (a deny row no row decides, a token that
// lacks the scope of the patch: the server answers its 403 on submit) offers no field, and never the absent member that says every one.
func TestWritableFailClosed(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		none := wApp(t, mk, wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, "", `{"field":"note","eq":"other"}`))
		if present, writable, _ := patchOf(t, none, newWslip(t, none, wBody)); present || writable {
			t.Errorf("the only allow row is false: patch offered %v with a member %v", present, writable)
		}
		undecided := wApp(t, mk, wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, ""), wRow("deny-memo", "deny", patchA, "", `{"field":"memo","eq":"x"}`))
		// a deny row no row decides (a NULL memo): the probe has no verdict, so the control stays with the empty list (a hint, never the
		// absent member that says every field); the write itself is refused, as it was
		id := newWslip(t, undecided, wBody)
		present, writable, names := patchOf(t, undecided, id)
		if !present || !writable || len(names) != 0 {
			t.Errorf("an undecided deny row: patch offered %v with a member %v %v, want the control with writable []", present, writable, names)
		}
		wantPatches(t, undecided, wPatch{id, `{"title":"u"}`, 403, "deny-memo"})
		verify := func(_ context.Context, tok string) (Principal, error) {
			return Principal{Actor: "u-" + tok, Kind: KindPerson, Scopes: []string{"wslips:read", "wslips:create"}, Audience: bothAud, CheckScopes: true}, nil
		}
		_, ts := mk(t, []Interface{Wslip{}}, WithAuth(authRes, verify, "https://idp.example.com"),
			wSeed(wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, "")))
		bearer := []string{"Authorization", "Bearer a"}
		present, writable, names = patchOf(t, ts, newWslip(t, ts, wBody, bearer...), bearer...)
		if !present || !writable || len(names) != 0 {
			t.Errorf("a token without the scope: patch offered %v, member %v %v, want the control with writable []", present, writable, names)
		}
	})
}

// The probe's one evaluation gives the list: the rule is asked as many times with the rows' fields as without.
func TestWritableNoExtraWork(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		run := func(patchFields string) (asks int) {
			decide.Assembled = func(j *decide.Judge) {
				j.Around = func(_ string, rule model.Rule) model.Rule {
					return func(ctx context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
						if req.Op == model.OpPatch {
							asks++
						}
						return rule(ctx, rd, req)
					}
				}
			}
			defer func() { decide.Assembled = nil }()
			ts := wApp(t, mk, wRow("read", "allow", readA, ""),
				wRow("edit", "allow", patchA, patchFields, `{"field":"title","eq":"t"}`),
				wRow("edit-memo", "allow", patchA, patchFields, `{"field":"memo","eq":"x"}`))
			id := newWslip(t, ts, wBody)
			asks = 0
			patchOf(t, ts, id)
			return asks
		}
		without, with := run(""), run(`["title"]`)
		if without != 1 || with != without {
			t.Errorf("rule asks of the patch of one probe: %d without fields, %d with; want 1 and the same", without, with)
		}
	})
}
