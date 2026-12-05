// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
)

type Dept struct{ Schema }

func (Dept) Fields() []Field { return []Field{String("name").MaxLen(50).Optional()} }
func (Dept) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
}
func (Dept) Edges() []Edge { return []Edge{To("parent", Dept{}).Optional()} }

// A write that sets a self edge past z0.policy.path_depth is a 422 chain_too_deep that names the field and no number (the caller may not
// read the records above the parent: K and a depth would measure them), by POST, PUT and PATCH, and the setting is what the check reads.
func TestAWriteThatPassesThePathDepthIsA422(t *testing.T) {
	_, ts := memoryApp(t, []Interface{Dept{}}, WithSettings(sMax), withSource(map[string]string{"z0.policy.path_depth": "2"}))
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
	url := scratch(t)
	rs, err := resources([]Interface{Dept{}})
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, url, ddl)
	t.Setenv("Z0_STORE", "")
	t.Setenv("DATABASE_URL", url)
	a, err := New([]Interface{Dept{}}, WithSettings(sMax), withSource(map[string]string{"z0.policy.path_depth": "3"}))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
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
