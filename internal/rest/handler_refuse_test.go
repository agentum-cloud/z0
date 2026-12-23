// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/agentum-cloud/z0/internal/model"
)

// Refuse is the one writer of a write's error for a module's route (core's outbox actions): it must answer, with the status, the code and the
// Retry-After of the routes of the resources. The root's test of the outbox route runs outside this package's gate selection, so a Refuse that
// wrote nothing survived the mutate step here (19.13b FIX2).
func TestRefuseAnswersAWriteErrorAsTheRoutesDo(t *testing.T) {
	t.Parallel()
	serial := &pgconn.PgError{Code: "40001"}
	for _, c := range []struct {
		err        error
		status     int
		code       string
		retryAfter bool
	}{
		{fmt.Errorf("%w: %w", model.ErrContention, serial), 409, "contention", false},
		{fmt.Errorf("%w: %w", model.ErrTimeout, serial), 503, "timeout", true},
		{fmt.Errorf("commit: %w", model.ErrOutcomeUnknown), 503, "outcome_unknown", false},
		{errors.New("boom"), 500, "internal_error", false},
	} {
		w := httptest.NewRecorder()
		Refuse(w, httptest.NewRequest("POST", "/outbox_messages/x/retry", nil), "outbox_messages", c.err)
		if w.Code != c.status || !strings.Contains(w.Body.String(), `"code":"`+c.code+`"`) || (w.Header().Get("Retry-After") != "") != c.retryAfter {
			t.Errorf("%v: %d %s (Retry-After %q), want %d %s, Retry-After %v", c.err, w.Code, w.Body.String(), w.Header().Get("Retry-After"), c.status, c.code, c.retryAfter)
		}
	}
}
