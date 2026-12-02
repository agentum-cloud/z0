// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/settings"
)

// The Rule and the Hook each fail closed with no principal, without leaning on the 401 in front of them.
func TestNoPrincipalIsRefused(t *testing.T) {
	ctx := context.Background()
	d, err := settings.Setting{}.Policy()(ctx, nil, z0.Request{Op: z0.OpGet})
	if err != nil || !reflect.DeepEqual(d, z0.Deny()) {
		t.Errorf("the Rule: %v %v", d, err)
	}
	err = settings.Setting{}.Hook()(ctx, z0.Request{Op: z0.OpCreate}, map[string]any{"key": "z0.http.listen", "value": `"x"`})
	if err == nil || !strings.Contains(err.Error(), "lacks the scopes settings:update settings:reveal") {
		t.Errorf("the Hook: %v", err)
	}
}

// The stored list of proposers holds the person and the agent from the first proposal on.
func TestTheListOfProposersHoldsTheAgent(t *testing.T) {
	h := newHI(t)
	m := h.must(201, "agent7", "POST", "/settings", `{"key":"shop.api.rate","value":"7"}`)
	if got := str(m, "proposers"); got != `["agent7","ann"]` {
		t.Errorf("proposers %s", got)
	}
}
