// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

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

// denyLockOut is the lock-out the deny rows make on a decision move of another module (the confirm of a setting): the meta rows let some
// principal present confirm, and the document's tables refuse every one of them: an enforced deny row on the move fires, or the table shows
// the principal no record (a deny row on read that fires on every request, or no allow row of read that can match), the two questions the engine asks of a confirm. A document whose
// meta rows let nobody confirm is not read here (that is the meta rows' own, as before). What the principals' own kind and chain close is
// counted, and a deny row on the kind of the token when it holds for every kind and for none; a row that needs the scopes, the instant or a
// record is not (the move is judged with them), and neither is a deny row that fires only for some tokens. The way back is a version that
// drops the row.
func denyLockOut(cat Catalogue, d Document, people []lifecycle.Present) []finding {
	m, c := toMeta(d.Meta), Compile(d, cat, "")
	var out []finding
	for _, resource := range slices.Sorted(maps.Keys(deciders)) {
		dr := deciders[resource]
		if !holds(cat, resource) || !c.Governs(resource) {
			continue
		}
		candidates, free, whole := 0, 0, 0
		for _, p := range people {
			if lifecycle.Judge(m, dr.class(dr.lockMove, nil, nil), dr.module+"."+dr.lockMove, dr.module, p, nil) != nil {
				continue
			}
			candidates++
			if !c.refusesPrincipal(resource, dr.lockMove, p) && !c.hidesFrom(resource, p) {
				free++
				also := true
				for _, mv := range dr.alsoMoves {
					also = also && lifecycle.Judge(m, dr.class(mv, nil, nil), dr.module+"."+mv, dr.module, p, nil) == nil && !c.refusesPrincipal(resource, mv, p)
				}
				if also {
					whole++
				}
			}
		}
		if free > 0 && whole == 0 {
			out = append(out, finding{Code: "may_lock_out", Severity: severityOf["may_lock_out"], Pointer: "/meta", Resource: resource,
				Detail: "no principal present that may " + dr.module + "." + dr.lockMove + " may also make the moves it makes over a head (" + strings.Join(dr.alsoMoves, ", ") + "): every " + dr.lockMove + " of a " + resource + " over one would be refused"})
		}
		if candidates > 0 && free == 0 {
			out = append(out, finding{Code: "lock_out", Severity: severityOf["lock_out"], Pointer: "/tables", Resource: resource,
				Detail: "the tables refuse " + dr.module + "." + dr.lockMove + " to every principal present that the meta rows let confirm (" + strconv.Itoa(candidates) + "), by an enforced deny row or because they show none of them a " + resource + ": a pending change of " + resource + " could not be confirmed"})
		}
	}
	return out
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
		fs = append(fs, denyLockOut(cat, d, people)...)
	}
	return fs, r
}

// runReport is the members of the report that checkRun fills.
type runReport struct {
	Cases   []any
	Grid    []any
	LockOut map[string]any
}
