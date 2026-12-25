// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// inForceReads answers the one decision named "d" (any List) and the versions it holds.
type inForceReads struct{ d, versions map[string]map[string]any }

func (r inForceReads) Get(_, id string) (map[string]any, bool, error) {
	v, ok := r.versions[id]
	return v, ok, nil
}

func (r inForceReads) List(string, int, ...model.Cond) ([]map[string]any, error) {
	if r.d == nil {
		return nil, nil
	}
	return []map[string]any{r.d["d"]}, nil
}

// RT98 F4: the version in force is the one the decision points at, whatever its status (a version has none); the version must be the
// decision's own, and a pointer that names no version leaves the resource with no rule.
func TestInForceIsThePointerAlone(t *testing.T) {
	t.Parallel()
	d := map[string]map[string]any{"d": {"id": "d-id", "name": "d", "active_version_id": "v1"}}
	versions := map[string]map[string]any{
		"v1": {"id": "v1", "decision_id": "d-id", "table": "T1"},
		"v2": {"id": "v2", "decision_id": "other", "table": "T2"},
	}
	in, table, ok, err := inForce(inForceReads{d, versions}, "r")
	if err != nil || !ok || table != "T1" || in.decision != "d" || in.version != "v1" {
		t.Errorf("the pointer's version: %+v %v %v %v", in, table, ok, err)
	}
	for name, ptr := range map[string]string{"another decision's version": "v2", "no such version": "gone", "no pointer": ""} {
		d["d"]["active_version_id"] = ptr
		if _, _, ok, err := inForce(inForceReads{d, versions}, "r"); ok || err != nil {
			t.Errorf("%s was in force: %v %v", name, ok, err)
		}
	}
	if _, _, ok, _ := inForce(inForceReads{}, "r"); ok {
		t.Errorf("a resource no decision names has a version in force")
	}
}
