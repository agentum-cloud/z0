// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"testing"

	"github.com/agentum-cloud/z0"
)

// TestEveryModuleResourceIsGlobal: every resource the module declares (with the provider on, which adds the keys, clients and grants)
// belongs to no partition, so an app that partitions its data starts with the module as it is: a user, a key, a session, a signing key,
// a client and a grant are not a company's.
func TestEveryModuleResourceIsGlobal(t *testing.T) {
	m := &Module{cfg: Config{Issuer: "https://issuer.example"}}
	rs := m.Resources()
	if len(rs) < 6 {
		t.Fatalf("the provider declares %d resources, want at least 6", len(rs))
	}
	for _, s := range rs {
		p, ok := s.(interface{ Partition() z0.Partition })
		if !ok {
			t.Errorf("%T declares no Partition(): a Strict app would refuse to start", s)
			continue
		}
		if p.Partition() != z0.Global() {
			t.Errorf("%T is not Global()", s)
		}
	}
}
