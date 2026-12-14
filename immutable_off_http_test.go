// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// A Frozen is an Immutable resource: created and deleted, never changed. A create that names a target has its Hook ask the Writer to patch
// the record of that id, which the resource must refuse as no route would.
type Frozen struct{ Schema }

func (Frozen) Fields() []Field {
	return []Field{String("memo").MaxLen(20).Default(""), String("target").MaxLen(40).Optional()}
}
func (Frozen) Immutable() bool { return true }
func (Frozen) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if target, _ := rec["target"].(string); req.Op == OpCreate && target != "" {
			return WriterFrom(ctx).Patch("frozen", target, map[string]any{"memo": "changed"})
		}
		return nil
	}
}

func init() { rowsOf[reflect.TypeOf(Frozen{})] = "[" + allowRow + "]" }

// An Approver is a resource whose Hook, on a create, asks the Writer to patch a record of Frozen (Immutable: an approval an app declares
// as Immutable is never changed).
type Approver struct{ Schema }

func (Approver) Fields() []Field { return []Field{String("memo").MaxLen(20).Default("")} }
func (Approver) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op == OpCreate {
			return WriterFrom(ctx).Patch("frozen", "9b2f1c3e-0d4a-4f5e-8a6b-7c8d9e0f1a2b", map[string]any{"reason": "x"})
		}
		return nil
	}
}

func init() { rowsOf[reflect.TypeOf(Approver{})] = "[" + allowRow + "]" }

// 18.27a F5: a Hook's Writer.Patch of a record of an Immutable resource fails, whatever the record: the guard of an Immutable resource comes first.
func TestAHooksWriterCannotPatchAnImmutableRecord(t *testing.T) {
	t.Parallel()
	url := scratch(t)
	schemas := []Interface{Approver{}, Frozen{}}
	exec(t, url, seededDDL(t, schemas))
	a, err := newEnv(envOf("DATABASE_URL", url), schemas, allowAllSeed(schemas)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	err = Do(a.carry(t.Context()), As(ann), func(tx Tx) error {
		_, err := tx.Create("approver", map[string]any{"memo": "x"})
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "Immutable") {
		t.Errorf("a Hook that patches an Immutable approval: the Do answered %v, want an error that says Immutable", err)
	}
}

// 18.27a G1: Resource.Immutable holds off HTTP: a Do and a Hook's Writer cannot update, patch, restore or move a record of it either
// (a Go error, no wire code); a delete still passes; the HTTP answers are what they were.
func TestAnImmutableResourceHoldsInADoAndInAHooksWriter(t *testing.T) {
	t.Parallel()
	url := scratch(t)
	schemas := []Interface{Frozen{}}
	exec(t, url, seededDDL(t, schemas))
	a, err := newEnv(envOf("DATABASE_URL", url), schemas, allowAllSeed(schemas)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	ctx := a.carry(t.Context())
	var id, other string
	if err := Do(ctx, As(ann), func(tx Tx) error {
		rec, err := tx.Create("frozen", map[string]any{"memo": "first"})
		if err != nil {
			return err
		}
		id, _ = rec["id"].(string)
		rec, err = tx.Create("frozen", map[string]any{"memo": "second"})
		other, _ = rec["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	refused := func(name string, fn func(Tx) error) {
		t.Helper()
		if err := Do(ctx, As(ann), fn); err == nil || !strings.Contains(err.Error(), "Immutable") {
			t.Errorf("%s: the Do answered %v, want an error that says Immutable", name, err)
		}
	}
	refused("patch", func(tx Tx) error { _, err := tx.Patch("frozen", id, map[string]any{"memo": "x"}); return err })
	refused("update", func(tx Tx) error { _, err := tx.Update("frozen", id, map[string]any{"memo": "x"}); return err })
	refused("a hook's Writer.Patch", func(tx Tx) error {
		_, err := tx.Create("frozen", map[string]any{"memo": "third", "target": other})
		return err
	})
	if err := Do(ctx, As(ann), func(tx Tx) error { _, err := tx.Delete("frozen", id); return err }); err != nil {
		t.Errorf("a delete: %v", err)
	}
	refused("restore", func(tx Tx) error { _, err := tx.Restore("frozen", id); return err })
	if err := Do(ctx, As(ann), func(tx Tx) error {
		rec, ok, err := tx.Get("frozen", other)
		if err == nil && (!ok || rec["memo"] != "second") {
			t.Errorf("the second record is %v (found %v), want it as it was made", rec, ok)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(ts.Close)
	if c, _, b := saleCall(t, "PATCH", ts.URL+"/frozens/"+other, "", `{"memo":"x"}`); c != 405 {
		t.Errorf("a PATCH over HTTP answered %d %s, want the 405 it always did", c, b)
	}
}
