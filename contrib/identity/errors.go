// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/agentum-cloud/z0"
)

var (
	// ErrEmailTaken is what [Module.CreateUser] returns for an email that a live user already has.
	ErrEmailTaken = errors.New("identity: the email is taken")
	// ErrInvalidEmail is what [Module.CreateUser] returns for an address the module refuses; see [EmailKey].
	ErrInvalidEmail = errors.New("identity: the email is not accepted")
	// errBusy is a hash that found no free slot in a second.
	errBusy = errors.New("identity: too many hashes at once")
	// errContention and errOutcomeUnknown are the two ends of serializable: z0's, as core's own writes end.
	errContention     = z0.ErrContention
	errOutcomeUnknown = z0.ErrOutcomeUnknown
)

// problem answers with application/problem+json, the shape z0 uses: status, title, code, detail. It is a copy of internal/rest's writer: the
// module cannot import an internal package (round table ruling: no public z0.Problem).
func problem(w http.ResponseWriter, status int, code, detail string, retry time.Duration) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	if retry > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int((retry+time.Second-1)/time.Second)))
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"status": status, "title": http.StatusText(status), "code": code, "detail": detail})
}

func invalidCredentials(w http.ResponseWriter) {
	problem(w, http.StatusUnauthorized, "invalid_credentials", "the email or the password is wrong", 0)
}

// busy logs what failed and answers as core answers the same fault of a write: 409 contention when serializable ran out of tries (core
// answers 503 timeout when the first try alone spent the budget; z0 exports no ErrTimeout, so the module cannot tell, and it keeps 409),
// 503 outcome_unknown (no Retry-After: a blind retry may write twice) when the COMMIT was lost, else 503 unavailable.
func busy(w http.ResponseWriter, what string, err error) {
	slog.Error("identity: "+what, "error", err)
	switch {
	case errors.Is(err, errContention):
		problem(w, http.StatusConflict, "contention", "the writes kept clashing; try again", 0)
	case errors.Is(err, errOutcomeUnknown):
		problem(w, http.StatusServiceUnavailable, "outcome_unknown", "the connection was lost while the write was committed, so it may or may not have happened; check before you send the request again", 0)
	default:
		problem(w, http.StatusServiceUnavailable, "unavailable", "try again later", 5*time.Second)
	}
}
