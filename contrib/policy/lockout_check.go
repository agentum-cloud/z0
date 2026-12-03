// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"errors"
	"strconv"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/lifecycle"
)

// lockOutFindings tests the meta rows of a document against the principals present. They govern the changes that come after this one, whose
// writers are not known, so no writer of this version is read: the report depends only on the document, the version in force, the catalogue
// and the population. If whoever of the principals present wrote the next change (through their chains: an agent that acts for Ana is Ana) the
// change could not be completed, the document locks everyone out: lock_out, which refuses. If only some writer leaves a class without
// enough approvers, the change may lock out a later one: may_lock_out, which blocks until a person who may says so (policy.acknowledge). No
// rule of who may do what is written here: the meta rows say it, through [lifecycle].
func lockOutFindings(m lifecycle.Meta, people []lifecycle.Present) []finding {
	err := lifecycle.Completable(m, module, people, nil)
	if err == nil {
		deciders := 0
		for _, w := range people {
			if lifecycle.MayDecide(m, w) != nil {
				continue
			}
			deciders++
			if err = lifecycle.Completable(m, module, people, []z0.Author{{Actor: w.Actor, Via: w.Via}}); err == nil {
				break
			}
		}
		if deciders == 0 {
			err = errors.New("no principal present may decide")
		}
	}
	if err != nil {
		return []finding{{Code: "lock_out", Severity: severityOf["lock_out"], Pointer: "/meta", Detail: err.Error()}}
	}
	if err := lifecycle.LockOutWith(m, module, people, nil); err != nil {
		return []finding{{Code: "may_lock_out", Severity: severityOf["may_lock_out"], Pointer: "/meta", Detail: err.Error()}}
	}
	return nil
}

// checkRun is what a check adds to the lint: the lock-out of the document's meta rows, its cases and the grid. It reads nothing but its
// arguments. people nil says no population was given: the lock-out is then not tested (the report says so), and an activation still needs one.
func checkRun(cat Catalogue, schemas map[string]z0.Interface, draft, active []byte, people []lifecycle.Present, tested bool) (fs []finding, r runReport) {
	d, err := ParseDocument(draft)
	if err != nil {
		return nil, r
	}
	var old *Document
	if len(active) > 0 {
		if o, err := ParseDocument(active); err == nil && o.Validate(cat) == nil {
			old = &o
		}
	}
	fs, r.Cases = caseFindings(cat, d, schemas)
	r.Grid = gridOf(cat, d, old)
	r.LockOut = map[string]any{"tested": tested}
	if tested {
		r.LockOut["present"] = strconv.Itoa(len(people)) // a report holds no number: a JSON value of strings, lists and maps
		fs = append(fs, lockOutFindings(toMeta(d.Meta), people)...)
	}
	return fs, r
}

// runReport is the members of the report that checkRun fills.
type runReport struct {
	Cases   []any
	Grid    []any
	LockOut map[string]any
}
