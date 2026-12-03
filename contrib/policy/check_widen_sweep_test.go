// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"fmt"
	"math/rand"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

// The soundness of the widening search, by sampling: for random pairs of versions the check calls pass or narrows, no request the version in
// force refuses is admitted by the new version. Cells are drawn from every column of the golden tests (the request, the actor, the token, the
// chain, the scopes, the record, the writers); the changes are an added, dropped, edited or merged row, a deny turned to audit or off, a table
// turned to audit, and a wholly new document.

var sweepCells = map[string][]string{
	"action":  {`{"eq":"get"}`, `{"in":["get","list"]}`, `{"eq":"update"}`, `{"in":["create","update","patch"]}`, `{"eq":"pay"}`, `{"ne":"delete"}`, `{"in":["get","list","delete"]}`},
	"kind":    {`{"eq":"person"}`, `{"eq":"agent"}`, `{"eq":"system"}`, `{"eq":"service"}`, `{"in":["person","agent"]}`, `{"ne":"agent"}`, `{"not_in":["system","unknown"]}`, `{"eq":"unknown"}`},
	"token":   {`{"eq":"session"}`, `{"in":["access","key"]}`, `{"ne":"key"}`},
	"present": {`{"eq":true}`, `{"eq":false}`},
	"creator": {`{"eq":{"ref":"$actor.id"}}`},
	"amount":  {`{"gt":100}`, `{"lt":50}`, `{"between":[0,500]}`, `{"eq":10}`, `{"gte":501}`, `{"lte":0}`},
	"amount2": {`{"gt":10}`, `{"lt":300}`, `{"between":[20,40]}`},
	"rush":    {`{"eq":true}`, `{"eq":false}`},
	"scopes":  {`{"has":"orders:pay"}`, `{"has":"orders:read"}`, `{"lacks":"orders:read"}`},
	"via":     {`{"has":"bot"}`, `{"lacks":"bot"}`},
	"direct":  {`{"eq":true}`, `{"eq":false}`},
	"writers": {`{"includes_actor":true}`},
	"note":    {`{"eq":"a"}`, `{"ne":"a"}`, `{"in":["a","b"]}`, `{"not_in":["a"]}`}, // an open column: NULL, a value no row names; ne is refused by validation, kept to try
	"member":  {`{"exists":[{"field":"role","eq":"admin"}]}`, `{"exists":[{"field":"role","eq":{"ref":"$record.note"}}]}`},
}

type sweepRow struct {
	key, when, effect, more string
}

func (r sweepRow) js() string {
	if r.more == "" {
		return rowL(r.key, r.when, r.effect)
	}
	return rowM(r.key, r.when, r.effect, r.more)
}

// sweepExtra is the column a run puts in place of the second amount (a document holds 12 columns at most): "" keeps it, "direct" is
// $actor.direct, "note" an open column, "member" an exists column.
var sweepExtra string

var sweepExtraCols = map[string]string{
	"direct": `{"key":"direct","title":"Direct","source":"$actor","field":"direct"},`,
	"note":   `{"key":"note","title":"Note","source":"record","field":"note"},`,
	"member": `{"key":"member","title":"Member","source":"exists","field":"membership.order_id"},`,
}

const sweepAmount2 = `{"key":"amount2","title":"A2","source":"record","field":"amount"},`

func sweepRandRow(r *rand.Rand, key string) sweepRow {
	names := make([]string, 0, len(sweepCells))
	for k := range sweepCells {
		if _, extra := sweepExtraCols[k]; k == sweepExtra || !extra && (k != "amount2" || sweepExtra == "") {
			names = append(names, k)
		}
	}
	slices.Sort(names)
	var cells []string
	if r.Intn(5) > 0 {
		cells = append(cells, fmt.Sprintf("%q:%s", "action", sweepCells["action"][r.Intn(len(sweepCells["action"]))]))
	}
	for range r.Intn(3) {
		n := names[r.Intn(len(names))]
		if n != "action" && !slices.ContainsFunc(cells, func(c string) bool { return strings.HasPrefix(c, fmt.Sprintf("%q:", n)) }) {
			cells = append(cells, fmt.Sprintf("%q:%s", n, sweepCells[n][r.Intn(len(sweepCells[n]))]))
		}
	}
	row := sweepRow{key: key, when: "{" + strings.Join(cells, ",") + "}", effect: "allow"}
	switch {
	case r.Intn(10) < 3:
		row.effect = "deny"
	case r.Intn(10) < 2:
		row.more = `"fields":["note"]`
	}
	switch r.Intn(12) {
	case 0:
		row.more = `"mode":"audit"`
	case 1:
		row.more = `"disabled":true`
	}
	return row
}

func sweepDoc(rows []sweepRow, auditTable bool) string {
	var js []string
	for _, x := range rows {
		js = append(js, x.js())
	}
	cs := colsW
	if sweepExtra != "" {
		cs = strings.Replace(colsW, sweepAmount2, sweepExtraCols[sweepExtra], 1)
	}
	d := lintDoc(tbl("orders", "order", cs, "["+strings.Join(js, ",")+"]"))
	if auditTable {
		d = lintDoc(strings.Replace(tbl("orders", "order", cs, "["+strings.Join(js, ",")+"]"), `"title":"T"`, `"title":"T","mode":"audit"`, 1))
	}
	return d
}

// sweepRequest is a random request and record, drawn only from the classes z0 sends (see wit.possible): a visitor, no sign-in, the SYSTEM (no
// actor, kind system), a token held by no actor, and a person, agent or service, or one with no kind, with an actor, a chain and a token (or none). NULL record values, scopes,
// writers, tokens of every kind.
func sweepRequest(r *rand.Rand) (z0.Request, Credential, map[string]any) {
	ops := []string{"get", "list", "create", "update", "patch", "delete", "pay"}
	req := z0.Request{Resource: "order", At: time.Now()}
	if a := ops[r.Intn(len(ops))]; slices.Contains(standardOps, a) {
		req.Op = z0.Op(a)
	} else {
		req.Move = a
	}
	byToken := false // a token held by no actor
	switch r.Intn(6) {
	case 0:
		req.Anonymous = true
	case 1: // no sign-in
	case 2:
		req.Kind = z0.KindSystem
	case 3: // WithPrincipal given an empty Actor
		byToken = true
		req.Kind = z0.Kind([]string{"service", ""}[r.Intn(2)])
		req.Via = []string{"", "bot"}[r.Intn(2)]
	default:
		req.Actor = []string{"u1", "u2"}[r.Intn(2)]
		req.Kind = z0.Kind([]string{"person", "agent", "service", ""}[r.Intn(4)])
		req.Via = []string{"", "", "bot", "other"}[r.Intn(4)]
	}
	switch r.Intn(3) {
	case 0:
		if req.Actor != "" {
			req.Writers = []z0.Author{{Actor: req.Actor}}
		}
	case 1:
		req.Writers = []z0.Author{{Actor: "someone-else"}}
	}
	if (req.Op == z0.OpUpdate || req.Op == z0.OpPatch) && r.Intn(2) == 0 {
		req.Old, req.New = map[string]any{}, map[string]any{}
		for _, c := range [][]string{{"note"}, {"amount"}, {"note", "amount"}}[r.Intn(3)] {
			req.Old[c], req.New[c] = "a", "b"
		}
	}
	cr := Credential{Held: byToken || req.Actor != "" && r.Intn(5) > 0} // an actor holds a token, but for a handler under WithActor and an embedder
	if cr.Held {
		cr.Kind = []string{"session", "access", "key", "oauth", "delegation", "other", ""}[r.Intn(7)]
		for _, s := range []string{"orders:pay", "orders:read", "orders:create"} {
			if r.Intn(2) == 0 {
				cr.Scopes = append(cr.Scopes, s)
			}
		}
		if r.Intn(8) == 0 {
			cr.Scopes = nil
		}
	}
	rec := map[string]any{}
	if n := r.Intn(4); n > 0 { // a note the cells name, or one they do not; absent is NULL
		rec["note"] = []string{"a", "b", "c"}[n-1]
	}
	if r.Intn(4) > 0 {
		rec["amount"] = []int{-1, 0, 1, 10, 49, 50, 100, 101, 500, 501, 10001}[r.Intn(11)]
	}
	if r.Intn(4) > 0 {
		rec["rush"] = r.Intn(2) == 0
	}
	switch r.Intn(3) {
	case 0:
		rec["created_by"] = "u1"
	case 1:
		rec["created_by"] = "u2"
	}
	return req, cr, rec
}

func TestCheckWidenRandomPairsNeverAdmitWhatTheVersionInForceRefuses(t *testing.T) {
	pairs, seeds := 60, []int64{1} // Z0_SWEEP_PAIRS and Z0_SWEEP_SEEDS (a comma list) make it longer
	if s := os.Getenv("Z0_SWEEP_PAIRS"); s != "" {
		pairs, _ = strconv.Atoi(s)
	}
	if s := os.Getenv("Z0_SWEEP_SEEDS"); s != "" {
		seeds = nil
		for _, f := range strings.Split(s, ",") {
			n, _ := strconv.ParseInt(f, 10, 64)
			seeds = append(seeds, n)
		}
	}
	cat := catW(t)
	var judged, proved, misses int
	defer func() { sweepExtra = "" }()
	for _, seed := range seeds {
		for _, extra := range []string{"", "direct", "note", "member"} { // each run has one more column in place of the second amount
			sweepExtra = extra
			r := rand.New(rand.NewSource(seed))
			for p := 0; p < pairs; p++ {
				var old []sweepRow
				for i := range 1 + r.Intn(4) {
					old = append(old, sweepRandRow(r, fmt.Sprintf("r%d", i)))
				}
				nw, auditTable := slices.Clone(old), false
				switch r.Intn(7) {
				case 0:
					nw = slices.Delete(nw, 0, 1)
				case 1:
					nw = append(nw, sweepRandRow(r, "added"))
				case 2:
					nw[r.Intn(len(nw))] = sweepRandRow(r, "r0")
				case 3: // a deny turned to audit, or off
					nw[r.Intn(len(nw))].more = []string{`"mode":"audit"`, `"disabled":true`}[r.Intn(2)]
				case 4:
					auditTable = true
				case 5: // a wholly new document
					nw = nil
					for i := range 1 + r.Intn(4) {
						nw = append(nw, sweepRandRow(r, fmt.Sprintf("r%d", i)))
					}
				default: // a row split in two: the cells of its action cut in halves
					x := nw[r.Intn(len(nw))]
					y := x
					y.key += "b"
					nw = append(nw, y)
				}
				if len(nw) == 0 {
					continue
				}
				oj, nj := sweepDoc(old, false), sweepDoc(nw, auditTable)
				od, e1 := ParseDocument([]byte(oj))
				nd, e2 := ParseDocument([]byte(nj))
				if e1 != nil || e2 != nil || od.Validate(cat) != nil || nd.Validate(cat) != nil {
					continue
				}
				fs, _ := check(cat, []byte(nj), []byte(oj))
				if len(ofCode(fs, "invalid")) > 0 || len(ofCode(fs, "limit")) > 0 {
					continue
				}
				if w := wideningOf(fs, true); w != "pass" && w != "narrows" {
					continue
				}
				judged++
				for range 800 {
					req, cr, rec := sweepRequest(r)
					an, e1 := nd.EvalWith(cat, nil, req, cr, rec)
					ao, e2 := od.EvalWith(cat, nil, req, cr, rec)
					if e1 != nil || e2 != nil || an.Closed != "" || ao.Closed != "" {
						continue
					}
					if proved++; an.Allow && !ao.Allow {
						if misses++; misses < 4 {
							t.Errorf("seed %d: the check says pass or narrows, and this version admits %+v %+v %v which the version in force refuses\nold %s\nnew %s", seed, req, cr, rec, oj, nj)
						}
					}
				}
			}
		}
	}
	t.Logf("%d pairs called pass or narrows, %d requests judged, %d misses", judged, proved, misses)
	if judged == 0 {
		t.Fatal("no pair was judged")
	}
}
