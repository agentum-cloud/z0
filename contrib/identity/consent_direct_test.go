// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import "testing"

// Calvin 2026-12-10 (18.4a F2, option C): the consent is the handler's write for the person, and z0.AsHandlerFor drops the login claims, so the write
// is never the direct row whatever the browser session is: the row that admits it is the one on the handler (the shipped identity-writes-grant), and a
// row on the direct row never does. Only the verifier of a request sets the claims; the questions put to z0.Allowed still carry them (consentSees).
func TestTheConsentIsAdmittedByTheHandlerRowAndNeverByARowOnDirect(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		row  string
		want bool
	}{
		"the shipped row of the handler": {personWritesGrant, true},
		"a row on direct":                {`{"key":"own-browser","when":{"all":[{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]}]},"then":{"effect":"allow"}}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, pool, _ := pm(t)
			signed(t, m, "ann@example.com", goodPassword, true)
			c := newClient(t, pool, nil)
			a := grantBrowser(t, m, tc.row)
			_, chal := pkce()
			code, w := a.code(c, "ann@example.com", chal)
			if got := code != ""; got != tc.want {
				t.Errorf("the consent of the person in their browser under %q: a code is %v, want %v (%d %s)", name, got, tc.want, w.Code, w.Body)
			}
		})
	}
}

// grantBrowser is a browser that goes through an app whose table of oauth_grant is rows and the module's own row, the rows deciding (not the double of pm).
func grantBrowser(t *testing.T, m *Module, rows ...string) *agent {
	t.Helper()
	m.consent = allowedConsent{}
	a := newAgent(t, m)
	a.through = servedWithRows(t, m, "oauth_grant", append(rows, moduleRow)...)
	return a
}
