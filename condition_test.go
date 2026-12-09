// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/agentum-cloud/z0"
)

func TestParseConditionRoundTripAndErrors(t *testing.T) {
	t.Parallel()
	c, err := z0.ParseCondition([]byte(` {"all":[{"gt":{"now":"+90m"},"field":"t"},{"field":"r","eq":{"ref":"$actor.region"}}]} `))
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(c)
	if err != nil || string(b) != `{"all":[{"field":"t","gt":{"now":"1h30m"}},{"field":"r","eq":{"ref":"$actor.region"}}]}` {
		t.Fatalf("%s %v", b, err)
	}
	if _, err := json.Marshal(z0.Condition{}); err == nil {
		t.Error("the zero Condition marshals")
	}

	_, err = z0.ParseCondition([]byte(`{"field":"a","eq":1,"eq":2,"gt":3}`))
	var ce *z0.ConditionError
	if !errors.As(err, &ce) || len(ce.Faults) != 2 || ce.Faults[0].Field != "/eq" || ce.Faults[0].Code != "duplicate_key" || ce.Faults[1].Code != "two_operators" {
		t.Fatalf("%v", err)
	}
	if b, _ := json.Marshal(ce); len(b) == 0 || b[0] != '{' {
		t.Errorf("%s", b)
	}
}
