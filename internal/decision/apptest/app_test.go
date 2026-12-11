// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
)

// A tablesOption is an option of [decisions], as contrib/policy's CatalogueOption was.
type tablesOption func(*[][]byte)

func withSeed(data []byte) tablesOption { return func(o *[][]byte) { *o = [][]byte{data} } }

// decisions is what contrib/policy.Decisions does: the schemas and the approval of a version of the apps (an app's own, 18.21), with [z0.WithSeed]. The decision tables are on in every app;
// the owners come from Z0_OWNER (TestMain gives worldOwner; assembleOwned in harness.go sets another set while z0.New reads it).
func decisions(app []z0.Interface, opts ...tablesOption) ([]z0.Interface, []z0.Option, error) {
	var seeds [][]byte
	for _, f := range opts {
		f(&seeds)
	}
	var out []z0.Option
	ids := decision.OwnerSet(strings.Split(os.Getenv("Z0_OWNER"), ",")) // the set in its one stored form, as core's own tables hold it: a start with the same owners writes the same seed text
	if len(ids) == 0 {
		ids = []string{""} // no owner: a list no actor is in
	}
	owners, _ := json.Marshal(ids) // "@owners" is core's placeholder; an app's seed names its owners (here the ids are the account names)
	for _, d := range seeds {
		out = append(out, z0.WithSeed(bytes.ReplaceAll(d, []byte(`["@owners"]`), owners)))
	}
	return append(app, DecisionApproval{}), out, nil
}

// withApprovals is the option of a seeded app: [ApprovalsSeed] beside the app's own seed file (nil: none).
func withApprovals(file []byte) tablesOption {
	if file = bytes.TrimSpace(file); len(file) > 2 {
		return withSeed(bytes.Join([][]byte{ApprovalsSeed[:len(ApprovalsSeed)-1], file[1:]}, []byte(",")))
	}
	return withSeed(ApprovalsSeed)
}
