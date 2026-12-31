// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The built-in functions that have a SQL twin: Call is the Go meaning, internal/postgres/expr.go the twin.
// fold and date have none (the app's fold and the zone database are Go's alone): the binder computes them where every term is closed.
// Law: Builtins.compile_faithful

package model

import (
	"maps"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Fn is a built-in function of an ExprFn.
type Fn string

const (
	FnRound     = Fn("round")      // (x, S): half-even at S places, S a literal 0..MaxRoundScale
	FnTrim      = Fn("trim")       // (x): U+0020 stripped at both ends
	FnLength    = Fn("length")     // (x): code points
	FnAbs       = Fn("abs")        // (x)
	FnConcat    = Fn("concat")     // (a, b): a NULL in gives NULL
	FnMin       = Fn("min")        // (a, b): numbers
	FnMax       = Fn("max")        // (a, b): numbers
	FnSplitPart = Fn("split_part") // (x, d, n): the n-th piece of x split on d, '' past the end; d not empty, n in 1..2^31-1
)

// MaxRoundScale is the most places `round` keeps: division stops at 12 places.
const MaxRoundScale = 12

// fnSigs is the types of the arguments and of the value of each function: String is a text, Decimal a number (an Int too).
var fnSigs = map[Fn]struct {
	in  []Type
	out Type
}{
	FnRound:     {[]Type{Decimal, Decimal}, Decimal},
	FnTrim:      {[]Type{String}, String},
	FnLength:    {[]Type{String}, Decimal},
	FnAbs:       {[]Type{Decimal}, Decimal},
	FnConcat:    {[]Type{String, String}, String},
	FnMin:       {[]Type{Decimal, Decimal}, Decimal},
	FnMax:       {[]Type{Decimal, Decimal}, Decimal},
	FnSplitPart: {[]Type{String, String, Decimal}, String},
}

// Sig is the types of the arguments and of the value of fn; ok is false for a name that is no function of Call.
func Sig(fn Fn) (in []Type, out Type, ok bool) {
	s, ok := fnSigs[fn]
	return slices.Clone(s.in), s.out, ok
}

// TextOK says s can be computed on and stored: PostgreSQL holds no U+0000 and no invalid UTF-8.
func TextOK(s string) bool { return utf8.ValidString(s) && strings.IndexByte(s, 0) < 0 }

// wholeIn says r is an integer in lo..hi.
func wholeIn(r *big.Rat, lo, hi int64) bool {
	return r.IsInt() && r.Num().IsInt64() && r.Num().Int64() >= lo && r.Num().Int64() <= hi
}

// RoundScale is the S of a round, a literal whole number from 0 to MaxRoundScale.
func (e *Expr) RoundScale() (int, bool) {
	if e.Fn != FnRound || len(e.Args) != 2 || e.Args[1].Op != ExprLit {
		return 0, false
	}
	x, ok := number(e.Args[1].Value)
	if !ok || !wholeIn(x, 0, MaxRoundScale) {
		return 0, false
	}
	return int(x.Num().Int64()), true
}

// halfEven is x rounded to s places, a tie going to the even neighbour.
func halfEven(x *big.Rat, s int) *big.Rat {
	p := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(s)), nil)
	q := new(big.Rat).Mul(x, new(big.Rat).SetInt(p))
	n := new(big.Int).Div(q.Num(), q.Denom()) // the denominator is positive: the floor
	rest := new(big.Int).Sub(q.Num(), new(big.Int).Mul(n, q.Denom()))
	switch rest.Lsh(rest, 1).Cmp(q.Denom()) {
	case 1:
		n.Add(n, big.NewInt(1))
	case 0:
		if n.Bit(0) == 1 {
			n.Add(n, big.NewInt(1))
		}
	}
	return new(big.Rat).SetFrac(n, p)
}

// Call is fn of args in their Record form, nil for NULL. An argument outside its function's domain makes it cannot be computed, even
// beside a NULL; otherwise a NULL in gives NULL. ok is false when it cannot be computed.
func Call(fn Fn, args []any) (v any, ok bool) {
	sig, known := fnSigs[fn]
	if !known || len(args) != len(sig.in) {
		return nil, false
	}
	vals, null := make([]any, len(args)), false
	for i, a := range args {
		switch {
		case a == nil:
			null = true
		case sig.in[i] == String:
			s, isText := a.(string)
			if !isText || !TextOK(s) {
				return nil, false
			}
			vals[i] = s
		default:
			x, isNum := number(a)
			if !isNum {
				return nil, false
			}
			vals[i] = x
		}
	}
	scale, _ := vals[len(vals)-1].(*big.Rat) // round's S, split_part's n
	switch fn {
	case FnRound:
		if scale == nil || !wholeIn(scale, 0, MaxRoundScale) {
			return nil, false
		}
	case FnSplitPart:
		if d, isText := vals[1].(string); isText && d == "" || scale != nil && !wholeIn(scale, 1, math.MaxInt32) {
			return nil, false
		}
	}
	if null {
		return nil, true
	}
	num := func(r *big.Rat) (any, bool) {
		s, ok := numberText(r)
		return s, ok
	}
	switch fn {
	case FnRound:
		return num(halfEven(vals[0].(*big.Rat), int(scale.Num().Int64())))
	case FnTrim:
		return strings.Trim(vals[0].(string), " "), true
	case FnLength:
		return strconv.Itoa(utf8.RuneCountInString(vals[0].(string))), true
	case FnAbs:
		return num(new(big.Rat).Abs(vals[0].(*big.Rat)))
	case FnConcat:
		return vals[0].(string) + vals[1].(string), true
	case FnMin, FnMax:
		a, b := vals[0].(*big.Rat), vals[1].(*big.Rat)
		if (a.Cmp(b) > 0) == (fn == FnMin) {
			a = b
		}
		return num(a)
	}
	parts := strings.Split(vals[0].(string), vals[1].(string)) // FnSplitPart
	if n := int(scale.Num().Int64()); n <= len(parts) {
		return parts[n-1], true
	}
	return "", true
}

// Functions lists the functions with a SQL twin.
func Functions() []Fn { return slices.Sorted(maps.Keys(fnSigs)) }
