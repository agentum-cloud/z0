// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/engine"
)

// referencedApp is an app over a scratch database holding schemas, every row allowed, and the context a Do needs.
func referencedApp(t *testing.T, schemas []Interface) context.Context {
	t.Helper()
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, allowTables(schemas...)...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	u := fromDDL(t, out.String())
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	a, err := New(schemas, append(allowTables(schemas...), WithPool(pool), quick)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a.carry(t.Context())
}

// A Do deletes as a client's DELETE does: while a live record names the record, the delete is refused as Referenced (check B of the
// law of references), and once the namer is deleted it goes through.
func TestADoRefusesToDeleteARecordALiveRecordNames(t *testing.T) {
	t.Parallel()
	ctx := referencedApp(t, []Interface{Dept{}, Transfer{}})
	var dept, transfer string
	if err := Do(ctx, As(ann), func(tx Tx) error {
		d, err := tx.Create("dept", map[string]any{})
		if err != nil {
			return err
		}
		dept, _ = d["id"].(string)
		tr, err := tx.Create("transfer", map[string]any{"from_id": dept, "to_id": dept})
		transfer, _ = tr["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	err := Do(ctx, As(ann), func(tx Tx) error { _, err := tx.Delete("dept", dept); return err })
	if _, ok := errors.AsType[*engine.Referenced](err); !ok {
		t.Errorf("a delete of a record a live record names: %v, want Referenced", err)
	}
	if err := Do(ctx, As(ann), func(tx Tx) error {
		if _, err := tx.Delete("transfer", transfer); err != nil {
			return err
		}
		_, err := tx.Delete("dept", dept)
		return err
	}); err != nil {
		t.Errorf("a delete once the namer is deleted: %v", err)
	}
}

// A NamedNode may name another of its kind. When one is deleted its Hook asks, through the Writer, for what the plan says.
type NamedNode struct{ Schema }

type namedPlan struct {
	del            map[string]string // a node's id: the node its Hook deletes
	restore, other string            // the node whose Hook restores itself, and the one whose Hook makes a node naming itself
}

var named atomic.Pointer[namedPlan]

func (NamedNode) Fields() []Field { return nil }
func (NamedNode) Edges() []Edge   { return []Edge{To("parent", NamedNode{}).Optional()} }
func (NamedNode) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		p := named.Load()
		if req.Op != OpDelete || p == nil {
			return nil
		}
		id, _ := rec["id"].(string)
		w := WriterFrom(ctx)
		if p.restore == id {
			if err := w.Restore("named_node", id); err != nil {
				return err
			}
		}
		if p.other == id {
			if _, err := w.Create("named_node", map[string]any{"parent_id": id}); err != nil {
				return err
			}
		}
		if kid := p.del[id]; kid != "" {
			return w.Delete("named_node", kid)
		}
		return nil
	}
}

// Law: Reference.delete_chain_preserves
// Check B of a delete reads the state after the writes its Hook asked for, in the same
// transaction (A names B names C, and A is deleted): a Hook that deletes the namers, at any depth, lets the delete go through; a
// namer it leaves, one level down too, is Referenced and nothing stays written; a node it makes naming the deleted one fails check A
// at once (the deleted record is stored before its queue runs), and one that restores the record it deletes is refused (a record
// is written once on a chain).
//
//testhygiene:serial writes named, package state other tests share
func TestADeleteIsCheckedAfterTheWritesItsHookAsksFor(t *testing.T) {
	ctx := referencedApp(t, []Interface{NamedNode{}})
	live := func() (n int) {
		if err := Do(ctx, As(ann), func(tx Tx) error { l, err := tx.List("named_node", 200); n = len(l); return err }); err != nil {
			t.Fatal(err)
		}
		return n
	}
	type step struct {
		name string
		plan func(a, b, c string) namedPlan
		want string // "referenced" (check B), "check A", "once" (a record written twice on a chain), "refused" (any other refusal), "" when the delete goes through
	}
	for _, c := range []step{
		{"the hook deletes the namers, two levels", func(a, b, c string) namedPlan { return namedPlan{del: map[string]string{a: b, b: c}} }, ""},
		{"the hook leaves the namer", func(a, b, c string) namedPlan { return namedPlan{} }, "referenced"},
		{"the hook deletes one namer and leaves the one below", func(a, b, c string) namedPlan { return namedPlan{del: map[string]string{a: b}} }, "referenced"},
		{"the hook makes a node naming the deleted one", func(a, b, c string) namedPlan { return namedPlan{del: map[string]string{a: b, b: c}, other: a} }, "check A"}, // not check B
		{"the hook restores the record it deletes", func(a, b, c string) namedPlan {
			return namedPlan{del: map[string]string{a: b, b: c}, restore: a, other: a}
		}, "once"}, // a record once per chain: the only way to a live record that is named is closed
	} {
		ids := make([]string, 3) // ids[1] names ids[0], ids[2] names ids[1]
		if err := Do(ctx, As(ann), func(tx Tx) error {
			for i := range ids {
				body := map[string]any{}
				if i > 0 {
					body["parent_id"] = ids[i-1]
				}
				n, err := tx.Create("named_node", body)
				if err != nil {
					return err
				}
				ids[i], _ = n["id"].(string)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		before := live()
		plan := c.plan(ids[0], ids[1], ids[2])
		named.Store(&plan)
		err := Do(ctx, As(ann), func(tx Tx) error { _, err := tx.Delete("named_node", ids[0]); return err })
		named.Store(nil)
		got := ""
		if _, ok := errors.AsType[*engine.Referenced](err); ok {
			got = "referenced"
		} else if h, ok := errors.AsType[*engine.HookRefusal](err); ok && h.Msg == "the hook wrote an invalid named_node" {
			// check A's Invalid (unknown_reference) of a queued write, as settle answers it. Matched by its text: HookRefusal carries no cause or
			// code (settle drops the Invalid's faults, and an Invalid at prep gives the same Msg), so the body is kept otherwise valid here.
			got = "check A"
		} else if ok && h.Msg == "the hook wrote a record this write already wrote" {
			got = "once"
		} else if err != nil {
			got = "refused"
		}
		want := before // a refusal leaves every node, the Hook's writes too
		if c.want == "" {
			want = before - 3
		}
		if got != c.want || live() != want {
			t.Errorf("%s: refused with %q, %d live nodes; want %q, %d", c.name, got, live(), c.want, want)
		}
	}
}

// Law: Reference.delete_chain_preserves (Go-must 5, through REST)
// The client's DELETE of A (A names B names C) whose Hook deletes B and leaves C is refused by check B, 409 referenced, and writes nothing.
//
//testhygiene:serial writes named, package state other tests share
func TestARestDeleteIsCheckedAfterTheWritesItsHookAsksFor(t *testing.T) {
	_, ts := postgresApp(t, []Interface{NamedNode{}}, append(allowTables(NamedNode{}), asAnn)...)
	ids := make([]string, 3) // ids[1] names ids[0], ids[2] names ids[1]
	for i := range ids {
		body := `{}`
		if i > 0 {
			body = `{"parent_id":"` + ids[i-1] + `"}`
		}
		c, _, b := hdo(t, "POST", ts.URL+"/named_nodes", body)
		if c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		ids[i] = idOf(t, b)
	}
	named.Store(&namedPlan{del: map[string]string{ids[0]: ids[1]}})
	c, _, b := hdo(t, "DELETE", ts.URL+"/named_nodes/"+ids[0], "", "If-Match", `"1"`)
	named.Store(nil)
	if code, _ := problemOf(b); c != 409 || code != "referenced" {
		t.Errorf("a delete whose Hook leaves a namer: %d %s, want 409 referenced", c, b)
	}
	for _, id := range ids {
		if c, h, b := hdo(t, "GET", ts.URL+"/named_nodes/"+id, ""); c != 200 || h.Get("ETag") != `"1"` {
			t.Errorf("node %s after the refusal: %d %s %s, want 200 and its first version", id, c, h.Get("ETag"), b)
		}
	}
}
