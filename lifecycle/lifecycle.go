// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package lifecycle is the mechanism of a change that people and agents decide together: the meta rows (data) that say who may confirm
// which class of change and how many, the one evaluation of a decision against them ([Judge]), the count of confirmations, the lock-out
// test that no class of change is left without enough deciders, and the hash of the trail that records every activation. It names no kind
// and holds no rule of who approves: the meta rows are the rule, and a module reads them from the version in force before the change.
// Experimental.
package lifecycle

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/agentum-cloud/z0"
)

// A Class is what a change is: ordinary (no table or meta row changes), narrows (it takes authority away, provably), widens (anything else
// that changes a table) or meta (it changes the meta rows themselves).
type Class string

// The four classes.
const (
	ClassOrdinary Class = "ordinary"
	ClassNarrows  Class = "narrows"
	ClassWidens   Class = "widens"
	ClassMeta     Class = "meta"
)

// The moves a change is decided by: the vocabulary of the meta rows is "<module>.<move>", for example "policy.approve".
const (
	Approve  = "approve"
	Confirm  = "confirm"
	Activate = "activate"
)

// A ClassRule says how a change of one class is decided: Need distinct actors confirm it (an approval is needed even when Need is 0),
// Apart says no confirmer is a writer of the change, and Moves are the moves that may decide it.
type ClassRule struct {
	Need  int
	Apart bool
	Moves []string
}

// Meta is the decoded meta rows of a version: Who are the actors that may decide (nil: everyone with the scope; empty: no one), the rule of
// each class, and the moves kept to a person who acts for themselves.
type Meta struct {
	Who        []string
	Classes    map[Class]ClassRule
	PersonOnly []string
}

// A Principal is who acts: the actor, the agent that acts for them ("" when none) and the kind of the token.
type Principal struct {
	Actor, Via string
	Kind       z0.Kind
}

// An Approval is one stored confirmation: who gave it, as the token said at the time.
type Approval = Principal

// Classifier is a module's reading of two documents: the class when it can show it, false when it cannot.
type Classifier func(old, new []byte) (Class, bool)

// Classify is the class of a change as the server computes it, never as a request says it. Whatever the classifier cannot show (no
// classifier, a refusal, a class that is not one of the four) is a widening: it fails closed.
func Classify(f Classifier, old, new []byte) Class {
	if f == nil {
		return ClassWidens
	}
	c, ok := f(old, new)
	if !ok || !slices.Contains([]Class{ClassOrdinary, ClassNarrows, ClassWidens, ClassMeta}, c) {
		return ClassWidens
	}
	return c
}

// MayDecide says whether p may take part at all: the floor (a principal of unknown kind or of kind system never decides anything) and the
// Who of the meta rows. It is also what may propose, check and read.
func MayDecide(m Meta, p Principal) error {
	switch {
	case p.Actor == "":
		return errors.New("no actor")
	case p.Kind == z0.KindUnknown || p.Kind == z0.KindSystem:
		return errors.New("a principal of this kind decides nothing")
	case m.Who != nil && !slices.Contains(m.Who, p.Actor):
		return errors.New("the meta rows do not name this actor")
	}
	return nil
}

// Judge is the one evaluation of a decision move: nil when p may make move ("<module>.<name>") on a change of class c. The writers are those
// of the change; for the moves Approve and Confirm a confirmer who shares an id (actor or agent) with a writer is refused when the class says apart.
func Judge(m Meta, c Class, move, module string, p Principal, writers []z0.Author) error {
	if err := MayDecide(m, p); err != nil {
		return err
	}
	if mod, _, _ := strings.Cut(move, "."); mod != module {
		return fmt.Errorf("the move %q is not a decision of module %q", move, module)
	}
	if slices.Contains(m.PersonOnly, move) && (p.Kind != z0.KindPerson || p.Via != "") {
		return fmt.Errorf("the move %q is kept to a person who acts for themselves", move)
	}
	cr, ok := m.Classes[c]
	if !ok || !slices.Contains(cr.Moves, move) {
		return fmt.Errorf("the meta rows do not let %q decide a change of class %q", move, c)
	}
	if cr.Apart && (strings.HasSuffix(move, "."+Approve) || strings.HasSuffix(move, "."+Confirm)) && Shares(p, writers) {
		return errors.New("a confirmer is apart from the writers of the change")
	}
	return nil
}

// Shares says whether p is, or acts through, one of the writers: an id of p (actor, agent) is an id of an author (actor, agent).
func Shares(p Principal, writers []z0.Author) bool {
	for _, w := range writers {
		for _, a := range []string{p.Actor, p.Via} {
			if a != "" && (a == w.Actor || a == w.Via) {
				return true
			}
		}
	}
	return false
}

// Need is how many distinct actors confirm a change of class c: the Need of the meta rows, at least one.
func Need(m Meta, c Class) int { return max(1, m.Classes[c].Need) }

// Confirmations counts the distinct actors among approvals that Judge lets confirm a change of class c: a row for a person judged twice, or
// by two tokens of one actor, counts once.
func Confirmations(m Meta, c Class, module string, approvals []Approval, writers []z0.Author) int {
	seen := map[string]bool{}
	for _, a := range approvals {
		if Judge(m, c, module+"."+Approve, module, a, writers) == nil {
			seen[a.Actor] = true
		}
	}
	return len(seen)
}

// A Present is a principal that exists now, for the lock-out count.
type Present = Principal

// The four classes in the order a lock-out test reads them.
var classes = []Class{ClassOrdinary, ClassNarrows, ClassWidens, ClassMeta}

// LockOut says nil when every class of change of m can be completed by the principals present whoever wrote the change: enough distinct
// actors may approve, apart from the writer where the class says so, and one may activate. It is the test that a document is never put in
// force that nobody present can change again. The writer is any one present principal, counted through its chain: an agent that acts for
// the writer shares an id with them, so it is the writer too, and is no second pair of eyes.
func LockOut(m Meta, module string, present []Present) error {
	return LockOutWith(m, module, present, nil)
}

// LockOutWith is [LockOut] for a change whose writers are already known: one more present principal may still write it (the one who checks
// it, or edits it), and the class must still be completable without them. It says nil when it is, whoever that is.
func LockOutWith(m Meta, module string, present []Present, writers []z0.Author) error {
	for _, c := range classes {
		cr, ok := m.Classes[c]
		if !ok {
			return fmt.Errorf("the class %q has no rule", c)
		}
		approvers, activators := count(m, c, module, present, writers)
		need := Need(m, c)
		if len(activators) < 1 || len(approvers) < need {
			return fmt.Errorf("a change of class %q could not be completed by the principals present: %d may approve of %d needed, %d may activate", c, len(approvers), need, len(activators))
		}
		if !cr.Apart {
			continue
		}
		if worst := removedByOneMore(approvers, present, m); len(approvers)-worst < need {
			return fmt.Errorf("a change of class %q could not be completed by the principals present if one more of them wrote it: %d may approve of %d needed, %d of them share an id with one writer", c, len(approvers), need, worst)
		}
	}
	return nil
}

// Completable says nil when every class can be completed by the principals present for a change with exactly these writers.
func Completable(m Meta, module string, present []Present, writers []z0.Author) error {
	for _, c := range classes {
		if _, ok := m.Classes[c]; !ok {
			return fmt.Errorf("the class %q has no rule", c)
		}
		approvers, activators := count(m, c, module, present, writers)
		if need := Need(m, c); len(activators) < 1 || len(approvers) < need {
			return fmt.Errorf("a change of class %q could not be completed by the principals present: %d may approve of %d needed, %d may activate", c, len(approvers), need, len(activators))
		}
	}
	return nil
}

// count is the distinct actors present that Judge lets approve, and those it lets activate, a change of class c with these writers.
func count(m Meta, c Class, module string, present []Present, writers []z0.Author) (approvers, activators map[string]Present) {
	approvers, activators = map[string]Present{}, map[string]Present{}
	for _, p := range present {
		if Judge(m, c, module+"."+Approve, module, p, writers) == nil {
			approvers[p.Actor] = p
		}
		if Judge(m, c, module+"."+Activate, module, p, writers) == nil {
			activators[p.Actor] = p
		}
	}
	return approvers, activators
}

// removedByOneMore is the most approvers one more writer takes away: the present principals that may decide, each as the writer, and the
// approvers that share an id (actor or agent) with them. An id is shared through the chain, so Ana and the agent that acts for Ana go together.
func removedByOneMore(approvers map[string]Present, present []Present, m Meta) int {
	byID := map[string]map[string]bool{}
	for actor, p := range approvers {
		for _, id := range []string{p.Actor, p.Via} {
			if id != "" {
				if byID[id] == nil {
					byID[id] = map[string]bool{}
				}
				byID[id][actor] = true
			}
		}
	}
	worst := 0
	for _, w := range present {
		if MayDecide(m, w) != nil {
			continue
		}
		gone := map[string]bool{}
		for _, id := range []string{w.Actor, w.Via} {
			for actor := range byID[id] {
				gone[actor] = true
			}
		}
		worst = max(worst, len(gone))
	}
	return worst
}

// A TrailRow is one row of the trail of activations as the database stores it. Every field but the chain (PrevHash, Hash) is hashed.
type TrailRow struct {
	Seq                                     int64
	Version, From                           string
	Kind, Actor, ActorKind, Via             string
	Digest, ReportDigest, Reason, RequestID string
	Acknowledged                            string // the findings the activation named, as the codes joined with ","
	PrevHash, Hash                          string
}

// Sum is the hash of the row after prev: the sha256 over every field but the chain, joined with "|" (the form the module's SQL uses).
func (r TrailRow) Sum(prev string) string {
	s := strings.Join([]string{prev, strconv.FormatInt(r.Seq, 10), r.Version, r.From, r.Kind, r.Actor, r.ActorKind, r.Via, r.Digest, r.ReportDigest, r.Reason, r.RequestID, r.Acknowledged}, "|")
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// VerifyTrail checks a trail in order of Seq: each row names the hash of the one before (the first none) and its own hash is its Sum.
func VerifyTrail(rows []TrailRow) error {
	prev := ""
	for i, r := range rows {
		if r.PrevHash != prev || r.Hash != r.Sum(prev) {
			return fmt.Errorf("the trail breaks at row %d (seq %d)", i, r.Seq)
		}
		prev = r.Hash
	}
	return nil
}
