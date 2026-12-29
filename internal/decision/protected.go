// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
)

// ClosedLists checks the same input tree the evaluator reads.
// Law: Duties.closed_lists
func ClosedLists(resource string, raw []byte) error {
	if resource == "" || !slices.Contains(model.ClosedResources(), resource) {
		return nil
	}
	var t struct {
		Inputs json.RawMessage `json:"inputs"`
	}
	if err := json.Unmarshal(raw, &t); err != nil {
		return err
	}
	if len(t.Inputs) == 0 {
		return nil
	}
	in, err := ParseInputs(t.Inputs)
	if err != nil {
		return err
	}
	for _, r := range related(in) {
		if !slices.Contains(model.ClosedResources(), r) {
			return fmt.Errorf("a rule for %s cannot list %s in a protected database. Name the people in the rule", resource, r)
		}
	}
	return nil
}

// Law: FirstRules.bound
type registry interface {
	PlatformFlows() (map[string]string, error)
	BindFlow(module, slot, id string) error
	Protected() bool
}

func (j *Judge) bind(tx model.Tx, t seedTable, id string) error {
	if j.bound == nil {
		return nil
	}
	if err := tx.(registry).BindFlow(t.module, t.Name, id); err != nil {
		return err
	}
	j.bound[t.Name] = id
	return nil
}

// BoundFlows resolves only slots declared by the modules in this program.
func (j *Judge) BoundFlows(slots map[string]string) map[string]string {
	out := map[string]string{}
	for _, t := range j.seed {
		if id := slots[t.module+"/"+t.Name]; !t.isTable() && id != "" {
			out[t.Name] = id
		}
	}
	return out
}
