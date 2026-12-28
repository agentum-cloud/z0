// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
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
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
	"github.com/agentum-cloud/z0/pgtest"
)

var probe = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(w, maxPage.Get(r.Context())) })

const aud = "https://api.test"

// allowSetting is the table of the resource setting that admits every request: nothing else judges a write.
const allowSetting = `[{"name":"allow-setting","resource":"setting","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],
"default":{"effect":"deny"},"rows":[{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}]}}]`

// ungovernedOptions is the module's options and a table of setting that allows every request.
func ungovernedOptions() []z0.Option {
	return append([]z0.Option{settings.Plugin()}, platformtest.Fixture([]byte(allowSetting)))
}

// testOptions is the module's options and a table that allows every request: the tests here are of the module's Hook (the bounds,
// the redaction, the live read); who may do what is a policy's rows and is tested with contrib/policy.
func testOptions() []z0.Option { return ungovernedOptions() }

var maxPage = &z0.Setting[int]{Key: "shop.api.max_page", Default: 50, Min: 1, Max: 100, Live: true}

func start(t *testing.T, db pg) (call func(method, path, body string) (int, string), get func() int) {
	t.Helper()
	app, err := z0.New([]z0.Interface{},
		append(testOptions(), db.opt(t), kek, withSettings(maxPage), z0.WithAuth(aud, verifyAll, "https://idp.test"), withPublic(probe, "/probe"))...)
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
	t.Parallel()
	call, get := start(t, newPG(t))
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
		"core":    `{"key":"z0.http.listen","value":"\"x\""}`, // no release declares it: an unknown key, as any other
	} {
		if code, body := call("POST", "/settings", b); code != 422 {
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
	for end := time.Now().Add(pgtest.Patience); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if get() == want {
			return
		}
	}
	t.Fatalf("Get is %d, want %d within 3 s", get(), want)
}
