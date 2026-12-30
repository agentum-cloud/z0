// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

func TestWithdrawalRequiresANewConsentReview(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	askTheRows(m)
	ann := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	servedWith(m)
	a := newAgent(t, m)
	_, chal := pkce()
	if code, w := a.code(c, "ann@example.com", chal, "scope", "notes:read"); code == "" {
		t.Fatalf("initial consent status %d", w.Code)
	}
	var gid string
	if err := pool.QueryRow(t.Context(), "SELECT id::text FROM oauth_grants WHERE actor_id = $1", ann).Scan(&gid); err != nil {
		t.Fatal("missing initial grant")
	}
	_, chal = pkce()
	w := a.do("GET", authz(c, chal, "scope", "notes:read notes:write"), nil)
	id := reqID(w)
	link := w.Header().Get("Location")
	if !strings.HasPrefix(link, "/consent") {
		t.Fatalf("expected review, status %d", w.Code)
	}
	first := a.do("GET", link, nil)
	if first.Code != 200 || !strings.Contains(first.Body.String(), "Already granted for this address") || a.mark == "" {
		t.Fatalf("missing held scopes %d", first.Code)
	}
	shown := a.mark
	form := a.consentForm(id, "approve")
	a.do("GET", "/account", nil)
	res := a.do("POST", "/account/revoke", url.Values{"id": {gid}, "csrf": {a.cookies[cookieCSRF]}})
	if res.Code != 303 || countWhere(t, pool, "oauth_grants", "id = $1::uuid AND revoked_at IS NOT NULL", gid) != 1 {
		t.Fatalf("withdraw status %d", res.Code)
	}
	after := a.do("POST", "/consent", form)
	if countWhere(t, pool, "oauth_grants", "actor_id=$1 AND revoked_at IS NULL AND deleted_at IS NULL", ann) != 0 {
		t.Fatal("restored a withdrawn grant")
	}
	if after.Code != 200 || strings.Contains(after.Body.String(), "Already granted for this address") || a.mark == "" {
		t.Fatalf("review state %d", after.Code)
	}
	t.Logf("held scopes shown before, absent after withdrawal; same review mark: %v", shown == a.mark)
	if shown == a.mark {
		t.Error("Expected a different review marker for a different grant summary")
	}
}

// Helpers that test the grant alone do not have an authorization request.
func (m *Identity) writeGrant(ctx context.Context, bs bsession, c client, scopes, aud []string) error {
	return m.grantTx(ctx, bs, c, scopes, aud, nil)
}

func TestOnlyOneConsentDecisionCommits(t *testing.T) {
	t.Parallel()
	for _, first := range []string{"deny", "approve", "expiry"} {
		t.Run(first, func(t *testing.T) {
			t.Parallel()
			m, pool, _ := pm(t)
			askTheRows(m)
			ann := signed(t, m, "ann@example.com", goodPassword, true)
			c := newClient(t, pool, nil)
			servedWith(m)
			a := newAgent(t, m)
			_, chal := pkce()
			if code, w := a.code(c, "ann@example.com", chal, "scope", "notes:read"); code == "" {
				t.Fatalf("initial status %d", w.Code)
			}
			w := a.do("GET", authz(c, chal, "scope", "notes:read notes:write"), nil)
			id := reqID(w)
			if id == "" || a.do("GET", w.Header().Get("Location"), nil).Code != 200 {
				t.Fatal("no review")
			}
			deny := a.consentForm(id, "deny")
			before := countWhere(t, pool, "token", "kind='code'")
			// Pause after all preflight checks, before the grant write. Finish the
			// other transaction synchronously. A serialization retry must lose too.
			intervened := false
			if first != "approve" {
				m.Spy(func(q z0.Request, _ z0.Principal) {
					if intervened || q.Resource != "oauth_grant" || q.Op != grantActionWiden {
						return
					}
					intervened = true
					if first == "expiry" {
						exec(t, pool, `UPDATE auth_request SET expires_at=now() WHERE digest=$1`, z0.DigestOf(id))
						return
					}
					d := a.do("POST", "/consent", deny)
					if !strings.Contains(d.Header().Get("Location"), "access_denied") {
						t.Errorf("denial %d", d.Code)
					}
				})
			}
			yes := a.do("POST", "/consent", a.consentForm(id, "approve"))
			want := "notes:read"
			if first == "approve" {
				want += " notes:write"
				before++
				if !strings.Contains(yes.Header().Get("Location"), "code=") {
					t.Fatalf("no code: %d", yes.Code)
				}
				if d := a.do("POST", "/consent", deny); d.Code != 400 || d.Header().Get("Location") != "" {
					t.Errorf("second decision: %d", d.Code)
				}
			} else if !intervened || yes.Code != 400 || yes.Header().Get("Location") != "" {
				t.Errorf("intervened %v, approval %d", intervened, yes.Code)
			}
			if countWhere(t, pool, "token", "kind='code'") != before || countWhere(t, pool, "oauth_grants", "actor_id=$1 AND scopes=$2 AND revoked_at IS NULL", ann, want) != 1 {
				t.Error("grant and code did not follow the winner")
			}
		})
	}
}

// A refusal while issuing the code must remain an OAuth refusal. The
// earlier grant write in that transaction must leave no new permission.
func TestSessionRefusalAtIssueRollsBackConsent(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	askTheRows(m)
	setIssue := m.HookIssues()
	ann := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	servedWith(m)
	a := newAgent(t, m)
	_, challenge := pkce()
	id := reqID(a.do("GET", authz(c, challenge, "scope", "notes:read"), nil))
	login := a.login(id, "ann@example.com", goodPassword)
	if !strings.HasPrefix(login.Header().Get("Location"), "/consent") {
		t.Fatal("expected the first consent page")
	}
	review := a.do("GET", login.Header().Get("Location"), nil)
	if review.Code != 200 || a.mark == "" {
		t.Fatal("no review")
	}
	setIssue(func() error { return z0.ErrForbidden })
	w := a.do("POST", "/consent", a.consentForm(id, "approve"))
	if errorOf(w) != "access_denied" {
		t.Errorf("missing OAuth refusal, status %d", w.Code)
	}
	if countWhere(t, pool, "token", "kind='code'") != 0 || countWhere(t, pool, "oauth_grants", "actor_id=$1", ann) != 0 {
		t.Fatal("session refusal left a code or grant")
	}
}

// Equal display text cannot merge an addition into the existing grant. Editing
// only the explanation preserves a pending decision and the exact token scope.
func TestScopeCopyDoesNotChangeAConsentDecision(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := newAgent(t, m)
	_, chal := pkce()
	if code, w := a.code(c, "ann@example.com", chal, "scope", "notes:read"); code == "" {
		t.Fatalf("first consent status %d", w.Code)
	}
	// The provider-only fixture has no application schemas. Supply the
	// note list decision and both descriptions as they would arrive at bind.
	other := m.allowed
	m.allowed = func(ctx context.Context, req z0.Request, p z0.Principal) error {
		if req.Resource == "note" && req.Op == z0.OpList {
			return nil
		}
		return other(ctx, req, p)
	}
	m.uses = map[string]scopeUse{
		"notes:read":  {resource: "note", description: "Handle notes", rank: rankRead},
		"notes:write": {resource: "note", description: "Handle notes", rank: rankChange},
	}
	verifier, chal := pkce()
	w := a.do("GET", authz(c, chal, "scope", "notes:write"), nil)
	id := reqID(w)
	page := a.do("GET", w.Header().Get("Location"), nil)
	body := page.Body.String()
	if !strings.Contains(body, "Already granted for this address <strong>Handle notes (notes:read)</strong>") || !strings.Contains(body, "Adding <strong>Handle notes (notes:write)</strong>") {
		t.Fatalf("missing read or write summary, status %d", page.Code)
	}
	form := a.consentForm(id, "approve")
	m.uses["notes:write"] = scopeUse{resource: "note", description: "Edit notes", rank: rankChange}
	answer := a.do("POST", "/consent", form)
	back, err := url.Parse(answer.Header().Get("Location"))
	if err != nil || back.Query().Get("code") == "" {
		t.Fatalf("consent after editing the explanation: %d", answer.Code)
	}
	if status, out, _ := a.token(exchange(back.Query().Get("code"), verifier, c)); status != 200 || out["scope"] != "notes:write" {
		t.Errorf("token status %d, scopes %v", status, out["scope"])
	}
}
