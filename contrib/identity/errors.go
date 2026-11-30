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
)

var (
	// ErrEmailTaken is what [Module.CreateUser] returns for an email that a live user already has.
	ErrEmailTaken = errors.New("identity: the email is taken")
	// ErrInvalidEmail is what [Module.CreateUser] returns for an address the module refuses; see [EmailKey].
	ErrInvalidEmail = errors.New("identity: the email is not accepted")
	// errBusy is a hash that found no free slot in a second.
	errBusy = errors.New("identity: too many hashes at once")
	// errContention and errOutcomeUnknown are the two ends of serializable, as model.ErrContention and model.ErrOutcomeUnknown are of the core's write.
	errContention     = errors.New("identity: too many concurrent writes; try again")
	errOutcomeUnknown = errors.New("identity: the outcome of the write is unknown")
)

// problem answers with application/problem+json, the shape z0 uses: status, title, code, detail.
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

// busy answers 503 for a database or pool error, as a problem; the client may retry.
func busy(w http.ResponseWriter, err error) {
	slog.Error("identity: the database could not answer", "error", err)
	problem(w, http.StatusServiceUnavailable, "unavailable", "try again later", 5*time.Second)
}
