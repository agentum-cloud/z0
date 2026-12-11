// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/postgres"
)

type Dept struct{ Schema }

func (Dept) Fields() []Field { return []Field{String("name").MaxLen(50).Optional()} }
func (Dept) Edges() []Edge   { return []Edge{To("parent", Dept{}).Optional()} }

// A write that sets a self edge past z0.policy.path_depth is a 422 chain_too_deep that names the field and no number (the caller may not
// read the records above the parent: K and a depth would measure them), by POST, PUT and PATCH, and the setting is what the check reads.
func TestAWriteThatPassesThePathDepthIsA422(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Dept{}}, WithSettings(sMax), withSource(map[string]string{"z0.policy.path_depth": "2"}))
	make := func(parent string) (int, string, string) {
		body := `{}`
		if parent != "" {
			body = `{"parent_id":"` + parent + `"}`
		}
		code, b := send(t, "POST", ts.URL+"/depts", body, "")
		var rec struct{ ID string }
		_ = json.Unmarshal([]byte(b), &rec)
		return code, b, rec.ID
	}
	_, _, a := make("")
	_, _, b := make(a)
	c1, _, c := make(b) // two steps below a: exactly K
	if c1 != 201 {
		t.Fatalf("a chain of K steps: %d", c1)
	}
	code, body, _ := make(c)
	var p struct{ Detail string }
	_ = json.Unmarshal([]byte(body), &p)
	if code != 422 || !strings.Contains(body, `"chain_too_deep"`) || strings.ContainsAny(p.Detail, "0123456789") || !strings.Contains(p.Detail, "parent_id") {
		t.Errorf("a create K + 1 steps down: %d %s", code, body)
	}
	_, _, d := make("")
	if code, body := send(t, "PATCH", ts.URL+"/depts/"+d, `{"parent_id":"`+c+`"}`, "", "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); code != 422 || !strings.Contains(body, `"chain_too_deep"`) {
		t.Errorf("a patch under the leaf: %d %s", code, body)
	}
}

// Two moves that are each within K alone and together pass it: both run at SERIALIZABLE, so one of them is retried, sees the other and is
// refused. A chain b0 <- c0 <- c1 <- a0 <- a1 would have a1 four steps down; K is 3.
func TestTwoMovesThatTogetherPassTheDepthAreNotBothKept(t *testing.T) {
	t.Parallel()
	ts := pgServer(t, []Interface{Dept{}}, "3", nil)
	post := func(parent string) string {
		body := `{}`
		if parent != "" {
			body = `{"parent_id":"` + parent + `"}`
		}
		code, b := send(t, "POST", ts.URL+"/depts", body, "")
		var rec struct{ ID string }
		if err := json.Unmarshal([]byte(b), &rec); err != nil || code != 201 {
			t.Fatalf("POST %s: %d %s", body, code, b)
		}
		return rec.ID
	}
	for trial := range 8 {
		b0, c0 := post(""), post("")
		c1 := post(c0)
		a0 := post("")
		post(a0)
		var wg sync.WaitGroup
		codes := make([]int, 2)
		for i, mv := range [][2]string{{a0, c1}, {c0, b0}} { // a0 under c1; c0 under b0
			wg.Add(1)
			go func() {
				defer wg.Done()
				codes[i], _ = send(t, "PATCH", ts.URL+"/depts/"+mv[0], `{"parent_id":"`+mv[1]+`"}`, "", "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")
			}()
		}
		wg.Wait()
		if ok := codes[0] == 200 && codes[1] == 422 || codes[0] == 422 && codes[1] == 200; !ok {
			t.Errorf("trial %d: the two moves answered %v, want one 200 and one 422", trial, codes)
		}
	}
}

// pgServer serves schemas on a scratch PostgreSQL database with z0.policy.path_depth set to k; a non-nil tr sees every statement.
func pgServer(t *testing.T, schemas []Interface, k string, tr pgx.QueryTracer) *httptest.Server {
	t.Helper()
	return pgServerAt(t, scratch(t), schemas, k, tr)
}

// pgServerAt is pgServer on the scratch database url, which the test may also write to.
func pgServerAt(t *testing.T, url string, schemas []Interface, k string, tr pgx.QueryTracer) *httptest.Server {
	t.Helper()
	exec(t, url, seededDDL(t, schemas))
	opts := []Option{WithSettings(sMax), withSource(map[string]string{"z0.policy.path_depth": k})}
	if tr != nil {
		cfg, err := postgres.Config(url)
		if err != nil {
			t.Fatal(err)
		}
		cfg.ConnConfig.Tracer = tr
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close) // after the server's cleanup below
		opts = append(opts, WithPool(pool))
	}
	a, err := newEnv(envOf("DATABASE_URL", url), schemas, append(allowAllSeed(schemas), opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	return ts
}

// DeptLink is a join resource of depts with the unique pair (child, parent): a link is checked at write.
type DeptLink struct{ Schema }

func (DeptLink) Fields() []Field { return nil }
func (DeptLink) Edges() []Edge {
	return []Edge{To("child", Dept{}), To("parent", Dept{}).Ref("child_links")}
}
func (DeptLink) Indexes() []Index { return []Index{Unique("child", "parent")} }

// Transfer is two edges to one resource with no unique pair, an event: it is not checked at write.
type Transfer struct{ Schema }

func (Transfer) Fields() []Field { return nil }
func (Transfer) Edges() []Edge   { return []Edge{To("from", Dept{}), To("to", Dept{}).Ref("incoming")} }

var linkSchemas = []Interface{Dept{}, DeptLink{}, Transfer{}}

// A link of a join resource that would put a walk over K (2 here) is a 422 chain_too_deep, by the steps above its parent and by the
// height below its child, and a restored link is checked as a new one; a transfers(from, to) with no unique pair is not checked.
func linksPastK(t *testing.T, url string) {
	t.Helper()
	post := func(path, body string) (int, string) {
		code, b := send(t, "POST", url+path, body, "")
		var rec struct{ ID string }
		_ = json.Unmarshal([]byte(b), &rec)
		return code, rec.ID
	}
	f := make([]string, 5)
	for i := range f {
		_, f[i] = post("/depts", `{}`)
	}
	link := func(child, parent string) (int, string) {
		return post("/dept_links", `{"child_id":"`+child+`","parent_id":"`+parent+`"}`)
	}
	if c1, _ := link(f[1], f[0]); c1 != 201 {
		t.Fatalf("a first link: %d", c1)
	}
	c2, l2 := link(f[2], f[1]) // f2 is two steps below f0: exactly K
	if c2 != 201 {
		t.Fatalf("a chain of K steps: %d", c2)
	}
	if code, _ := link(f[3], f[2]); code != 422 {
		t.Errorf("a link K + 1 steps above f3: %d", code)
	}
	if code, _ := link(f[0], f[4]); code != 422 {
		t.Errorf("a link that puts f2 K + 1 steps below f4: %d", code)
	}
	if code, b := send(t, "DELETE", url+"/dept_links/"+l2, "", "", "If-Match", `"1"`); code != 204 {
		t.Fatalf("an unlink: %d %s", code, b)
	}
	if code, _ := link(f[3], f[2]); code != 201 {
		t.Errorf("a link once the chain is cut: %d", code)
	}
	if code, b := send(t, "POST", url+"/dept_links/"+l2+"/restore", "", "", "If-Match", `"2"`); code != 422 || !strings.Contains(b, `"chain_too_deep"`) {
		t.Errorf("a restore that puts f3 K + 1 steps below f0: %d %s", code, b)
	}
	for i := range 4 {
		if code, _ := post("/transfers", `{"from_id":"`+f[i+1]+`","to_id":"`+f[i]+`"}`); code != 201 {
			t.Errorf("transfer %d of a chain past K: %d", i, code)
		}
	}
}

func TestALinkThatPassesThePathDepthIsA422(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, linkSchemas, WithSettings(sMax), withSource(map[string]string{"z0.policy.path_depth": "2"}))
	linksPastK(t, ts.URL)
}

func TestALinkThatPassesThePathDepthIsA422InPostgreSQL(t *testing.T) {
	t.Parallel()
	linksPastK(t, pgServer(t, linkSchemas, "2", nil).URL)
}

// linkReads counts the statements that name dept_links while on is set.
type linkReads struct {
	on atomic.Bool
	n  atomic.Int64
}

func (r *linkReads) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if r.on.Load() && strings.Contains(d.SQL, "dept_links") {
		r.n.Add(1)
	}
	return ctx
}

func (*linkReads) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// the write rides a batch (an announcement and the insert): each statement of it is counted too
func (*linkReads) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	return ctx
}
func (r *linkReads) TraceBatchQuery(ctx context.Context, c *pgx.Conn, d pgx.TraceBatchQueryData) {
	r.TraceQueryStart(ctx, c, pgx.TraceQueryStartData{SQL: d.SQL})
}
func (*linkReads) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}

// On 5,000 depts and 50,000 random links (K = 64) a link is checked by two level walks, one statement each, that read each link once (the
// Go walk of one List per level ran a statement per level and took 3 to 5 s), and a link under a chain of 64 is still refused. The
// statements that name dept_links are counted, not timed: a count does not move with the load of the machine.
func TestALinkOnADenseGraphIsCheckedFast(t *testing.T) {
	t.Parallel()
	reads := &linkReads{}
	url := scratch(t)
	ts := pgServerAt(t, url, linkSchemas, "64", reads)
	id := func(group, i int) string { return fmt.Sprintf("00000000-0000-4000-%d000-%012d", group, i) }
	ins := `INSERT INTO %s (id, version, created_at, updated_at%s) SELECT %s, 1, now(), now()%s FROM generate_series(%d, %d) i`
	uid := func(group, col string) string {
		return `format('00000000-0000-4000-` + group + `000-%s', lpad((` + col + `)::int::text, 12, '0'))::uuid`
	}
	exec(t, url,
		fmt.Sprintf(ins, "depts", "", uid("8", "i"), "", 1, 5000),
		fmt.Sprintf(ins, "depts", "", uid("9", "i"), "", 0, 64),
		`INSERT INTO dept_links (id, version, created_at, updated_at, child_id, parent_id) SELECT gen_random_uuid(), 1, now(), now(), c, p
		 FROM (SELECT `+uid("8", "(1 + floor(random() * 5000))")+` c, `+uid("8", "(1 + floor(random() * 5000))")+` p
		       FROM generate_series(1, 50000)) l WHERE c <> p ON CONFLICT DO NOTHING`,
		fmt.Sprintf(ins, "dept_links", ", child_id, parent_id", "gen_random_uuid()", ", "+uid("9", "i + 1")+", "+uid("9", "i"), 0, 63),
		`ANALYZE depts, dept_links`)
	link := func(child, parent string) int {
		code, _ := send(t, "POST", ts.URL+"/dept_links", `{"child_id":"`+child+`","parent_id":"`+parent+`"}`, "")
		return code
	}
	reads.on.Store(true)
	code := link(id(8, 1), id(8, 2))
	reads.on.Store(false)
	if code != 201 {
		t.Fatalf("a link on the dense graph: %d", code)
	}
	if n := reads.n.Load(); n != 3 { // the walk up from the parent, the walk down from the child, the insert
		t.Errorf("a link on the dense graph ran %d statements that name dept_links, want 3", n)
	}
	if code := link(id(9, 0), id(8, 3)); code != 422 { // c0 has 64 levels below it: 1 + 1 + 64 > 64
		t.Errorf("a link above a chain of K: %d", code)
	}
	if code := link(id(8, 4), id(9, 64)); code != 422 { // 64 levels above c64
		t.Errorf("a link under a chain of K: %d", code)
	}
}
