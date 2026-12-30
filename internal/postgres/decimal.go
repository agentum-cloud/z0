// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// fitsNumber measures the canonical text, including any sign. A NULL passes the size
// check and retains the separate computation flag for failures such as division by zero.
// Law: Expression.every_intermediate
func fitsNumber(v string) string {
	return "((length(trim_scale(" + v + ")::text) <= " + strconv.Itoa(model.MaxDecimalText) + ") IS NOT FALSE)"
}

// compared turns the value of a failed arithmetic node into SQL NULL at the comparison
// boundary. In an IN each member has its own flag. Aggregates already return NULL on
// failure. Null tests need the flag as well as the value, so they handle it separately.
func compared(e *model.Expr, root *table, v, ok string) string {
	if ok == "TRUE" || !wideArithmetic(e, root) {
		return v
	}
	return "(CASE WHEN " + ok + " THEN " + v + " END)"
}

// A failed division already has a NULL payload. Only a wide operation can
// instead pass a capped value to a parent. Keep all other CHECK text stable.
func wideArithmetic(e *model.Expr, root *table) bool {
	if e == nil {
		return false
	}
	switch e.Op {
	case model.ExprAdd, model.ExprSub, model.ExprMul, model.ExprDiv:
		return decimalDigits(e, root) > model.MaxDecimalDigits
	case model.ExprFn, model.ExprSize, model.ExprSet, model.ExprUnion, model.ExprDiff, model.ExprMeet, model.ExprChain:
		for _, a := range e.Args {
			if wideArithmetic(a, root) {
				return true
			}
		}
	}
	return false
}

// decimalDigits bounds whole plus fractional digits, leaving room for sign, leading
// zero and point. Keep SQL for provably narrow expressions unchanged, including
// generated columns. An unknown bound always gets the runtime check.
func decimalDigits(e *model.Expr, root *table) int {
	const wide = model.MaxDecimalDigits + 1
	switch e.Op {
	case model.ExprLit:
		s := fmt.Sprint(e.Value)
		if !strings.ContainsAny(s, "eE") {
			return len(s)
		}
	case model.ExprOuter:
		if root != nil {
			if f, ok := root.r.Field(e.Field); ok {
				if f.Type == model.Int {
					return 19
				}
				if f.Type == model.Decimal && f.Precision > 0 {
					return f.Precision
				}
			}
		}
	case model.ExprAdd, model.ExprSub, model.ExprMul, model.ExprDiv:
		// Products add digits, sums may carry one. Division can move all the
		// divisor's fractional places left of the point and appends at most 12.
		extra := 1
		if e.Op == model.ExprDiv {
			extra = model.MaxRoundScale
		}
		return min(wide, decimalDigits(e.Args[0], root)+decimalDigits(e.Args[1], root)+extra)
	}
	return wide
}
