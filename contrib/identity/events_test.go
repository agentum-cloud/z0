// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// has is a line of log that holds every part.
func has(log string, parts ...string) bool {
next:
	for line := range strings.SplitSeq(log, "\n") {
		for _, p := range parts {
			if !strings.Contains(line, p) {
				continue next
			}
		}
		return true
	}
	return false
}

// A login that fails or passes, a throttled one, a refused and an issued token and a revocation for reuse each write one record, and no
// record holds a password or a token. Not parallel: it reads the default logger.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestSecurityEventsAreLogged_Spec_ASVS_16_3(t *testing.T) {
	m, pool, _, _, _ := twoClients(t)
	signed(t, m, "bob@example.com", goodPassword, true)
	old := slog.Default()
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	req := httptest.NewRequest("POST", "/auth/login", nil)
	const wrong = "not the password at all"
	m.checkLogin(req, "bob@example.com", wrong)
	bob, hash, st, _ := m.checkLogin(req, "bob@example.com", goodPassword)
	if st != loginOK {
		t.Fatal(st)
	}
	p, err := m.loginPair(appCtx(m), bob, hash, "pwd")
	if err != nil {
		t.Fatal(err)
	}
	refresh := func() int {
		return newAgent(t, m).do("POST", "/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {p.refresh}}).Code
	}
	if c := refresh(); c != 200 {
		t.Fatal(c)
	}
	exec(t, pool, `UPDATE token SET used_at = used_at - interval '1 hour' WHERE used_at IS NOT NULL`)
	if c := refresh(); c != 400 {
		t.Fatal(c)
	}
	for range 30 {
		m.checkLogin(req, "bob@example.com", wrong)
	}
	log := buf.String()
	for _, want := range [][]string{
		{"event=login ", "outcome=refused", "user=" + bob, "address=192.0.2.1", "level=WARN"},
		{"event=login ", "outcome=ok", "user=" + bob, "level=INFO"},
		{"event=login ", "outcome=throttled"},
		{"event=token ", "outcome=ok", "path=/token"},
		{"event=token ", "outcome=refused", "status=400"},
		{"event=refresh_reuse", "family=", "level=WARN"},
	} {
		if !has(log, want...) {
			t.Errorf("no record with %v in:\n%s", want, log)
		}
	}
	for _, secret := range []string{wrong, goodPassword, p.refresh, p.access} {
		if strings.Contains(log, secret) {
			t.Errorf("a secret is logged: %q", secret)
		}
	}
}

// The other records of docs/identity.md "Security events", each from the route that writes it. Not parallel: it reads the default logger.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestEveryOtherSecurityEventIsLogged_Spec_ASVS_16_3(t *testing.T) {
	m, pool, _ := pm(t)
	mailed, box := mailedModule(t, nil)
	signed(t, mailed, "ann@example.com", goodPassword, true)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c, api := newClient(t, pool, nil), rs(t, pool, rsA)
	old := slog.Default()
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	// code_reuse
	a := newAgent(t, m)
	v, chal := pkce()
	code, _ := a.code(c, "ann@example.com", chal, "scope", "notes:read")
	a.token(exchange(code, v, c))
	a.token(exchange(code, v, c))
	// /token, /revoke (a provider's pair is at the root) and /introspect, refused
	for _, path := range []string{"/token", "/revoke"} {
		req := httptest.NewRequest("POST", path, strings.NewReader("grant_type=refresh_token&refresh_token=junk&client_id=nobody&token=junk"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		publicApp(m).ServeHTTP(httptest.NewRecorder(), req)
	}
	if st, _ := askAt(t, m, url.Values{"token": {"junk"}}, basic(api.id, "not the secret")[1]); st != 401 {
		t.Fatal(st)
	}
	// mfa_locked: the failure that reaches the cap
	factorOf(t, m, pool, uid, true)
	exec(t, pool, `UPDATE mfa SET failures = 9`)
	b := newAgent(t, m)
	_, chal = pkce()
	id := reqID(b.do("GET", authz(c, chal), nil))
	w := b.login(id, "ann@example.com", goodPassword)
	ch := regexp.MustCompile(`name="challenge" value="(z0mf_[^"]+)"`).FindStringSubmatch(w.Body.String())
	if ch == nil {
		t.Fatalf("no second step: %d %s", w.Code, w.Body)
	}
	b.do("POST", "/mfa", url.Values{"request": {id}, "csrf": {b.cookies[cookieCSRF]}, "challenge": {ch[1]}, "code": {"000000"}})
	// otp refused, and the throttle of the sixth guess
	otp, sent := askOTP(t, mailed, box, "192.0.2.1:1", "ann@example.com", "reset")
	for range 6 {
		prove(mailed, "192.0.2.9:1", otp, "ann@example.com", "reset", wrongCode(sent), "a brand new password")
	}

	log := buf.String()
	for _, want := range [][]string{
		{"event=code_reuse", "family=", "client_id=" + c.id, "level=WARN"},
		{"event=token ", "outcome=refused", "path=/token"},
		{"event=revoke ", "outcome=refused", "path=/revoke"},
		{"event=introspect ", "outcome=refused", "status=401", "client_id=" + api.id},
		{"event=mfa_locked", "user=" + uid},
		{"event=otp ", "outcome=refused", "purpose=reset"},
		{"event=throttle", "outcome=refused", "kind="},
	} {
		if !has(log, want...) {
			t.Errorf("no record with %v in:\n%s", want, log)
		}
	}
}

// PRIVACY-5 (ASVS V16.1.1): the table of docs/identity.md "Security events" is the inventory of what the module logs. Every event the code
// names (m.event's name, m.logged's, a slog call's "event" attribute) is a row of the table, every outcome m.event is called with as a literal
// is in its row, and every row names an event the code logs.
func TestTheSecurityEventTableIsWhatTheModuleLogs_Spec_ASVS_16_1_1(t *testing.T) {
	t.Parallel()
	lit := func(e ast.Expr) (string, bool) {
		b, ok := e.(*ast.BasicLit)
		if !ok || b.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(b.Value)
		return s, err == nil
	}
	logged := map[string][]string{} // event: the literal outcomes it is logged with
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		tree, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(tree, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "event" && len(call.Args) >= 3 {
				if name, ok := lit(call.Args[1]); ok {
					o, _ := lit(call.Args[2])
					logged[name] = append(logged[name], o) // "" for an outcome of a variable: the event alone is checked
				}
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "logged" && len(call.Args) > 0 {
				if name, ok := lit(call.Args[0]); ok {
					logged[name] = append(logged[name], "")
				}
			}
			for i := 0; i+1 < len(call.Args); i++ { // slog.Warn(msg, "event", "<name>", ...)
				if k, _ := lit(call.Args[i]); k == "event" {
					if name, ok := lit(call.Args[i+1]); ok {
						logged[name] = append(logged[name], "")
					}
				}
			}
			return true
		})
	}
	doc, err := os.ReadFile("../../docs/identity.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := strings.Cut(string(doc), "\n## Security events\n")
	section, _, _ = strings.Cut(section, "\n## ")
	rows := map[string]string{} // event: its row
	for line := range strings.SplitSeq(section, "\n") {
		cells := strings.Split(line, "|")
		if len(cells) < 4 || !strings.HasPrefix(strings.TrimSpace(cells[1]), "`") || strings.TrimSpace(cells[2]) == "When" { // the head names the column `event`
			continue
		}
		for _, name := range regexp.MustCompile("`([a-z_]+)`").FindAllStringSubmatch(cells[1], -1) {
			rows[name[1]] = line
		}
	}
	if len(logged) == 0 || len(rows) == 0 {
		t.Fatalf("nothing read: %d events in the code, %d rows in the table", len(logged), len(rows))
	}
	for name, outs := range logged {
		row, ok := rows[name]
		if !ok {
			t.Errorf("the event %q is logged and is not in the table", name)
			continue
		}
		for _, o := range outs {
			if o != "" && !strings.Contains(row, "`"+o+"`") {
				t.Errorf("the event %q is logged with the outcome %q, which its row does not name: %s", name, o, row)
			}
		}
	}
	for name := range rows {
		if _, ok := logged[name]; !ok {
			t.Errorf("the table names the event %q, which the module never logs", name)
		}
	}
}
