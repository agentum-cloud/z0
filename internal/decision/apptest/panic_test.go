// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"bytes"
	"context"
	"log/slog"
	"net/http/httptest"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/model"
)

// A panic of the judge (15.7 sec L3) is a 500 problem `internal_error` and one log line that names the type of the panic and never its
// value; the connection is not reset, and the next request is served.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAPanicOfTheJudgeIsA500Problem(t *testing.T) {
	var log bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(was)
	boom := func(string, model.JudgeFunc) model.JudgeFunc {
		return func(context.Context, model.Reader, model.Request) (model.Verdict, error) {
			panic("a secret of the app")
		}
	}
	schemas, auth := []z0.Interface{Refund{}, RefundApproval{}}, z0.WithAuth(aud, verify, "https://idp.test")
	app, _, err := assembleAround(boom, schemas, pgFor(t, schemas, auth), auth)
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

// A panic of the judge inside a decision hook (15.7 delta L1: the hook asks the rule of its own resource) is recovered by the hook: the
// request is refused (fails closed) and the log names the type of the panic, never its value.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAPanicOfTheJudgeInAHookLogsItsTypeOnly(t *testing.T) {
	var log bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(was)
	var hookAsks atomic.Int32
	around := func(resource string, rule model.JudgeFunc) model.JudgeFunc {
		return func(ctx context.Context, rd model.Reader, req model.Request) (model.Verdict, error) {
			if resource == "decision_version" && req.Op == model.OpCreate && strings.Contains(string(debug.Stack()), "engine.callHook") { // the ask of the hook, not the request's
				hookAsks.Add(1)
				panic("a secret of the app")
			}
			return model.Allow(), nil
		}
	}
	schemas, _, err := decisions([]z0.Interface{Refund{}, RefundApproval{}})
	if err != nil {
		t.Fatal(err)
	}
	auth := z0.WithAuth(aud, verify, "https://idp.test")
	app, _, err := assembleAround(around, schemas, pgFor(t, schemas, auth), auth)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	api := decisionsAPI{t, ts.URL}
	d := api.decision("level", "")
	api.by("ann", 422, "POST", "/decision_versions", versionOf(d, levelTable), `"hook_refused"`)
	if hookAsks.Load() == 0 {
		t.Fatal("the hook never asked the rule")
	}
	if got := log.String(); !strings.Contains(got, "the hook panicked") || !strings.Contains(got, "panic_type=string") || strings.Contains(got, "a secret of the app") {
		t.Errorf("the log of the panic:\n%s", got)
	}
}
