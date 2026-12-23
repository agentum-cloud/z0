// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	decide "github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
)

// Wslip is the resource of the tests of the `writable` member of the patch control.
type Wslip struct{ Schema }

func (Wslip) Fields() []Field {
	return []Field{String("title").MaxLen(20), String("note").MaxLen(20).Default(""), Int("amount"), Int("rank").Default(0).Filter(), String("memo").MaxLen(20).Optional()}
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
	if code != 200 {
		t.Fatalf("get: %d %s", code, out)
	}
	return patchControl(t, out)
}

// patchControl is patchOf of a document: the answer of a get, or of a write that asked for the hypermedia type.
func patchControl(t *testing.T, out string) (present, writable bool, names []string) {
	t.Helper()
	var d struct {
		Controls map[string]map[string]json.RawMessage `json:"_controls"`
	}
	if json.Unmarshal([]byte(out), &d) != nil {
		t.Fatalf("not a document: %s", out)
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
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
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
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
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
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		hidden := wApp(t, mk, wRow("read", "allow", readA, `["title","amount","rank"]`), wRow("edit", "allow", patchA, `["title","note"]`))
		wantWritable(t, hidden, newWslip(t, hidden, wBody), "title")
		shown := wApp(t, mk, wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, `["title"]`))
		wantWritable(t, shown, newWslip(t, shown, wBody), "title")
	})
}

// No member when nothing limits a field: no row lists fields; a true free row beside a true limiting row, on the patch and on the get.
// One side limiting (the patch's rows, or the get's) makes the member.
func TestWritableFree(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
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

// An absent member says "every field", so it never stands beside a mask that hides a field on this record: a get deny row on `rank gt 5`
// hides every field of a record it is true on (the record is no longer a get's), and the patch that makes it so answers a control that
// lists none; the same patch to a record the deny row leaves alone has no member.
func TestWritableAbsentBesideAMask(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		ts := wApp(t, mk, wRow("read", "allow", readA, ""), wRow("hide", "deny", readA, "", `{"field":"rank","gt":5}`), wRow("edit", "allow", patchA, ""))
		for _, c := range []struct {
			rank      string
			wantNames []string // nil: no member
		}{{"3", nil}, {"9", []string{}}} {
			id := newWslip(t, ts, wBody)
			_, h, _ := hdo(t, "GET", ts.URL+"/wslips/"+id, "")
			code, _, out := hdo(t, "PATCH", ts.URL+"/wslips/"+id, `{"rank":`+c.rank+`}`, "Content-Type", "application/merge-patch+json", "If-Match", h.Get("ETag"), "Accept", "application/vnd.z0+json")
			if code != 200 {
				t.Fatalf("patch: %d %s", code, out)
			}
			present, writable, names := patchControl(t, out)
			if !present || writable != (c.wantNames != nil) || len(names) != len(c.wantNames) {
				t.Errorf("rank %s: patch offered %v, member %v %v, want %v", c.rank, present, writable, names, c.wantNames)
			}
		}
	})
}

// Wrec has a field a patch can never change (Immutable) and one it cannot name (Generated).
type Wrec struct{ Schema }

func (Wrec) Fields() []Field {
	return []Field{String("title").MaxLen(20), String("code").MaxLen(8).Immutable(), Int("num").Generated()}
}

// The list names only the fields a patch body may name: not an Immutable one and not a Generated one, though the rows give them and the
// get shows them; and the core refuses a patch that names them.
func TestWritableNamesOnlyWhatAPatchMayName(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		table := strings.NewReplacer(`"wslips"`, `"wrecs"`, `"wslip"`, `"wrec"`).Replace(wTable)
		rows := wRow("read", "allow", readA, `["title","code","num"]`) + `,` + wRow("edit", "allow", patchA, "")
		_, ts := mk(t, []Interface{Wrec{}}, WithSeed([]byte(table+rows+`]}}]`)))
		code, _, out := hdo(t, "POST", ts.URL+"/wrecs", `{"title":"t","code":"c"}`)
		var rec struct{ ID string }
		if err := json.Unmarshal([]byte(out), &rec); code != 201 || err != nil {
			t.Fatalf("create: %d %s", code, out)
		}
		code, h, out := hdo(t, "GET", ts.URL+"/wrecs/"+rec.ID, "", "Accept", "application/vnd.z0+json")
		if present, writable, names := patchControl(t, out); code != 200 || !present || !writable || !slices.Equal(names, []string{"title"}) {
			t.Errorf("get: %d, patch offered %v, member %v %v, want [title]", code, present, writable, names)
		}
		for _, c := range []struct{ body, code string }{{`{"code":"d"}`, "immutable"}, {`{"num":9}`, "generated"}} {
			got, _, out := hdo(t, "PATCH", ts.URL+"/wrecs/"+rec.ID, c.body, "Content-Type", "application/merge-patch+json", "If-Match", h.Get("ETag"))
			if got != 400 || !strings.Contains(out, c.code) {
				t.Errorf("patch %s: %d %s, want 400 %s", c.body, got, out, c.code)
			}
		}
	})
}

// The mask a wrapper adds after the table counts too: under a table that lists no field, the row of a Redacted setting (stamped open by an
// older release) shows no value, so its patch control lists the fields but the value; the row of an open key has no member.
func TestWritableOfARedactedSetting(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		hidden := &Setting[string]{Key: "t.net.hosts", Default: "a", OneOf: []string{"a", "b"}, Live: true, Redacted: true}
		open := &Setting[string]{Key: "t.net.port", Default: "a", OneOf: []string{"a", "b"}, Live: true}
		_, ts := mk(t, []Interface{HidOvr{}}, plugSettingsResource("hid_ovrs"), plugSettings(hidden, open))
		for key, want := range map[string][]string{"t.net.hosts": {"key", "status", "redacted"}, "t.net.port": nil} {
			code, _, out := hdo(t, "POST", ts.URL+"/hid_ovrs", `{"key":"`+key+`","value":"\"b\"","redacted":false}`)
			var rec struct{ ID string }
			if err := json.Unmarshal([]byte(out), &rec); code != 201 || err != nil {
				t.Fatalf("create %s: %d %s", key, code, out)
			}
			code, _, out = hdo(t, "GET", ts.URL+"/hid_ovrs/"+rec.ID, "", "Accept", "application/vnd.z0+json")
			if code != 200 {
				t.Fatalf("get %s: %d %s", key, code, out)
			}
			present, writable, names := patchControl(t, out)
			if !present || writable != (want != nil) || !slices.Equal(names, want) {
				t.Errorf("%s: patch offered %v, member %v %v, want %v", key, present, writable, names, want)
			}
		}
	})
}

// Fail closed: a control the rule leaves out has no member; a control that stays with no verdict (a deny row no row decides, a token that
// lacks the scope of the patch: the server answers its 403 on submit) offers no field, and never the absent member that says every one.
func TestWritableFailClosed(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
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

// A probe with no verdict keeps the control with the empty list: a rule that fails, and a refusal a stronger login lifts (the write is the
// 401 that carries the step-up).
//
//testhygiene:serial writes Assembled, package state other tests share
func TestWritableWithNoVerdict(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		t.Cleanup(func() { decide.Assembled = nil }) // the postgres half is skipped inside wApp, before the reset below: the hook must not outlive the subtest
		// The rule fails only once the app is up: the seed's activation checks the handlers' Needs (z0_flow's among them, a patch of wslip) against
		// the table going in force, and a rule that gives no verdict there refuses the activation (as an API activation is refused); the seed of a
		// failing rule is no longer stored. Around wraps the step's allow too, so the flag keeps the rule whole until the app is up.
		var broken atomic.Bool
		decide.Assembled = func(j *decide.Judge) {
			j.Around = func(_ string, rule model.JudgeFunc) model.JudgeFunc {
				return func(ctx context.Context, rd model.Reader, req model.Request) (model.Verdict, error) {
					if broken.Load() && req.Op == model.OpPatch {
						return model.Deny(), errors.New("the rule failed")
					}
					return rule(ctx, rd, req)
				}
			}
		}
		failing := wApp(t, mk, wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, ""))
		decide.Assembled = nil
		id := newWslip(t, failing, wBody) // a create is no patch
		broken.Store(true)
		t.Cleanup(func() { broken.Store(false) })
		if present, writable, names := patchOf(t, failing, id); !present || !writable || len(names) != 0 {
			t.Errorf("a rule that fails: patch offered %v, member %v %v, want the control with writable []", present, writable, names)
		}
		verify := func(_ context.Context, tok string) (Principal, error) {
			return Principal{Actor: "u-" + tok, Kind: KindPerson, Audience: bothAud, Claims: map[string]any{"amr": []string{"pwd"}}}, nil
		}
		_, ts := mk(t, []Interface{Wslip{}}, WithAuth(authRes, verify, "https://idp.example.com"),
			wSeed(wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, "", `{"field":"$request.amr","has":"mfa"}`)))
		bearer := []string{"Authorization", "Bearer a"}
		if present, writable, names := patchOf(t, ts, newWslip(t, ts, wBody, bearer...), bearer...); !present || !writable || len(names) != 0 {
			t.Errorf("a refusal a stronger login lifts: patch offered %v, member %v %v, want the control with writable []", present, writable, names)
		}
	})
}

// marked adds "anonymous": true to a row built by wRow.
func marked(row string) string { return strings.Replace(row, `,"when"`, `,"anonymous":true,"when"`, 1) }

// A visitor's list comes from the rows that admit a visitor, for the patch and the get alike: a row not marked "anonymous": true
// gives it nothing, and without such a row of the patch the control is left out.
func TestWritableOfAVisitor(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		anon := `{"field":"$request.anonymous","eq":true}`
		verify := func(_ context.Context, tok string) (Principal, error) {
			return Principal{Actor: "u-" + tok, Kind: KindPerson, Audience: bothAud}, nil
		}
		for _, c := range []struct {
			name string
			rows []string
			want []string // nil: no control
		}{
			{"visitor row and a signed-in row", []string{marked(wRow("read", "allow", readA, "", anon)), marked(wRow("edit", "allow", patchA, `["title"]`, anon)),
				wRow("edit-in", "allow", patchA, `["title","note"]`, `{"field":"$actor.present","eq":true}`)}, []string{"title"}},
			{"no row of the patch for a visitor", []string{marked(wRow("read", "allow", readA, "", anon)),
				wRow("edit-in", "allow", patchA, `["title","note"]`, `{"field":"$actor.present","eq":true}`)}, nil},
		} {
			_, ts := mk(t, []Interface{Wslip{}}, WithAuth(authRes, verify, "https://idp.example.com"), WithAnonymous(), wSeed(c.rows...))
			id := newWslip(t, ts, wBody, "Authorization", "Bearer a")
			present, writable, names := patchOf(t, ts, id)
			if present != (c.want != nil) || writable != (c.want != nil) || !slices.Equal(names, c.want) {
				t.Errorf("%s: patch offered %v, member %v %v, want %v", c.name, present, writable, names, c.want)
			}
		}
	})
}

// selects counts the SELECT (and WITH) statements a pool sends: the reads of the document of a get and of the probe of its controls. A pgx tracer, so
// that the count needs no seam in the app (the memo it tests is the engine's, above the store). A statement on z0_outbox is not counted: the
// runner of the app claims once a second, a WITH of its own beside the request.
type selects struct{ n *atomic.Int64 }

func (s selects) count(sql string) {
	if q := strings.ToUpper(strings.TrimSpace(sql)); (strings.HasPrefix(q, "SELECT") || strings.HasPrefix(q, "WITH")) && !strings.Contains(q, `"Z0_OUTBOX"`) { // a path is a recursive WITH
		s.n.Add(1)
	}
}

func (s selects) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	s.count(d.SQL)
	return ctx
}
func (selects) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
func (selects) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	return ctx
}
func (s selects) TraceBatchQuery(_ context.Context, _ *pgx.Conn, d pgx.TraceBatchQueryData) {
	s.count(d.SQL)
}
func (selects) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}

// The list costs no rule call and at most one read for each distinct condition that reads data (through the memo of the probe): with rows
// that give fields on a count of the records of the same rank (two groups of fields on the one aggregate) the get of the document reads
// once more than with rows that list none, and that read serves both.
func TestWritableReadsThroughTheMemo(t *testing.T) {
	t.Parallel()
	const inputs = `[{"name":"n","value":{"count":{"resource":"wslip","where":{"field":"rank","eq":{"ref":"$record.rank"}}}}}]`
	onPostgres(t, func(t *testing.T, _ appMaker) {
		run := func(titleFields, rankFields, amountFields string) (reads int64, names []string) {
			var n atomic.Int64
			mk := func(t *testing.T, s []Interface, o ...Option) (*App, *httptest.Server) {
				return postgresAppWith(t, func(c *pgxpool.Config) { c.ConnConfig.Tracer = selects{&n} }, s, o...)
			}
			rows := []string{wRow("read", "allow", readA, ""),
				wRow("edit", "allow", patchA, titleFields, `{"field":"title","eq":"t"}`),
				wRow("edit-n", "allow", patchA, rankFields, `{"field":"$input.n","gte":1}`),
				wRow("edit-m", "allow", patchA, amountFields, `{"field":"$input.n","gte":2}`)}
			seed := strings.Replace(wTable, `"table":{`, `"table":{"inputs":`+inputs+`,`, 1) + strings.Join(rows, ",") + `]}}]`
			_, ts := mk(t, []Interface{Wslip{}}, WithSeed([]byte(seed)))
			id := newWslip(t, ts, wBody)
			n.Store(0)
			_, _, names = patchOf(t, ts, id)
			return n.Load(), names
		}
		without, _ := run("", "", "")
		with, names := run(`["title"]`, `["rank"]`, `["amount"]`)
		if with != without+1 || !slices.Equal(names, []string{"title", "rank"}) {
			t.Errorf("reads of a get: %d without fields, %d with (want one more); list %v, want [title rank]", without, with, names)
		}
	})
}

// A patch of a stored record under a row that reads the record sends the same SELECTs as under a row that does not: the judge no longer
// reads the record again to test it against the scope (core's admits tests the record the write read, once).
func TestAWriteOfAStoredRecordReadsItOnce(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, _ appMaker) {
		run := func(conds ...string) int64 {
			var n atomic.Int64
			_, ts := postgresAppWith(t, func(c *pgxpool.Config) { c.ConnConfig.Tracer = selects{&n} }, []Interface{Wslip{}},
				wSeed(wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, "", conds...)))
			id := newWslip(t, ts, wBody)
			_, h, _ := hdo(t, "GET", ts.URL+"/wslips/"+id, "")
			n.Store(0)
			if code, _, out := hdo(t, "PATCH", ts.URL+"/wslips/"+id, `{"note":"m"}`, "Content-Type", "application/merge-patch+json", "If-Match", h.Get("ETag")); code != 200 {
				t.Fatalf("patch: %d %s", code, out)
			}
			return n.Load()
		}
		if dependent, plain := run(`{"field":"title","eq":"t"}`), run(); dependent != plain {
			t.Errorf("a patch reads %d times under a row of the record, %d under a row of the request alone", dependent, plain)
		}
	})
}

// Wnode has a self edge, for a `path` input.
type Wnode struct{ Schema }

func (Wnode) Fields() []Field {
	return []Field{String("title").MaxLen(20), String("note").MaxLen(20).Default(""), Int("amount"), Int("rank").Default(0).Filter(), String("memo").MaxLen(20).Optional()}
}
func (Wnode) Edges() []Edge { return []Edge{To("parent", Wnode{}).Optional()} }

// A mask condition that reads a list (a `values` or a `path` input) is read once for a record, however many fields it masks: the get
// shows only the title when no row frees it, and the one free row's condition covers four more fields, and the probe of the patch asks
// it for each of them and for the rows that give fields. The patch control costs one read more than the get without it.
func TestWritableReadsAListOnce(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, _ appMaker) {
		for _, c := range []struct{ name, input, cond string }{
			{"values", `{"name":"v","value":{"values":{"resource":"wnode","field":"id","where":{"field":"rank","eq":{"ref":"$record.rank"}}}}}`, `{"field":"id","in":{"ref":"$input.v"}}`},
			{"path", `{"name":"v","value":{"path":{"resource":"wnode","edge":"parent_id","from":{"ref":"$record.parent_id"}}}}`, `{"field":"parent_id","in":{"ref":"$input.v"}}`},
		} {
			run := func(patchRow bool) int64 {
				var n atomic.Int64
				mk := func(t *testing.T, s []Interface, o ...Option) (*App, *httptest.Server) {
					return postgresAppWith(t, func(cfg *pgxpool.Config) { cfg.ConnConfig.Tracer = selects{&n} }, s, o...)
				}
				rows := []string{wRow("read-t", "allow", readA, `["title"]`), wRow("read", "allow", readA, "", c.cond)}
				if patchRow {
					rows = append(rows, wRow("edit", "allow", patchA, ""))
				}
				table := strings.NewReplacer(`"wslips"`, `"wnodes"`, `"wslip"`, `"wnode"`).Replace(wTable)
				seed := strings.Replace(table, `"table":{`, `"table":{"inputs":[`+c.input+`],`, 1) + strings.Join(rows, ",") + `]}}]`
				_, ts := mk(t, []Interface{Wnode{}}, WithSeed([]byte(seed)))
				post := func(body string) string {
					code, _, out := hdo(t, "POST", ts.URL+"/wnodes", body)
					var rec struct{ ID string }
					if err := json.Unmarshal([]byte(out), &rec); code != 201 || err != nil {
						t.Fatalf("%s: create: %d %s", c.name, code, out)
					}
					return rec.ID
				}
				parent := post(wBody)
				id := post(`{"title":"t","note":"n","amount":50,"rank":1,"parent_id":"` + parent + `"}`)
				n.Store(0)
				code, _, out := hdo(t, "GET", ts.URL+"/wnodes/"+id, "", "Accept", "application/vnd.z0+json")
				if code != 200 {
					t.Fatalf("%s: get: %d %s", c.name, code, out)
				}
				if present, _, _ := patchControl(t, out); present != patchRow {
					t.Fatalf("%s: patch control offered %v, want %v: %s", c.name, present, patchRow, out)
				}
				return n.Load()
			}
			without, with := run(false), run(true)
			if with != without+1 {
				t.Errorf("%s: reads of a get: %d without the patch row, %d with (want one more)", c.name, without, with)
			}
		}
	})
}

// The probe's one evaluation gives the list: the rule is asked as many times with the rows' fields as without.
//
//testhygiene:serial writes Assembled, package state other tests share
func TestWritableNoExtraWork(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		run := func(patchFields string) (asks int) {
			decide.Assembled = func(j *decide.Judge) {
				j.Around = func(_ string, rule model.JudgeFunc) model.JudgeFunc {
					return func(ctx context.Context, rd model.Reader, req model.Request) (model.Verdict, error) {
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
