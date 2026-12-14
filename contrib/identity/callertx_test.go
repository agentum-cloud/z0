// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// 18.35 L1: a caller whose token row does not exist (the path is not reachable through the app, where Verify refuses a revoked token first) is the
// 401 invalid_token, fn is not called, and the answer is neither done nor refused.
func TestCallerTxOfATokenThatIsGoneIs401AndNeverCallsFn(t *testing.T) {
	t.Parallel()
	m, _, _ := pm(t)
	const none = "6f9619ff-8b86-4011-b42d-00c04fc964ff"
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/x", nil).WithContext(appCtx(m))
	called := false
	done, refused := m.callerTx(w, r, caller{id: none, tokenID: none}, false, "x", z0.AsHandler(m.self), func(z0.Tx, tokenRow) (*factorNo, error) {
		called = true
		return nil, nil
	})
	if called || done || refused || w.Code != 401 || !strings.Contains(w.Body.String(), `"code":"invalid_token"`) {
		t.Errorf("fn called %v, done %v, refused %v, answer %d %s: want 401 invalid_token and nothing run", called, done, refused, w.Code, w.Body)
	}
}
