// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package wirejson reads JSON the way z0 holds it: every number as the text it was written in, no repeated member name, no text that is
// not UTF-8. It is below every other package so that the MCP server and the model read bodies the same way.
package wirejson

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
)

// numbers reads every JSON number into an interface value as a json.Number, so that none loses digits.
var numbers = jsonv2.WithUnmarshalers(jsonv2.UnmarshalFromFunc(func(d *jsontext.Decoder, v *any) error {
	if d.PeekKind() != '0' {
		return errors.ErrUnsupported // the default for every other kind
	}
	val, err := d.ReadValue()
	if err == nil {
		*v = json.Number(val)
	}
	return err
}))

// Unmarshal decodes one JSON value from b into out (numbers are json.Number). It refuses what RFC 7493 (I-JSON) refuses: a repeated
// member name and text that is not valid UTF-8 (a lone surrogate included).
func Unmarshal(b []byte, out any) error { return jsonv2.Unmarshal(b, out, numbers) }

// UnmarshalStrict is Unmarshal that also refuses a member a struct does not have.
func UnmarshalStrict(b []byte, out any) error {
	return jsonv2.Unmarshal(b, out, numbers, jsonv2.RejectUnknownMembers(true))
}

// Decode is Unmarshal for the next value of a decoder; the caller looks at what follows.
func Decode(d *jsontext.Decoder, out any) error { return jsonv2.UnmarshalDecode(d, out, numbers) }
