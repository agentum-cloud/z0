// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/settings"
)

var probe = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(w, maxPage.Get(r.Context())) })

const aud = "https://api.test"

// ungovernedOptions is the module's options and a source of rules that allows every request, with no policy engine: nothing judges a
// confirm or a reject, so the Hook refuses them.
func ungovernedOptions() []z0.Option {
	allow := func(context.Context, z0.Reader, z0.Request) (z0.Decision, error) { return z0.Allow(), nil }
	return append(settings.Options(), z0.WithRules(func(string) z0.Rule { return allow }))
}

// testOptions is ungovernedOptions with a stand-in for the engine that judges the moves (it says the resource is governed and adds no key to
// the high-impact ones): the tests here are of the module's Hook (the bounds, the proposals, the redaction, the live read); who may do what
// is a policy's rows and is tested with contrib/policy.
func testOptions() []z0.Option {
	judges := func(context.Context, z0.Reader, string, string) (bool, bool, error) { return false, true, nil }
	return append(ungovernedOptions(), z0.WithHighImpact(judges))
}

var maxPage = &z0.Setting[int]{Key: "shop.api.max_page", Default: 50, Min: 1, Max: 100, Live: true}

func start(t *testing.T) (call func(method, path, body string) (int, string), get func() int) {
	t.Helper()
	app, err := z0.New([]z0.Interface{settings.Setting{}},
		append(testOptions(), z0.WithSettings(maxPage), z0.InMemory(), z0.WithAuth(aud, verifyAll, "https://idp.test"), z0.WithPublic(probe, "/probe"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	do := func(method, path, body, match string) (*httptest.ResponseRecorder, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = "localhost"
		r.Header.Set("Authorization", "Bearer admin")
		r.Header.Set("Content-Type", "application/json")
		if match != "" {
			r.Header.Set("If-Match", match)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		b, _ := io.ReadAll(w.Body)
		return w, string(b)
	}
	call = func(method, path, body string) (int, string) {
		match := ""
		if method != "POST" && method != "GET" { // a write to a record needs the ETag of the record
			match = func() string { w, _ := do("GET", path, "", ""); return w.Header().Get("ETag") }()
		}
		w, b := do(method, path, body, match)
		return w.Code, b
	}
	return call, func() int { // Get needs a context the app made: a public handler's is one
		_, body := call("GET", "/probe", "")
		n, _ := strconv.Atoi(body)
		return n
	}
}

func TestSetGetResetAndRefusals(t *testing.T) {
	call, get := start(t)
	if get() != 50 {
		t.Fatalf("default: %d", get())
	}
	code, body := call("POST", "/settings", `{"key":"shop.api.max_page","value":"7"}`)
	if code != 201 {
		t.Fatalf("set: %d %s", code, body)
	}
	var rec struct {
		ID, Status string
	}
	_ = json.Unmarshal([]byte(body), &rec)
	if rec.Status != "active" {
		t.Errorf("status %q", rec.Status)
	}
	waitFor(t, 7, get)
	for name, b := range map[string]string{
		"bounds":  `{"key":"shop.api.max_page","value":"1000"}`,
		"unknown": `{"key":"no.such.key","value":"7"}`,
		"tier":    `{"key":"z0.http.listen","value":"\"x\""}`,
	} {
		if code, body := call("POST", "/settings", b); code != 422 || name == "tier" && !strings.Contains(body, "read_only") {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if code, body := call("PUT", "/settings/"+rec.ID, `{"key":"shop.api.max_page","value":"1000"}`); code != 422 {
		t.Errorf("out of bounds: %d %s", code, body)
	}
	if code, body := call("DELETE", "/settings/"+rec.ID, ``); code != 204 {
		t.Fatalf("reset: %d %s", code, body)
	}
	waitFor(t, 50, get)
}

func waitFor(t *testing.T, want int, get func() int) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if get() == want {
			return
		}
	}
	t.Fatalf("Get is %d, want %d within 3 s", get(), want)
}
