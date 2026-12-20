// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"log/slog"
	"net/http"
)

// event writes the record of a security event (ASVS V16.3): the event, the outcome and the client's address, then attrs (who and how). A
// record never holds a password, a code or a token. An outcome that is not ok is a warning.
func (m *Identity) event(r *http.Request, name, outcome string, attrs ...any) {
	level := slog.LevelWarn
	if outcome == "ok" {
		level = slog.LevelInfo
	}
	slog.Log(r.Context(), level, "identity: security event", append([]any{"event", name, "outcome", outcome, "address", m.addr(r)}, attrs...)...)
}

// outcomes names how a login or a second step ended; a database that could not answer is no outcome of it and is logged as an error.
var outcomes = map[loginStatus]string{loginOK: "ok", loginRefused: "refused", loginThrottled: "throttled", loginLocked: "locked", loginForbidden: "denied"}

func factorName(recovery string) string {
	if recovery != "" {
		return "recovery"
	}
	return "totp"
}

// statusOf keeps the status a handler answered.
type statusOf struct {
	http.ResponseWriter
	status int
}

func (s *statusOf) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// logged runs h of /token, /revoke or /introspect and records a refusal (4xx: client authentication, a grant, PKCE, the throttle) and, at
// /token, an issue. The client is the one the request names, cut short: it is the stranger's text.
func (m *Identity) logged(name string, issues bool, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s := &statusOf{ResponseWriter: w, status: http.StatusOK}
		h(s, r)
		outcome := "ok"
		switch {
		case s.status >= 400 && s.status < 500:
			outcome = "refused"
		case s.status != http.StatusOK || !issues:
			return
		}
		client := r.PostForm.Get("client_id")
		if user, _, ok := r.BasicAuth(); ok {
			client = user
		}
		m.event(r, name, outcome, "path", r.URL.Path, "status", s.status, "client_id", client[:min(len(client), 100)])
	}
}
