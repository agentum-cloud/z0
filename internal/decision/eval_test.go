// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// An outside issuer's auth_time, decoded from JSON as a float64 or a json.Number, gives $request.auth_age as contrib/identity's int64 does;
// a value that is no instant (text, NaN, an infinity) gives none.
func TestAuthAgeOutsideClaim(t *testing.T) {
	t.Parallel()
	const login = 1700000000
	at := time.Unix(login+90, 0)
	for name, c := range map[string]struct {
		claim any
		age   any
	}{
		"int64":         {int64(login), int64(90)},
		"float64":       {float64(login), int64(90)},
		"a fraction":    {float64(login) + 0.5, int64(90)},
		"json.Number":   {json.Number("1700000000"), int64(90)},
		"json.Number e": {json.Number("1.7e9"), int64(90)},
		"text":          {"1700000000", nil},
		"NaN":           {math.NaN(), nil},
		"infinity":      {math.Inf(1), nil},
		"a bad Number":  {json.Number("soon"), nil},
	} {
		cr := CredentialOf(nil, map[string]any{"auth_time": c.claim})
		rec := FactsOf(model.Resource{}, model.Request{At: at}, cr).env(model.Resource{}).Slots["request"].Rec
		if got, ok := rec["auth_age"]; got != c.age || ok != (c.age != nil) {
			t.Errorf("%s: auth_age %v (%v), want %v", name, got, ok, c.age)
		}
	}
}
