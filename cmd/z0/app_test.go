// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// actorMain is the generated main.go with one change: a middleware that takes the actor from a test header, as a login would.
const actorMain = `package main

import (
	"net/http"

	"github.com/agentum-cloud/z0"

	"example.com/shop/z0/schema"
)

func main() {
	z0.Run(schema.All, z0.WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if a := r.Header.Get("X-Actor"); a != "" {
				r = r.WithContext(z0.WithActor(r.Context(), a))
			}
			next.ServeHTTP(w, r)
		})
	}))
}
`

// startInited runs z0 init in a new module that uses this checkout of z0, builds the generated app (devNoLogin as given) and starts it
// on the memory store. It returns the base URL and a stop that returns what the app wrote on stderr.
func startInited(t *testing.T, devNoLogin bool) (string, func() string) {
	t.Helper()
	dir, exe := buildInited(t, devNoLogin)
	return startBinary(t, dir, exe)
}

// buildInited is startInited up to the built binary: the directory of the app and the path of its executable.
func buildInited(t *testing.T, devNoLogin bool) (dir, exe string) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go command")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	sum, err := os.ReadFile(filepath.Join(root, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	gomod := fmt.Sprintf("module example.com/shop\n\ngo 1.27\n\nrequire github.com/agentum-cloud/z0 v0.0.0\n\nreplace github.com/agentum-cloud/z0 => %s\n", root)
	for name, content := range map[string]string{"go.mod": gomod, "go.sum": string(sum)} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if code := run([]string{"init", dir}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("init: exit %d", code)
	}
	owned := filepath.Join(dir, "z0", "schema", "owned.go")
	src, err := os.ReadFile(owned)
	if err != nil {
		t.Fatal(err)
	}
	if !devNoLogin {
		src = bytes.Replace(src, []byte("const devNoLogin = true"), []byte("const devNoLogin = false"), 1)
	}
	for p, b := range map[string][]byte{owned: src, filepath.Join(dir, "main.go"): []byte(actorMain)} {
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	goEnv := append(os.Environ(), "GOPROXY=off", "GOFLAGS=")
	for _, args := range [][]string{{"mod", "tidy"}, {"build", "-o", "app", "."}} {
		c := exec.Command("go", args...)
		c.Dir, c.Env = dir, goEnv
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("go %v: %v\n%s", args, err, out)
		}
	}
	return dir, filepath.Join(dir, "app")
}

// startBinary starts exe in dir on the memory store and a free loopback port, and waits until /healthz answers.
func startBinary(t *testing.T, dir, exe string) (string, func() string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	var stderr bytes.Buffer
	app := exec.Command(exe)
	app.Dir, app.Env, app.Stderr = dir, append(os.Environ(), "Z0_STORE=memory", "Z0_LISTEN="+addr), &stderr
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	stop := func() string {
		_ = app.Process.Kill()
		_ = app.Wait()
		return stderr.String()
	}
	t.Cleanup(func() { _ = app.Process.Kill() })
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if resp, err := http.Get("http://" + addr + "/healthz"); err == nil {
			_ = resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the app did not answer: %s", stop())
		}
	}
	return "http://" + addr, stop
}

// call sends one request as actor ("" is no user) and returns the status and the body.
func call(t *testing.T, method, url, body, actor string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if actor != "" {
		req.Header.Set("X-Actor", actor)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

const invoiceBody = `{"number":"A-1","issued":"2026-01-02","amount":"10.00"}`

// TestTheInitedAppAnswersTheFourAnswers builds the app z0 init wrote and asks it: no user is allowed while devNoLogin is true (the
// quickstart works, and the record has no owner), a signed-in user sees only their own records (another user's answers 404 and the list
// is empty), and with devNoLogin false a request with no user is refused. The start warning is on stderr.
func TestTheInitedAppAnswersTheFourAnswers(t *testing.T) {
	url, stop := startInited(t, true)
	if code, body := call(t, "POST", url+"/invoices", `{"number":"Z-0","issued":"2026-01-02","amount":"1.00"}`, ""); code != 201 || strings.Contains(body, `"created_by":"`) {
		t.Fatalf("no user creates: %d %s", code, body)
	}
	if code, body := call(t, "GET", url+"/invoices", "", ""); code != 200 || !strings.Contains(body, "Z-0") {
		t.Fatalf("no user lists: %d %s", code, body)
	}
	code, body := call(t, "POST", url+"/invoices", invoiceBody, "alice")
	var made struct{ ID string }
	if err := json.Unmarshal([]byte(body), &made); code != 201 || err != nil || made.ID == "" {
		t.Fatalf("alice creates: %d %s", code, body)
	}
	if code, body := call(t, "GET", url+"/invoices/"+made.ID, "", "bob"); code != 404 {
		t.Errorf("bob reads alice's invoice: %d %s", code, body)
	}
	if code, body := call(t, "GET", url+"/invoices", "", "bob"); code != 200 || strings.Contains(body, "A-1") || strings.Contains(body, "Z-0") {
		t.Errorf("bob lists: %d %s", code, body)
	}
	if code, body := call(t, "GET", url+"/invoices/"+made.ID, "", "alice"); code != 200 || !strings.Contains(body, "A-1") {
		t.Errorf("alice reads her invoice: %d %s", code, body)
	}
	if code, body := call(t, "GET", url+"/invoices", "", "alice"); code != 200 || strings.Contains(body, "Z-0") {
		t.Errorf("alice sees an invoice nobody owns: %d %s", code, body)
	}
	get, err := http.Get(url + "/invoices/" + made.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = get.Body.Close()
	patch, err := http.NewRequest("PATCH", url+"/invoices/"+made.ID, strings.NewReader(`{"amount":"2.00"}`))
	if err != nil {
		t.Fatal(err)
	}
	patch.Header.Set("Content-Type", "application/json")
	patch.Header.Set("If-Match", get.Header.Get("ETag"))
	resp, err := http.DefaultClient.Do(patch)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("no user patches alice's invoice: %d", resp.StatusCode)
	}
	if code, body := call(t, "GET", url+"/invoices/"+made.ID, "", "alice"); code != 200 {
		t.Errorf("the owner is created_by: a patch with no user must not take the invoice from her: %d %s", code, body)
	}
	if errs := stop(); !strings.Contains(errs, "z0: warning: invoices let a request with no user in (rule of invoice:") {
		t.Errorf("no warning at start: %q", errs)
	}

	url, stop = startInited(t, false)
	defer stop()
	if code, body := call(t, "GET", url+"/invoices", "", ""); code != 403 {
		t.Errorf("devNoLogin false, no user: %d %s", code, body)
	}
	if code, _ := call(t, "POST", url+"/invoices", invoiceBody, "alice"); code != 201 {
		t.Errorf("devNoLogin false, alice creates: %d", code)
	}
}

// TestTheRuleOfInitNeverAllowsAVisitorByDevNoLogin: the no-user branch lets a request through while devNoLogin is true, but never a
// visitor (a request whose Public() reads were opened by WithAnonymous), so the line that says so stays in the rule.
func TestTheRuleOfInitNeverAllowsAVisitorByDevNoLogin(t *testing.T) {
	if !strings.Contains(ownedTemplate, "if devNoLogin && !req.Anonymous && req.Kind != z0.KindSystem {") {
		t.Fatal("the rule of init lets a visitor through while devNoLogin is true")
	}
}

// TestTheOrdersExampleKeepsTheRuleOfInit: the example a reader copies has the same owner rule as the one z0 init writes.
func TestTheOrdersExampleKeepsTheRuleOfInit(t *testing.T) {
	got, err := os.ReadFile("../../examples/orders/z0/schema/owned.go")
	if err != nil || string(got) != ownedTemplate {
		t.Fatalf("examples/orders/z0/schema/owned.go differs from what z0 init writes (%v)", err)
	}
}

// TestTheOrdersAppStarts: every resource of the example embeds the owner rule, so the built example is not refused for having none.
func TestTheOrdersAppStarts(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "orders")
	c := exec.Command("go", "build", "-o", exe, "./examples/orders")
	c.Dir = root
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	url, stop := startBinary(t, root, exe)
	if code, body := call(t, "GET", url+"/orders", "", ""); code != 200 {
		t.Errorf("list: %d %s", code, body)
	}
	if errs := stop(); strings.Contains(errs, "no resource has a Policy") || strings.Contains(errs, "z0: closed") {
		t.Errorf("refused or a resource is closed: %s", errs)
	}
}

// The app z0 init wrote, with devNoLogin true, refuses to listen outside loopback (exit 2, the fix first) and binds nothing.
func TestTheInitedAppWithDevNoLoginRefusesToListenOutsideLoopback(t *testing.T) {
	dir, exe := buildInited(t, true)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := fmt.Sprint(ln.Addr().(*net.TCPAddr).Port)
	_ = ln.Close()
	var stderr bytes.Buffer
	app := exec.Command(exe)
	app.Dir, app.Env, app.Stderr = dir, append(os.Environ(), "Z0_STORE=memory", "Z0_LISTEN=0.0.0.0:"+port), &stderr
	err = app.Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 2 {
		t.Fatalf("want exit 2, got %v: %s", err, stderr.String())
	}
	if !strings.Contains(stderr.String(), "z0: invoices let a request with no user in (rule of invoice: ") || !strings.Contains(stderr.String(), "  fix: add a login") {
		t.Errorf("the refusal: %q", stderr.String())
	}
	if l, err := net.Listen("tcp", "0.0.0.0:"+port); err != nil {
		t.Errorf("the port was bound: %v", err)
	} else {
		_ = l.Close()
	}
}
