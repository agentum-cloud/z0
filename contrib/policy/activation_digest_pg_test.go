// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"maps"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/lifecycle"
)

// checkedAndApproved is a version checked and approved against the seed, with the count of the whole checks that ran so far.
func checkedAndApproved(t *testing.T) (l *lc, v2 string, runs *int) {
	t.Helper()
	runs = new(int)
	freshProbe = func() { *runs++ }
	was := checker
	checker = func() string { return "this release" } // a test binary says nothing of its build
	t.Cleanup(func() { freshProbe, checker = nil, was })
	l = newLC(t, docOf(metaOne, `[`+rowA+`]`))
	v2 = l.propose("ann", docOf(metaOne, `[`+rowA+`,`+rowB+`]`))
	if code, out := l.move("ann", v2, "check"); code != 200 {
		t.Fatalf("check: %d %s", code, out)
	}
	if l.approve("ann", v2) != 201 {
		t.Fatal("approve")
	}
	return l, v2, runs
}

// With the digests of its inputs the same, the activation keeps the verdict the check stored: the search does not run again.
func TestActivationKeepsTheStoredVerdictWhenTheDigestsOfItsInputsAreTheSame(t *testing.T) {
	l, v2, runs := checkedAndApproved(t)
	before := *runs
	if code, out := l.move("ann", v2, "activate"); code != 200 {
		t.Fatalf("activate: %d %s", code, out)
	}
	if *runs != before {
		t.Fatalf("the whole check ran %d more times at the activation", *runs-before)
	}
	if l.head() != v2 {
		t.Fatal("the head did not move")
	}
}

// A report made for other inputs never activates: when the catalogue, or the population, changed between the approval and the activation the
// whole check runs again (it is what refuses), as it did before the digests.
func TestActivationRunsTheWholeCheckAndRefusesWhenAnInputChanged(t *testing.T) {
	t.Run("the catalogue", func(t *testing.T) {
		l, v2, runs := checkedAndApproved(t)
		runningMu.Lock()
		was := running
		next := maps.Clone(running)
		next["extra"] = next["order"]
		running = next
		runningMu.Unlock()
		t.Cleanup(func() { runningMu.Lock(); running = was; runningMu.Unlock() })
		before := *runs
		if code, _ := l.move("ann", v2, "activate"); code == 200 {
			t.Fatal("activated on a report made against another catalogue")
		}
		if *runs == before {
			t.Fatal("the whole check did not run again")
		}
		if l.head() == v2 {
			t.Fatal("the head moved")
		}
	})
	t.Run("the population", func(t *testing.T) {
		l, v2, runs := checkedAndApproved(t)
		setPopulation(t, func(_ context.Context) ([]lifecycle.Present, error) {
			p, _ := people()
			return append(p, lifecycle.Present{Actor: "dan", Kind: z0.KindPerson}), nil
		})
		before := *runs
		if code, _ := l.move("ann", v2, "activate"); code == 200 {
			t.Fatal("activated on a report made for another population")
		}
		if *runs == before {
			t.Fatal("the whole check did not run again")
		}
	})
	t.Run("the same count of another set of people", func(t *testing.T) {
		l, v2, _ := checkedAndApproved(t)
		setPopulation(t, func(_ context.Context) ([]lifecycle.Present, error) {
			p, _ := people()
			p[3] = lifecycle.Present{Actor: "eve", Kind: z0.KindAgent}
			return p, nil
		})
		if code, _ := l.move("ann", v2, "activate"); code == 200 {
			t.Fatal("activated on a report made for other principals")
		}
	})
}

// The digests cover the inputs of a check, and the checker covers the check itself: a release that checks otherwise runs the whole check at the
// activation (and so does a build that cannot say what it is).
func TestActivationRunsTheWholeCheckWhenTheCheckerIsAnother(t *testing.T) {
	for name, next := range map[string]string{"another release": "the next release", "a build that cannot say": ""} {
		t.Run(name, func(t *testing.T) {
			l, v2, runs := checkedAndApproved(t)
			checker = func() string { return next }
			before := *runs
			if code, _ := l.move("ann", v2, "activate"); code == 200 {
				t.Fatal("activated on the verdict of another checker")
			}
			if *runs == before {
				t.Fatal("the whole check did not run again")
			}
		})
	}
}
