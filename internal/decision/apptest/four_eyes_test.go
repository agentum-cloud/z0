// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The documented four-eyes table (testdata/examples/decisions-four-eyes.json) passes the save check of the real catalogue: it counts the votes of
// the approval_request the request cites ($request.approval_request), by_author false, and denies the activation with none or no vote. A
// misspelt field of the vote is refused at save.
func TestFourEyesExampleSaves(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/examples/decisions-four-eyes.json")
	if err != nil {
		t.Fatal(err)
	}
	var ex struct{ Inputs, Rows json.RawMessage } // the example is the inputs and the rows of a table: its hit, outputs and default are the permission table's own
	if err := json.Unmarshal(raw, &ex); err != nil {
		t.Fatal(err)
	}
	table := func(inputs string) string {
		return `{"hit":"PRIORITY","inputs":` + inputs + `,"outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":` + string(ex.Rows) + `}`
	}
	a := newDecisions(t)
	d := a.decision("decisions-access", "decision")
	if v := a.want(201, "POST", "/decision_versions", versionOf(d, table(string(ex.Inputs)))); v["id"] == nil {
		t.Fatalf("the four-eyes example is not saved: %v", v)
	}
	a.want(422, "POST", "/decision_versions", versionOf(d, table(strings.Replace(string(ex.Inputs), `"by_author"`, `"by_authr"`, 1))), "/inputs")
}
