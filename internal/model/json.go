// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json/jsontext"

	"github.com/agentum-cloud/z0/internal/wirejson"
)

// Unmarshal decodes one JSON value from b into out, as the Record holds it (numbers are json.Number). It refuses
// what RFC 7493 (I-JSON) refuses: a repeated member name and text that is not valid UTF-8 (a lone surrogate included).
func Unmarshal(b []byte, out any) error { return wirejson.Unmarshal(b, out) }

// Decode is Unmarshal for the next value of a decoder; the caller looks at what follows.
func Decode(d *jsontext.Decoder, out any) error { return wirejson.Decode(d, out) }
