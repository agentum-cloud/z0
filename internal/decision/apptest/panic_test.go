// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"bytes"
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/model"
)

// A panic of the judge (15.7 sec L3) is a 500 problem `internal_error` and one log line that names the type of the panic and never its
// value; the connection is not reset, and the next request is served.
func TestAPanicOfTheJudgeIsA500Problem(t *testing.T) {
	var log bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(was)
	boom := func(string, model.Rule) model.Rule {
		return func(context.Context, model.Reader, model.Request) (model.Decision, error) {
			panic("a secret of the app")
		}
	}
	app, _, err := assembleAround(boom, []z0.Interface{Refund{}, RefundApproval{}}, z0.InMemory(), z0.WithAuth(aud, verify, "https://idp.test"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	api := decisionsAPI{t, ts.URL}
	for range 2 { // the server stays up
		api.by("ann", 500, "GET", "/refunds", "", `"internal_error"`)
	}
	if got := log.String(); !strings.Contains(got, "a request panicked") || !strings.Contains(got, "panic_type=string") || strings.Contains(got, "a secret of the app") {
		t.Errorf("the log of the panic:\n%s", got)
	}
}
