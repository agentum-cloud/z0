// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package oidc

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/agentum-cloud/z0"
)

const maxSub = 255 // bytes, OpenID Connect Core section 2

// ownClaims are the claim names that z0's own code reads from Principal.Claims as facts it set itself (contrib/identity sets them on its
// tokens; core reads the first as the token kind). An outside issuer's claim of one of these names is never copied: a token kind or
// id from the IdP would pass for z0's own. A [WithClaims] mapper may still set them on purpose. List every such name here. amr and auth_time
// are not listed: they are the issuer's own claims too, and core reads them only in the Go types contrib/identity sets, never in the
// types of decoded JSON. run_id, key and node are the claims of a flow's run (core reads them to fence a run's token: its run, the key of its
// call and its step), trigger_key those of the read that starts a run.
var ownClaims = []string{"token_kind", "token_id", "run_id", "key", "node", "trigger_key"}

// principal checks the claims of a token whose signature is good and makes the Principal of it.
func (v *verifier) principal(payload []byte) (z0.Principal, error) {
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil || claims == nil || !utf8.Valid(payload) {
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
	if !validSub(sub) {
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
	if !v.c.idTokens && len(scopes) == 0 {
		for _, k := range []string{"nonce", "at_hash", "c_hash"} { // an ID token has them; some providers have put a nonce in access tokens, which have a scope
			if _, has := claims[k]; has {
				return bad("an ID token, not an access token")
			}
		}
	}
	for _, k := range ownClaims {
		delete(claims, k)
	}
	p := z0.Principal{Actor: v.c.prefix + sub, Scopes: scopes, Audience: aud, Claims: claims}
	if k, _ := claims[v.c.kindName].(string); v.c.kindName != "" {
		p.Kind = z0.ParseKind(k)
	}
	if v.c.claims != nil {
		var err error
		if p, err = v.c.claims(claims, p); err != nil {
			return z0.Principal{}, fmt.Errorf("%w: refused by the claim mapper", z0.ErrInvalidToken)
		}
	}
	if p.Actor == operatorActor {
		return bad("the actor is the operator's name")
	}
	return p, nil
}

// operatorActor is the actor of the command line of contrib/identity (z0identity and the functions it calls): the rows of an app name it, so no
// token of an issuer, whatever its sub, gives that actor. (The package cannot import contrib/identity: its dependencies are a test.)
const operatorActor = "cli"

// validSub is a string of at most 255 bytes that is not only white space and holds no control or format character (a bidi override, a
// zero width space, a BOM), no line or paragraph separator, nor U+FFFD, which is what
// the JSON decoder makes of a byte or an escape that is not Unicode (an actor made of it could clash with another one).
func validSub(s string) bool {
	if len(s) > maxSub || strings.TrimSpace(s) == "" {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) || r == utf8.RuneError
	})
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
