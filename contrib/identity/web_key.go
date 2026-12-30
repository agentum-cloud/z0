// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// The password and optional second factor are used only in this request. Neither
// travels with the key operation, into a retained response, or into a key draft.
type keyReview struct {
	Password string    `json:"password"`
	Code     string    `json:"code"`
	Key      *keyTerms `json:"key"`
	Activate string    `json:"activate"`
	Match    string    `json:"match"`
	Approval string    `json:"approval"`
}

type keyTerms struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Scopes   string `json:"scopes"`
	Audience string `json:"audience"`
	Expires  string `json:"expires_at,omitempty"`
}

var webKeyID = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
var webKeyVersion = regexp.MustCompile("^[0-9]+$")

// WebKeyReady reports whether the built-in issuer can confirm a browser key.
func (k APIKey) WebKeyReady() bool { return k.issuer != nil }

// WebKey is the UI's same-origin confirmation of one direct sign-in for one
// create or activation. Only a cookie page can confirm it. The API still checks
// all permissions, the key limits, ownership, version and any required approval.
func (k APIKey) WebKey(w http.ResponseWriter, r *http.Request, api http.Handler) {
	w.Header().Set("Cache-Control", "no-store")
	p, ok := z0.PrincipalFrom(r.Context())
	email, _ := p.Claims["email"].(string)
	if k.issuer == nil || !ok || p.Kind != z0.KindPerson || p.Via != "" || p.Claims["token_kind"] != tokenKindSession || email == "" {
		problem(w, 403, "forbidden", "Use your own signed-in account.", 0)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		problem(w, 405, "method_not_allowed", "Confirm by POST.", 0)
		return
	}
	if typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); typ != "application/json" {
		problem(w, 415, "unsupported_media", "Send JSON.", 0)
		return
	}
	var in keyReview
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	dec.DisallowUnknownFields()
	id := r.Header.Get("Idempotency-Key")
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || !webKeyID.MatchString(id) ||
		!passwordSized(in.Password) || len(in.Code) > 128 || (in.Approval != "" && !webKeyID.MatchString(in.Approval)) ||
		(in.Key == nil && (!webKeyID.MatchString(in.Activate) || !webKeyVersion.MatchString(in.Match))) ||
		(in.Key != nil && (in.Activate != "" || in.Match != "")) {
		problem(w, 400, "invalid_record", "Review the key and sign in again.", 0)
		return
	}
	target := "/api_keys"
	body := []byte("{}")
	if in.Key == nil {
		target += "/" + in.Activate + "/activate"
	} else {
		body, _ = json.Marshal(in.Key)
	}
	m := k.issuer
	login, ok := m.keySignIn(w, r, p.Actor, email, in.Password, strings.TrimSpace(in.Code))
	if !ok {
		return
	}
	defer func() {
		ctx, stop := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
		defer stop()
		if _, err := m.revokeToken(ctx, login.access, ""); err != nil {
			slog.Error("identity: failed to end a temporary key sign-in")
		}
	}()
	ctx, ok := platform.Confirm(r.Context(), login.access)
	if !ok {
		problem(w, 403, "confirmation_failed", "Check the active account and start again.", 0)
		return
	}
	// Construct the operation from the reviewed fields alone. Never forward the
	// password, browser headers, arbitrary paths, query parameters or methods.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		problem(w, 400, "invalid_record", "Invalid key request.", 0)
		return
	}
	req.RequestURI = target
	req.Host = r.Host
	req.RemoteAddr = r.RemoteAddr
	req.Header.Set("Accept", "application/vnd.z0+json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", id)
	if in.Key == nil {
		req.Header.Set("If-Match", `"`+in.Match+`.z0"`)
	}
	if in.Approval != "" {
		req.Header.Set("Approval-Request", in.Approval)
	}
	api.ServeHTTP(w, req)
}

func (m *Identity) keySignIn(w http.ResponseWriter, r *http.Request, actor, email, password, code string) (pair, bool) {
	user, hash, status, wait := m.checkLogin(r, email, password)
	var login pair
	var err error
	if status == loginOK && actor == user {
		login, err = m.loginTokens(r.Context(), actor, hash, amrPassword, true)
		if err == nil {
			return login, true
		}
		var challenge pendingLogin
		var enrol enrolRequired
		switch {
		case errors.As(err, &challenge):
			if code == "" {
				problem(w, 403, "mfa_required", "Confirm with your password and a second factor.", 0)
				return pair{}, false
			}
			recovery := ""
			if len(code) != totpDigits {
				recovery, code = code, ""
			}
			_, status, wait, err = m.secondStep(r, challenge.challenge, factorName(recovery), m.codeJudge(code, recovery), joinedAMR, m.loginWriter(newUUID(), &login, true))
			if err == nil && status == loginOK {
				return login, true
			}
		case errors.As(err, &enrol):
			problem(w, 403, "mfa_enrolment_required", "Set up a second factor on your account.", 0)
			return pair{}, false
		case errors.Is(err, errSessionRefused), errors.Is(err, errCannotAct), errors.Is(err, errUnverified):
			status = loginForbidden
		default:
			status = loginBusy
		}
	}
	switch status {
	case loginBusy:
		problem(w, 503, "unavailable", "Sign-in is unavailable.", time.Second)
	case loginThrottled:
		problem(w, 429, "too_many_attempts", "Try again later.", wait)
	default:
		problem(w, 403, "confirmation_failed", "Check your account, password and second factor.", 0)
	}
	return pair{}, false
}
