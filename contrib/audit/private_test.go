// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package audit_test

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/platform"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/audit"
)

// OrderKey is a Private child of an Order: its module writes it with its own SQL.
type OrderKey struct{ z0.Schema }

func (OrderKey) Private() platform.Private { return true }
func (OrderKey) Fields() []z0.Field        { return []z0.Field{z0.String("label").MaxLen(50)} }
func (OrderKey) Edges() []z0.Edge          { return []z0.Edge{z0.To("order", Order{}).Cascade()} }

// The trail has no trigger on a Private resource's table: neither its module's raw writes nor its parent's cascade leave a row in audits.
// Law: SetWrite.const_set_once
func TestTheTrailSkipsAPrivateResource(t *testing.T) {
	t.Parallel()
	sql, err := audit.SQL([]z0.Interface{Order{}, OrderKey{}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sql, "order_keys") || !strings.Contains(sql, `ON "orders"`) {
		t.Errorf("the trail of a Private resource:\n%s", sql)
	}
}

// Vault is Private by a method of the pointer.
type Vault struct{ z0.Schema }

func (*Vault) Private() platform.Private { return true }
func (Vault) Fields() []z0.Field         { return []z0.Field{z0.String("combination").MaxLen(50)} }

// A resource is Private however its method is declared and however it is listed, as core takes it: no trigger writes what it holds into the trail.
func TestTheTrailSkipsAResourceThatIsPrivateByItsPointer(t *testing.T) {
	t.Parallel()
	for _, s := range []z0.Interface{Vault{}, &Vault{}} {
		sql, err := audit.SQL([]z0.Interface{Order{}, s})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(sql, "vaults") || !strings.Contains(sql, `ON "orders"`) {
			t.Errorf("the trail of a Private resource, listed as %T:\n%s", s, sql)
		}
	}
}

// An edge leads to a resource that the list does not have, as one to a module's does (identity.User): the resource has its trigger, and the other has none.
func TestAnEdgeToAResourceOfAModuleNeedsNoEntryInTheList(t *testing.T) {
	t.Parallel()
	sql, err := audit.SQL([]z0.Interface{Line{}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sql, `ON "orders"`) || !strings.Contains(sql, `ON "lines" FOR EACH ROW EXECUTE FUNCTION z0_audit('line', '["order_id","title"]')`) {
		t.Errorf("the trail of a resource whose edge leads out of the list:\n%s", sql)
	}
}
