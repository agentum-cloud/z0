// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

// TestCatalogueChangedIsSeenAtActivate: the stamps of a published version are compared with what the catalogue makes of its definition now; a
// control that became high impact, or one that is gone, is a change (the catalogue of one process cannot change, so the plan is made by hand).
func TestCatalogueChangedIsSeenAtActivate(t *testing.T) {
	op := z0.Operation{Resource: "order", Name: "ship", Effect: z0.EffectWrite}
	old := map[string]any{"allow_list": []any{"order.ship"}, "high_impact": false}
	if changed(&plan{ops: []z0.Operation{op}}, old) {
		t.Fatal("the same plan is a change")
	}
	op.Effect = z0.EffectHighImpact
	if !changed(&plan{ops: []z0.Operation{op}}, old) {
		t.Fatal("a control that became high impact is not a change")
	}
	if !changed(&plan{}, old) {
		t.Fatal("a control that is gone is not a change")
	}
	if !changed(&plan{ops: []z0.Operation{{Resource: "order", Name: "pay"}}}, old) {
		t.Fatal("another control is not a change")
	}
}

// TestReadsAreInTheComparison: the read of a wait and of the trigger is in the allow-list, so a catalogue that no longer offers it is a change.
func TestReadsAreInTheComparison(t *testing.T) {
	list := z0.Operation{Resource: "line", Name: "list", Effect: z0.EffectRead, Scope: "lines:read"}
	ship := z0.Operation{Resource: "order", Name: "ship", Effect: z0.EffectWrite}
	old := map[string]any{"allow_list": []any{"line.list", "order.ship"}, "high_impact": false}
	if changed(&plan{ops: []z0.Operation{list, ship}}, old) {
		t.Fatal("the same plan is a change")
	}
	if !changed(&plan{ops: []z0.Operation{ship}}, old) {
		t.Fatal("a read the catalogue no longer offers is not a change")
	}
	list.Effect = z0.EffectHighImpact
	if !changed(&plan{ops: []z0.Operation{list, ship}}, old) {
		t.Fatal("a read that became high impact is not a change")
	}
}

// TestAHugeNodeListGivesBoundedFaults: past 100 nodes the nodes are not read one by one, so a document of the size limit does not answer with a fault each.
func TestAHugeNodeListGivesBoundedFaults(t *testing.T) {
	for _, node := range []string{"1", "{}"} {
		def := `{"schema":1,"nodes":[` + strings.Repeat(node+",", 120000) + node + `]}`
		if len(def) > maxBytes {
			def = def[:maxBytes-2] + `]}` // a still invalid, still large one is refused as too large at once
		}
		fs, _, _ := check([]byte(def), &catalogue{}, nil)
		if len(fs) == 0 || len(fs) > 2*maxNodes+2 {
			t.Errorf("node %s: %d faults", node, len(fs))
		}
	}
}

// TestStaleSeesTheScopesToo: the stored scopes are compared with what the catalogue makes of the publisher's scopes now.
func TestStaleSeesTheScopesToo(t *testing.T) {
	op := z0.Operation{Resource: "order", Name: "ship", Effect: z0.EffectWrite, Scope: "orders:ship"}
	old := map[string]any{"allow_list": []any{"order.ship"}, "high_impact": false, "published_scopes": []any{"orders:ship"}, "scopes": []any{"orders:ship"}}
	if stale(&plan{ops: []z0.Operation{op}}, old) {
		t.Fatal("the same plan is stale")
	}
	old["scopes"] = []any{"orders:pay"}
	if !stale(&plan{ops: []z0.Operation{op}}, old) {
		t.Fatal("other stored scopes are not stale")
	}
	old["scopes"], old["published_scopes"] = []any{"orders:ship"}, []any{"orders:read"}
	if !stale(&plan{ops: []z0.Operation{op}}, old) {
		t.Fatal("a publisher who did not hold the scope is not stale")
	}
}

// TestTheAuthorityTTL: 90 days, 1 hour to 365 days; the option of the module is the default where the setting has no override.
func TestTheAuthorityTTL(t *testing.T) {
	if authorityTTL.Default != 90*24*time.Hour || authorityTTL.Min != time.Hour || authorityTTL.Max != 365*24*time.Hour {
		t.Fatalf("%v %v %v", authorityTTL.Default, authorityTTL.Min, authorityTTL.Max)
	}
	if d := ttl(context.Background(), config{}); d != 90*24*time.Hour {
		t.Fatalf("default %v", d)
	}
	if d := ttl(context.Background(), config{ttl: 5 * time.Hour}); d != 5*time.Hour {
		t.Fatalf("option %v", d)
	}
}

// TestAnExpiredAuthorityIsSeen: the instant the authority ends is the first one it is expired.
func TestAnExpiredAuthorityIsSeen(t *testing.T) {
	end := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	old := map[string]any{"authority_expires_at": end.Format(time.RFC3339Nano)}
	for at, want := range map[time.Time]bool{end.Add(-time.Nanosecond): false, end: true, end.Add(time.Hour): true} {
		if got := expired(old, at); got != want {
			t.Errorf("at %v: %v", at, got)
		}
	}
	if expired(map[string]any{}, end) {
		t.Error("a version with no expiry is expired")
	}
}

// TestTheDenyListAloneRefusesTheModulesResources: a catalogue that holds a resource of the module (it never should) still gives unknown_target
// for a call and for a compensation naming it.
func TestTheDenyListAloneRefusesTheModulesResources(t *testing.T) {
	c := &catalogue{ops: map[string]z0.Operation{}, fields: map[string][]z0.FieldInfo{}}
	for _, r := range moduleResources {
		c.ops[r+".publish"] = z0.Operation{Resource: r, Name: "publish"}
	}
	c.ops["order.create"] = z0.Operation{Resource: "order", Name: "create"}
	for _, r := range moduleResources {
		tg := `{"resource":"` + r + `","control":"publish"}`
		for where, def := range map[string]string{
			"/target":     `{"schema":1,"nodes":[{"name":"a","kind":"call","target":` + tg + `}]}`,
			"/compensate": `{"schema":1,"nodes":[{"name":"a","kind":"call","target":{"resource":"order","control":"create"},"compensate":` + tg + `}]}`,
		} {
			fs, _, _ := check([]byte(def), c, nil)
			if len(fs) != 1 || fs[0].Field != "/definition/nodes/0"+where || fs[0].Code != faultUnknownTarget {
				t.Errorf("%s as %s: %v", r, where, fs)
			}
		}
	}
}
