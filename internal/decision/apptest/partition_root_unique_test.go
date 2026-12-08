// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

type Org struct{ z0.Schema }

func (Org) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(40).Unique()} }

type Acct struct{ z0.Schema }

func (Acct) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(40)} }
func (Acct) Global() bool       { return true }

type Member struct{ z0.Schema }

func (Member) Edges() []z0.Edge    { return []z0.Edge{z0.To("user", Acct{}), z0.To("org", Org{})} }
func (Member) Indexes() []z0.Index { return []z0.Index{z0.Unique("user", "org")} }
func (Member) Global() bool        { return true }
func (Member) Fields() []z0.Field  { return []z0.Field{z0.String("t").MaxLen(4).Optional()} }

type Doc struct{ z0.Schema }

func (Doc) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(40)} }

// The root has no partition column, so its own Unique is app-wide, as one on a Global resource is: whoever may create a root is told 409 when
// the name is held by a root it cannot read. That is the constraint doing its work, so it is the documented answer (docs/schema.md,
// Partitions), not an oracle to hide; and the answer names the field only, never the root that holds the value or anything of it.
func TestARootsUniqueIsAppWideAndTellsOnlyThatTheValueIsTaken(t *testing.T) {
	w := serve(t, []z0.Interface{Org{}, Acct{}, Member{}, Doc{}}, z0.WithAuth(itemAud, ptVerify, "https://idp.test"), z0.WithDecisionTables([]string{worldOwner}),
		seedAllow("org", "acct", "member", "doc"), z0.WithPartitioning(z0.Entitled("member", "user", "org")), z0.InMemory())
	a := w.create(worldOwner, "/orgs", `{"name":"Acme"}`)
	b := w.create(worldOwner, "/orgs", `{"name":"Secret Corp"}`)
	lan := w.create(worldOwner, "/accts", `{"name":"lan"}`)
	w.create(worldOwner, "/members", fmt.Sprintf(`{"user_id":%q,"org_id":%q}`, lan, a))
	if code, _ := w.Call(lan, "GET", "/orgs/"+b, ""); code != 404 {
		t.Fatalf("lan gets the org it holds no seat in: %d, want 404", code)
	}
	code, out := w.Call(lan, "POST", "/orgs", `{"name":"Secret Corp"}`)
	if code != 409 || !strings.Contains(string(out), `"/name"`) {
		t.Errorf("a name held by an org lan cannot read: %d %s, want 409 naming /name", code, out)
	}
	if strings.Contains(string(out), b) || strings.Contains(string(out), "Secret") {
		t.Errorf("the 409 names the org that holds the value: %s", out)
	}
	if code, out := w.Call(lan, "POST", "/orgs", `{"name":"Free Name"}`); code != 201 {
		t.Errorf("a free name: %d %s, want 201", code, out)
	}
}
