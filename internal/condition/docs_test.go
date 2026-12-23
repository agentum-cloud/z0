// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The examples of docs/policy-reference.md "Conditions as data" are what the code answers: the canonical form of a condition and the
// body of the error of a bad one are produced here and must stand in the page byte for byte.
func TestTheExamplesOfThePolicyReferenceAreWhatTheCodeAnswers(t *testing.T) {
	t.Parallel()
	page, err := os.ReadFile("../../docs/policy-reference.md")
	if err != nil {
		t.Fatal(err)
	}
	n, err := ParseNode([]byte(`{"all": [{"field": "amount", "gt": {"ref": "$trigger.amount"}}, {"field": "placed", "gte": {"now": "-72h"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	canon, err := json.Marshal(n)
	if err != nil {
		t.Fatal(err)
	}
	_, err = ParseNode([]byte(`{"all": [{"field": "amount", "gt": 500, "lt": 900}, {"field": "region"}, {"field": "placed", "gte": {"now": "-3d"}}]}`))
	bad, _ := json.Marshal(err)
	for _, want := range []string{string(canon), string(bad)} {
		if !strings.Contains(string(page), want) {
			t.Errorf("docs/policy-reference.md does not hold:\n%s", want)
		}
	}
}
