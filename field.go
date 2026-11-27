package z0

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Field struct {
	Name     string
	Type     Type
	Required bool
	// Filter lets a list be filtered by this field (?name=value, and for Int and
	// Time also ?name_gt, _gte, _lt, _lte) and gives it an index.
	Filter bool
	// Sort lets a list be sorted by this field (?sort=name or ?sort=-name) and
	// gives it an index. Only a Required Int or Time field can be sorted, so the
	// column is never NULL.
	Sort bool
	// Unique means no two live records have the same value here; a write that
	// would make one answers 409. A NULL is never equal to another.
	Unique bool
	// ponytail: Default, Enum, the length and the range are kept by the API and shown in
	// the OpenAPI document; the DDL has no DEFAULT or CHECK for them, so a write that does
	// not go through z0 can break them. Add the CHECKs when something else writes the table.
	// Default is the value a create or a replace gives the field when the body
	// has none (or null). It is a Go value of the field's type: a string, a bool
	// or an int. A patch does not use it; an absent field is kept as it is.
	Default any
	// Enum lists the only values a String field may have.
	Enum []string
	// MinLength and MaxLength bound a text field, in characters (zero is no
	// bound); MaxLength never exceeds what the type itself allows.
	MinLength, MaxLength int
	// Min and Max bound an Int field; nil is no bound. Go 1.26 writes one as new(int64(0)).
	Min, Max *int64
}

// isOK is true for the answer of violation that says there is none.
func isOK(code, _ string) bool { return code == "" }

// textual says the field holds a string, so it may have an Enum and a length.
func (f Field) textual() bool { return types[f.Type].schema["type"] == "string" }

// defaultValue is Default in the form a Record holds.
func (f Field) defaultValue() any {
	switch d := f.Default.(type) {
	case int:
		return json.Number(strconv.Itoa(d))
	case int64:
		return json.Number(strconv.FormatInt(d, 10))
	case string:
		if n := types[f.Type].normalize; n != nil {
			return n(d)
		}
	}
	return f.Default
}

// violation says how v, a value that has the type of the field, breaks what the
// field declares, as a code and a phrase; the code is "" when it does not.
func (f Field) violation(v any) (code, why string) {
	switch x := v.(type) {
	case string:
		n := utf8.RuneCountInString(x)
		switch {
		case f.MinLength > 0 && n < f.MinLength:
			return codeTooShort, fmt.Sprintf("have at least %d characters", f.MinLength)
		case f.MaxLength > 0 && n > f.MaxLength:
			return codeTooLong, fmt.Sprintf("have at most %d characters", f.MaxLength)
		case f.Enum != nil && !slices.Contains(f.Enum, x):
			return codeNotInEnum, "be one of " + strings.Join(f.Enum, ", ")
		}
	case json.Number:
		n, _ := x.Int64()
		switch {
		case f.Min != nil && n < *f.Min:
			return codeTooSmall, fmt.Sprintf("be at least %d", *f.Min)
		case f.Max != nil && n > *f.Max:
			return codeTooLarge, fmt.Sprintf("be at most %d", *f.Max)
		}
	}
	return "", ""
}

// validateRules returns the first fault in what the field declares beyond its type.
func (f Field) validateRules() error {
	if (f.Enum != nil || f.MinLength != 0 || f.MaxLength != 0) && !f.textual() {
		return fmt.Errorf("an Enum, MinLength or MaxLength is for text fields")
	}
	if (f.Min != nil || f.Max != nil) && f.Type != Int {
		return fmt.Errorf("a Min or Max is for an Int field")
	}
	switch {
	case f.MinLength < 0 || f.MaxLength < 0:
		return fmt.Errorf("a MinLength or MaxLength cannot be negative")
	case f.MaxLength > 0 && f.MinLength > f.MaxLength:
		return fmt.Errorf("the MinLength is more than the MaxLength")
	case f.Min != nil && (*f.Min < -maxSafeInt || *f.Min > maxSafeInt) || f.Max != nil && (*f.Max < -maxSafeInt || *f.Max > maxSafeInt):
		return fmt.Errorf("the Min and Max must be between -%d and %d", maxSafeInt, maxSafeInt)
	case f.Min != nil && f.Max != nil && *f.Min > *f.Max:
		return fmt.Errorf("the Min is more than the Max")
	case f.Enum != nil && len(f.Enum) == 0:
		return fmt.Errorf("the Enum is empty")
	}
	bare := f
	bare.Enum = nil // each value of Enum is held to the type and the length, not to Enum itself
	for i, v := range f.Enum {
		if !types[f.Type].check(v) || !isOK(bare.violation(v)) || slices.Contains(f.Enum[:i], v) {
			return fmt.Errorf("the Enum value %q is repeated or not a valid value of the field", v)
		}
	}
	if f.Default != nil {
		d := f.defaultValue()
		switch {
		case !types[f.Type].check(d):
			return fmt.Errorf("the Default %v is not a valid %s", f.Default, f.Type)
		case !isOK(f.violation(d)):
			_, why := f.violation(d)
			return fmt.Errorf("the Default %v must %s", f.Default, why)
		case f.Unique:
			return fmt.Errorf("a Unique field cannot have a Default: every record would get the same value")
		}
	}
	return nil
}

// jsonSchema is the schema of the field: that of its type, with what the field
// declares added. A patch schema leaves Default out, since a patch does not use it.
func (f Field) jsonSchema(patch bool) map[string]any {
	c := map[string]any{}
	for k, v := range types[f.Type].schema {
		c[k] = v
	}
	if f.MinLength > 0 {
		c["minLength"] = f.MinLength
	}
	if f.MaxLength > 0 {
		if m, ok := c["maxLength"].(int); !ok || f.MaxLength < m {
			c["maxLength"] = f.MaxLength
		}
	}
	if f.Enum != nil {
		c["enum"] = f.Enum
	}
	if f.Min != nil {
		c["minimum"] = *f.Min
	}
	if f.Max != nil {
		c["maximum"] = *f.Max
	}
	if !patch && f.Default != nil {
		c["default"] = f.defaultValue()
	}
	return c
}

// The codes of one field's fault, in the errors of a problem.
const (
	codeRequired     = "required"      // a field that must be there is not
	codeWrongType    = "wrong_type"    // a value that is not of the type of its field
	codeUnknownField = "unknown_field" // a member the resource does not declare
	codeTooShort     = "too_short"     // fewer characters than MinLength
	codeTooLong      = "too_long"      // more characters than MaxLength
	codeNotInEnum    = "not_in_enum"   // a value that is not one of Enum
	codeTooSmall     = "too_small"     // a number below Min
	codeTooLarge     = "too_large"     // a number above Max
)

// fieldCodes lists them, for the OpenAPI document.
var fieldCodes = []string{codeRequired, codeWrongType, codeUnknownField, codeTooShort, codeTooLong, codeNotInEnum, codeTooSmall, codeTooLarge}
