// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package oidc

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/agentum-cloud/z0"
)

const maxSub = 255 // bytes, OpenID Connect Core section 2

// principal checks the claims of a token whose signature is good and makes the Principal of it.
func (v *verifier) principal(payload []byte) (z0.Principal, error) {
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil || claims == nil {
		return bad("the claims are not a JSON object")
	}
	if iss, _ := claims["iss"].(string); iss != v.issuer {
		return bad("wrong issuer")
	}
	now := v.c.now()
	exp, ok := seconds(claims["exp"])
	switch {
	case !ok:
		return bad("no valid exp")
	case now.After(exp.Add(v.c.skew)):
		return bad("expired")
	}
	if raw, has := claims["nbf"]; has {
		nbf, ok := seconds(raw)
		switch {
		case !ok:
			return bad("no valid nbf")
		case now.Add(v.c.skew).Before(nbf):
			return bad("not yet valid")
		}
	}
	sub, _ := claims["sub"].(string)
	if sub == "" || len(sub) > maxSub || strings.ContainsRune(sub, 0) {
		return bad("no valid sub")
	}
	aud, ok := list(claims["aud"], false)
	if !ok {
		return bad("no valid aud")
	}
	if v.c.audience != "" && !slices.Contains(aud, v.c.audience) {
		return bad("wrong audience")
	}
	scopes, ok := list(claims["scope"], true) // RFC 9068: a string of words
	if ok && len(scopes) == 0 {
		scopes, ok = list(claims["scp"], true) // Entra: a string, or an array
	}
	if !ok {
		return bad("no valid scope")
	}
	p := z0.Principal{Actor: v.c.prefix + sub, Scopes: scopes, Audience: aud, Claims: claims}
	if v.c.claims != nil {
		var err error
		if p, err = v.c.claims(claims, p); err != nil {
			return z0.Principal{}, fmt.Errorf("%w: refused by the claim mapper", z0.ErrInvalidToken)
		}
	}
	return p, nil
}

// seconds is a NumericDate (seconds since 1970, possibly fractional) as a time; false when it is anything else or out of range.
func seconds(v any) (time.Time, bool) {
	f, ok := v.(float64)
	if !ok || f < 0 || f > 1<<42 {
		return time.Time{}, false
	}
	return time.Unix(int64(f), 0), true
}

// list reads a claim that is a string or an array of strings (a string of words when split); absent is nil and true, anything else
// false.
func list(v any, split bool) ([]string, bool) {
	switch v := v.(type) {
	case nil:
		return nil, true
	case string:
		if split {
			return strings.Fields(v), true
		}
		return []string{v}, true
	case []any:
		out := make([]string, len(v))
		for i, e := range v {
			s, ok := e.(string)
			if !ok {
				return nil, false
			}
			out[i] = s
		}
		return out, true
	}
	return nil, false
}
