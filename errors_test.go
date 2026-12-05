// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// lines are where each declaration below put its builder: a Fields method records the line after its own Caller call.
var lines = map[string]int{}

func mark(name string) {
	_, _, l, _ := runtime.Caller(1)
	lines[name] = l + 1
}

type typoA struct{ Schema }
type typoB struct{ Schema }
type typoC struct{ Schema }
type typoD struct{ Schema }

func (typoA) Fields() []Field {
	mark("a")
	return []Field{String("a").Min(1)}
}

func (typoB) Fields() []Field {
	mark("b")
	return []Field{Int("b").Sort().Optional()}
}

func (typoC) Fields() []Field {
	mark("c")
	return []Field{String("c").Values("x")}
}

func (typoD) Fields() []Field {
	mark("d")
	return []Field{Enum("d")}
}

// Four typos in four types give four lines in one run, each at the line of its own builder.
func TestEveryTypoIsReportedAtItsLine(t *testing.T) {
	_, err := resources([]Interface{typoA{}, typoB{}, typoC{}, typoD{}})
	if err == nil {
		t.Fatal("no error")
	}
	got := strings.Split(err.Error(), "\n")
	for i, name := range []string{"a", "b", "c", "d"} {
		want := fmt.Sprintf("errors_test.go:%d: resource \"typo%s\": field \"%s\"", lines[name], name, name)
		if len(got) != 4 || !strings.HasPrefix(got[i], want) {
			t.Fatalf("line %d: want prefix %q in\n%s", i, want, err)
		}
	}
}

type manyFaults struct{ Schema }

func (manyFaults) Fields() []Field {
	mark("m1")
	return []Field{
		String("x"),
		String("x"),
		String("id"),
		Enum("e").Values("p", "q").Default("z"),
	}
}

// A duplicate, a reserved name and an Enum default outside its list come in the same run.
func TestDuplicateReservedAndEnumDefaultTogether(t *testing.T) {
	_, err := resources([]Interface{manyFaults{}})
	if err == nil {
		t.Fatal("no error")
	}
	got := strings.Split(err.Error(), "\n")
	l := lines["m1"]
	for i, want := range []string{
		fmt.Sprintf("errors_test.go:%d: resource \"many_faults\": field \"x\" is duplicated", l+2),
		fmt.Sprintf("errors_test.go:%d: resource \"many_faults\": field \"id\" is duplicated or reserved", l+3),
		fmt.Sprintf("errors_test.go:%d: resource \"many_faults\": field \"e\": the Default \"z\"", l+4),
	} {
		if len(got) != 3 || !strings.HasPrefix(got[i], want) {
			t.Fatalf("line %d: want prefix %q in\n%s", i, want, err)
		}
	}
}

type oddPlural struct{ Schema }

func (oddPlural) Plural() string { return "Odd Plural" }
func (oddPlural) Fields() []Field {
	mark("op")
	return []Field{String("a")}
}

// A fault of the resource itself is at its Fields method, and a fault found across resources is at the later one; the
// faults come in the order of their lines, whichever resource they belong to.
func TestAResourceFaultIsAtItsFieldsMethod(t *testing.T) {
	_, err := resources([]Interface{oddPlural{}, typoA{}, typoA{}})
	if err == nil {
		t.Fatal("no error")
	}
	got := strings.Split(err.Error(), "\n")
	first := fmt.Sprintf("errors_test.go:%d: resource \"typoa\": name or plural", lines["a"]-2)
	if len(got) != 4 || !strings.HasPrefix(got[0], first) || !strings.HasPrefix(got[3], fmt.Sprintf("errors_test.go:%d: resource \"odd_plural\": plural", lines["op"]-2)) {
		t.Fatalf("\n%s", err)
	}
}

// The place of a builder is where the user called it, whichever builder it is.
func TestABuilderKnowsItsPlace(t *testing.T) {
	_, file, line, _ := runtime.Caller(0)
	for i, b := range []*FieldBuilder{
		String("a"),
		Int("a"),
		Bool("a"),
		Time("a"),
		Email("a"),
		Phone("a"),
		URL("a"),
		Domain("a"),
		Enum("a"),
	} {
		if b.pos != (pos{file, line + 2 + i}) {
			t.Errorf("builder %d: %v, want %s:%d", i, b.pos, file, line+2+i)
		}
	}
}

func TestPosAsGoReportsIt(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	if s := (pos{file, 7}).String(); s != "errors_test.go:7" {
		t.Errorf("below the working directory: %q", s)
	}
	if s := (pos{"/elsewhere/x/order.go", 9}).String(); s != "order.go:9" {
		t.Errorf("outside it: %q", s)
	}
	if s := (pos{}).String(); s != "" {
		t.Errorf("no place: %q", s)
	}
}

// Run prints each problem on a line of its own and exits 1.
func TestRunPrintsEveryProblemOnItsOwnLine(t *testing.T) {
	var out, errb bytes.Buffer
	if c := run(context.Background(), nil, env(map[string]string{"Z0_STORE": "memory"}), nil, &out, &errb, []Interface{typoA{}, typoB{}, nilField{}}, allowAllSeed([]Interface{typoA{}, typoB{}, nilField{}})...); c != 1 {
		t.Errorf("exit %d", c)
	}
	if n := strings.Count(errb.String(), "\n"); n != 3 {
		t.Errorf("%d lines:\n%s", n, errb.String())
	}
}

type seven struct{ Schema }

// Fields lines up seven mistakes, one builder to a line; the test reads the line numbers from this slice.
func (seven) Fields() []Field {
	mark("seven")
	return []Field{
		String("a").Min(1),
		Int("b").Sort().Optional(),
		String("c").Values("x"),
		Enum("d"),
		String("e").Filter(),
		String("f").Unique().MaxLen(900),
		Int("g").Default("no"),
	}
}

// A file with seven mistakes reports seven, once each, in the order of its lines.
func TestSevenMistakesAreSevenLines(t *testing.T) {
	_, err := resources([]Interface{seven{}})
	if err == nil {
		t.Fatal("no error")
	}
	got := strings.Split(err.Error(), "\n")
	if len(got) != 7 {
		t.Fatalf("%d lines, want 7:\n%s", len(got), err)
	}
	for i, name := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		want := fmt.Sprintf("errors_test.go:%d: resource \"seven\": field \"%s\"", lines["seven"]+1+i, name)
		if !strings.HasPrefix(got[i], want) {
			t.Errorf("line %d: want prefix %q in %q", i, want, got[i])
		}
	}
}

type wrongPlural struct{ Schema }

func (wrongPlural) Plural() []string { return nil }
func (wrongPlural) Fields() []Field  { return []Field{String("a")} }

type wrongEdges struct{ Schema }

func (wrongEdges) Edges() []*EdgeBuilder { return nil }
func (wrongEdges) Fields() []Field       { return []Field{String("a")} }

type wrongPolicy struct{ Schema }

func (wrongPolicy) Policy() func()  { return nil }
func (wrongPolicy) Fields() []Field { return []Field{String("a")} }

type sigPublic struct{ Schema }

func (sigPublic) Public() []string { return nil }
func (sigPublic) Fields() []Field  { return []Field{String("a")} }

type sigIndexes struct{ Schema }

func (sigIndexes) Indexes() []string { return nil }
func (sigIndexes) Fields() []Field   { return []Field{String("a")} }

type sigWriters struct{ Schema }

func (sigWriters) Writers() int    { return 0 }
func (sigWriters) Fields() []Field { return []Field{String("a")} }

type sigMoves struct{ Schema }

func (sigMoves) Moves() []string { return nil }
func (sigMoves) Fields() []Field { return []Field{String("a")} }

type twoFaults struct{ Schema }

func (twoFaults) Public() []Op    { return []Op{} }
func (twoFaults) Writers() int    { return 0 }
func (twoFaults) Fields() []Field { return []Field{String("a")} }

// Two faults of one resource are at one line, so they come in the order of the code: a method of the wrong signature
// (the table optionalMethods) before a fault of the value a right method returns. The texts do not change with the order.
func TestTwoFaultsOfOneResourceComeInTheOrderOfTheCode(t *testing.T) {
	_, err := resources([]Interface{twoFaults{}})
	if err == nil {
		t.Fatal("no error")
	}
	got := strings.Split(err.Error(), "\n")
	if len(got) != 2 || !strings.Contains(got[0], "Writers is func") || !strings.Contains(got[1], "Public() names no operation") {
		t.Fatalf("\n%s", err)
	}
}

// Plural or Edges with another signature than the documented one is a fault, not a method that is silently left out.
func TestAMethodWithTheWrongSignatureIsAFault(t *testing.T) {
	for _, tc := range []struct {
		s    Interface
		want string
	}{
		{wrongPlural{}, `resource "wrong_plural": Plural is func(*z0.wrongPlural) []string (receiver first), want func (wrongPlural) Plural() string`},
		{wrongPolicy{}, `resource "wrong_policy": Policy is func(*z0.wrongPolicy) func() (receiver first), want func (wrongPolicy) Policy() z0.Rule`},
		{wrongEdges{}, `resource "wrong_edges": Edges is func(*z0.wrongEdges) []*z0.EdgeBuilder (receiver first), want func (wrongEdges) Edges() []z0.Edge`},
		{sigPublic{}, `resource "sig_public": Public is func(*z0.sigPublic) []string (receiver first), want func (sigPublic) Public() []z0.Op`},
		{sigIndexes{}, `resource "sig_indexes": Indexes is func(*z0.sigIndexes) []string (receiver first), want func (sigIndexes) Indexes() []z0.Index`},
		{sigWriters{}, `resource "sig_writers": Writers is func(*z0.sigWriters) int (receiver first), want func (sigWriters) Writers() bool`},
		{sigMoves{}, `resource "sig_moves": Moves is func(*z0.sigMoves) []string (receiver first), want func (sigMoves) Moves() []z0.Move`},
	} {
		_, err := resources([]Interface{tc.s})
		if err == nil || !strings.HasSuffix(err.Error(), tc.want) || !strings.HasPrefix(err.Error(), "errors_test.go:") {
			t.Errorf("%T: %v", tc.s, err)
		}
	}
}
