// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"strings"
	"testing"
)

type Stamped struct{ Schema }

func (Stamped) Fields() []Field {
	return []Field{String("name"), String("serial").MaxLen(20).HookSet()}
}
func (Stamped) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		if req.Op == OpCreate {
			rec["serial"] = "S-1"
		}
		return nil
	}
}

type Forgetful struct{ Schema }

func (Forgetful) Fields() []Field { return []Field{String("serial").HookSet()} }
func (Forgetful) Hook() Hook {
	return func(context.Context, Request, map[string]any) error { return nil }
}

type HookSetNoHook struct{ Schema }

func (HookSetNoHook) Fields() []Field { return []Field{String("serial").HookSet()} }

type HookSetOptional struct{ Schema }

func (HookSetOptional) Fields() []Field { return []Field{String("serial").HookSet().Optional()} }
func (HookSetOptional) Hook() Hook {
	return func(context.Context, Request, map[string]any) error { return nil }
}

// A HookSet field is filled by the Hook of a create: the body is not held to it before the hook, naming it is 400 generated, a hook that
// leaves it out is the usual 400, a replace or a patch keeps it, and the declaration needs a Hook.
func TestAHookSetFieldIsFilledByTheHookOfACreate(t *testing.T) {
	t.Parallel()
	a, err := New([]Interface{Stamped{}, Forgetful{}}, append(allowAllSeed([]Interface{Stamped{}, Forgetful{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	c, b := asUser(a, "", "POST", "/stampeds", `{"name":"x"}`)
	if c != 201 || !strings.Contains(b, `"serial":"S-1"`) {
		t.Fatalf("create: %d %s, want 201 with the serial the hook gave", c, b)
	}
	id := idOf(t, b)
	if c, b := asUser(a, "", "POST", "/stampeds", `{"name":"x","serial":"mine"}`); c != 400 || !strings.Contains(b, `"generated"`) || !strings.Contains(b, "/serial") {
		t.Errorf("create naming serial: %d %s, want 400 generated on /serial", c, b)
	}
	if c, b := asUser(a, "", "POST", "/forgetfuls", `{}`); c != 400 || !strings.Contains(b, "/serial") || !strings.Contains(b, "required") {
		t.Errorf("a hook that leaves it out: %d %s, want 400 required on /serial", c, b)
	}
	if c, b := asUser(a, "", "PATCH", "/stampeds/"+id, `{"serial":"other"}`, "If-Match", `"1"`); c != 400 || !strings.Contains(b, `"generated"`) {
		t.Errorf("patch naming another serial: %d %s, want 400 generated", c, b)
	}
	if c, b := asUser(a, "", "PATCH", "/stampeds/"+id, `{"name":"y"}`, "If-Match", `"1"`); c != 200 || !strings.Contains(b, `"serial":"S-1"`) {
		t.Errorf("patch of the name: %d %s, want 200 with the serial kept", c, b)
	}
	if c, b := asUser(a, "", "PUT", "/stampeds/"+id, `{"name":"z"}`, "If-Match", `"2"`); c != 200 || !strings.Contains(b, `"serial":"S-1"`) {
		t.Errorf("replace that leaves serial out: %d %s, want 200 with the serial kept", c, b)
	}
	if c, b := asUser(a, "", "PUT", "/stampeds/"+id, `{"name":"z","serial":"other"}`, "If-Match", `"3"`); c != 400 || !strings.Contains(b, `"generated"`) {
		t.Errorf("replace naming another serial: %d %s, want 400 generated", c, b)
	}
	if _, err := New([]Interface{HookSetNoHook{}}, append(allowAllSeed([]Interface{HookSetNoHook{}}), InMemory())...); err == nil || !strings.Contains(err.Error(), "HookSet") {
		t.Errorf("a HookSet field without a Hook: %v, want a refusal that names HookSet", err)
	}
}

type HookSetDefault struct{ Schema }

func (HookSetDefault) Fields() []Field { return []Field{String("serial").HookSet().Default("S-0")} }
func (HookSetDefault) Hook() Hook {
	return func(context.Context, Request, map[string]any) error { return nil }
}

// A HookSet field with a Default starts at it, and a create whose body names it, with the default as its value too, is a 400 generated:
// the check judges the client's body, before the defaults go in.
func TestACreateNamingAHookSetDefaultIsRefused(t *testing.T) {
	t.Parallel()
	a, err := New([]Interface{HookSetDefault{}}, append(allowTables(HookSetDefault{}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if c, b := asUser(a, "", "POST", "/hook_set_defaults", `{}`); c != 201 || !strings.Contains(b, `"serial":"S-0"`) {
		t.Fatalf("create: %d %s, want 201 at the default", c, b)
	}
	if c, b := asUser(a, "", "POST", "/hook_set_defaults", `{"serial":"S-0"}`); c != 400 || !strings.Contains(b, `"generated"`) {
		t.Errorf("create naming serial with its default: %d %s, want 400 generated", c, b)
	}
}

// An Optional HookSet field may stay empty: the Hook leaves it unset, the create succeeds with it null, and a body naming it is a 400
// on create and on patch.
func TestAnOptionalHookSetFieldMayStayEmpty(t *testing.T) {
	t.Parallel()
	a, err := New([]Interface{HookSetOptional{}}, append(allowTables(HookSetOptional{}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	c, b := asUser(a, "", "POST", "/hook_set_optionals", `{}`)
	if c != 201 || strings.Contains(b, `"serial":"`) {
		t.Fatalf("create: %d %s, want 201 with serial empty", c, b)
	}
	id := idOf(t, b)
	if c, b := asUser(a, "", "POST", "/hook_set_optionals", `{"serial":"mine"}`); c != 400 || !strings.Contains(b, `"generated"`) {
		t.Errorf("create naming serial: %d %s, want 400 generated", c, b)
	}
	if c, b := asUser(a, "", "PATCH", "/hook_set_optionals/"+id, `{"serial":"mine"}`, "If-Match", `"1"`); c != 400 || !strings.Contains(b, `"generated"`) {
		t.Errorf("patch naming serial: %d %s, want 400 generated", c, b)
	}
}
