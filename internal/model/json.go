// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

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

// Unmarshal decodes one JSON value from b into out, as the Record holds it (numbers are json.Number). It refuses
// what RFC 7493 (I-JSON) refuses: a repeated member name and text that is not valid UTF-8 (a lone surrogate included).
func Unmarshal(b []byte, out any) error { return jsonv2.Unmarshal(b, out, numbers) }

// Decode is Unmarshal for the next value of a decoder; the caller looks at what follows.
func Decode(d *jsontext.Decoder, out any) error { return jsonv2.UnmarshalDecode(d, out, numbers) }
