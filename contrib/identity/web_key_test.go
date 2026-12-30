// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

// Stop directly after signing in, before cleanup or the internal key call.
func TestInterruptedWebKeyConfirmationCannotRefresh(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	askTheRows(m)
	actor := signed(t, m, "ann@example.com", goodPassword, true)
	servedWith(m)
	if (APIKey{}).WebKeyReady() || !(APIKey{issuer: m}).WebKeyReady() {
		t.Fatal("issuer readiness")
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/_web_key", nil).WithContext(appCtx(m))
	login, ok := m.keySignIn(w, r, actor, "ann@example.com", goodPassword, "")
	if !ok || login.access == "" || login.refresh != "" || login.expiresIn <= 0 || login.expiresIn > time.Minute {
		t.Fatalf("confirmation status %d", w.Code)
	}
	if countWhere(t, pool, "token", `digest=$1 AND kind='access' AND expires_at<=auth_time+interval '1 minute' AND NOT EXISTS(SELECT 1 FROM token r WHERE r.family=token.family AND r.kind='refresh')`, z0.DigestOf(login.access)) != 1 {
		t.Error("temporary family can outlive the confirmation")
	}
}
