// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"maps"
	"slices"
)

// DecisionParamType returns the type of a caller input, with an id read as a reference.
func DecisionParamType(name string) (Type, bool) {
	t, ok := decisionParamTypes[name]
	return t, ok
}

var decisionParamTypes = map[string]Type{
	"int": Int, "decimal": Decimal, "string": String, "bool": Bool,
	"time": Time, "date": Date, "id": Ref,
}

// FitsParam checks a JSON value against a decision table's declared parameter.
// Decimal text has the arithmetic bound. An exponent on the wire must also
// expand to a valid JSON column number. No conversion through float64.
func FitsParam(typ string, v any) bool {
	switch x := v.(type) {
	case json.Number:
		switch typ {
		case "decimal":
			if validDecimal(string(x)) {
				return true
			}
			_, ok := pgNumeric(string(x))
			return ok
		case "int":
			_, err := x.Int64()
			return err == nil && jsonNumber.MatchString(string(x))
		}
	case string:
		t, ok := DecisionParamType(typ)
		if !ok || t != Time && t != Date && t != Ref {
			return typ == "string"
		}
		_, ok = ParamValue(t, x)
		return ok
	case bool:
		return typ == "bool"
	}
	return false
}

// DecisionParams lists the kinds a caller may give.
func DecisionParams() []string { return slices.Sorted(maps.Keys(decisionParamTypes)) }
