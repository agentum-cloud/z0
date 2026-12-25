// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package explorer

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// TestTheExplorerCannotBeMadeToRunWhatTheServerSends: the page puts every value on the
// page as text, runs only its own script, and reaches only its own origin.
func TestTheExplorerCannotBeMadeToRunWhatTheServerSends(t *testing.T) {
	t.Parallel()
	w := httptest.NewRecorder()
	Page(w, httptest.NewRequest("GET", "/_explorer", nil))
	csp := w.Header().Get("Content-Security-Policy")
	page := w.Body.String()
	for kind, re := range inlineBlocks {
		blocks := re.FindAllStringSubmatch(page, -1)
		if len(blocks) != 1 {
			t.Fatalf("%d %s blocks, want one", len(blocks), kind)
		}
		sum := sha256.Sum256([]byte(blocks[0][1]))
		if want := kind + "-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"; !strings.Contains(csp, want) {
			t.Errorf("the hash of the %s block is not %s in %s", kind, want, csp)
		}
	}
	for _, want := range []string{"default-src 'none'", "connect-src 'self'", "base-uri 'none'", "form-action 'none'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP lacks %s: %s", want, csp)
		}
	}
	if strings.Contains(csp, "unsafe") || strings.Contains(csp, "*") {
		t.Errorf("CSP is too open: %s", csp)
	}
	for k, v := range map[string]string{"X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer"} {
		if w.Header().Get(k) != v {
			t.Errorf("%s: %q", k, w.Header().Get(k))
		}
	}
	// no way to turn text into markup or code, whatever a record holds
	for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function", "setTimeout(\"", "javascript:", "srcdoc"} {
		if strings.Contains(page, bad) {
			t.Errorf("the page has %q", bad)
		}
	}
	// it reads documents and holds no resource: nothing of the declaration is in it
	for _, name := range []string{"ticket", "tickets", "order", "orders", "product", "products", "priority", "reporter", "points"} {
		if regexp.MustCompile(`(?i)\b` + name + `\b`).MatchString(page) {
			t.Errorf("the page names %q", name)
		}
	}
	// nothing is loaded from elsewhere
	for _, bad := range []string{"<link", "<img", "<iframe", "<script src", "src=", "http://", "https://", "@import", "url("} {
		if strings.Contains(page, bad) {
			t.Errorf("the page loads or names %q", bad)
		}
	}
}

// TestTheFieldsTableHasTheDescription: the Comment of a field is in the form document, so the table of fields has a column for it;
// the cell is a text node made by el, which is covered by the test above.
func TestTheFieldsTableHasTheDescription(t *testing.T) {
	t.Parallel()
	if !regexp.MustCompile(`"limits", "description"\]`).Match(pageHTML) || !strings.Contains(string(pageHTML), `el("td", {}, f.description || "")`) {
		t.Error("the Fields table has no description column")
	}
}

// TestTheFieldsTableShowsImmutable: the table has an immutable column, and its cell says yes for an immutable field and nothing for another.
func TestTheFieldsTableShowsImmutable(t *testing.T) {
	t.Parallel()
	page := string(pageHTML)
	if !regexp.MustCompile(`"required", "immutable", "default"`).MatchString(page) || !strings.Contains(page, `el("td", {}, f.immutable ? "yes" : "")`) {
		t.Error("the Fields table has no immutable column that says yes for an immutable field and nothing for another")
	}
}

// TestAnImmutableFieldIsReadOnlyInTheUpdateForms: the input of an immutable field is locked in the PUT and PATCH controls, and
// only there (a create sets it). The page is not run here: the test holds the one line and the two methods it names.
func TestAnImmutableFieldIsReadOnlyInTheUpdateForms(t *testing.T) {
	t.Parallel()
	page := string(pageHTML)
	if !strings.Contains(page, `if (f.immutable && READ_ONLY_ON.includes(c.method)) input[`) {
		t.Fatal("the form does not lock an immutable field by the method of the control")
	}
	m := regexp.MustCompile(`const READ_ONLY_ON = \[([^\]]*)\]`).FindStringSubmatch(page)
	if m == nil {
		t.Fatal("the page has no READ_ONLY_ON list")
	}
	for _, method := range []string{"PUT", "PATCH"} {
		t.Run(method, func(t *testing.T) {
			if !strings.Contains(m[1], `"`+method+`"`) {
				t.Errorf("the %s control does not lock an immutable field: %s", method, m[1])
			}
		})
	}
	for _, method := range []string{"POST", "GET", "DELETE"} {
		if strings.Contains(m[1], `"`+method+`"`) {
			t.Errorf("the %s control locks an immutable field: %s", method, m[1])
		}
	}
}

// TestEveryTypeHasAnInputKind: the page draws a field by the name of its type, so a type
// added to model.Types without a row in the page's KINDS would be drawn by a guess.
func TestEveryTypeHasAnInputKind(t *testing.T) {
	t.Parallel()
	m := regexp.MustCompile(`(?s)const KINDS = \{(.*?)\}`).FindSubmatch(pageHTML)
	if m == nil {
		t.Fatal("the page has no KINDS table")
	}
	for _, info := range model.Types {
		if info.Name == "bool" { // inputFor draws it as a select without the table
			continue
		}
		if !regexp.MustCompile(`\b` + info.Name + `:`).Match(m[1]) {
			t.Errorf("the type %q has no input kind in the page", info.Name)
		}
	}
}

// TestTheTokenFieldIsOnlyForAServiceThatNeedsOne: the marker is in the page of WithAuth and in no other, the token field is a password
// input, the token goes in an Authorization header and lives in a variable, and a problem is drawn as text.
func TestTheTokenFieldIsOnlyForAServiceThatNeedsOne(t *testing.T) {
	t.Parallel()
	plain, auth := httptest.NewRecorder(), httptest.NewRecorder()
	Page(plain, httptest.NewRequest("GET", "/_explorer", nil))
	AuthPage(auth, httptest.NewRequest("GET", "/_explorer", nil))
	const marker = `<meta name="z0-auth" content="bearer">`
	if strings.Contains(plain.Body.String(), marker) || !strings.Contains(auth.Body.String(), marker) {
		t.Error("the marker must be in the page of WithAuth only")
	}
	if plain.Body.String() != string(pageHTML) || auth.Body.String() != strings.Replace(string(pageHTML), "<head>\n", "<head>\n"+marker+"\n", 1) {
		t.Error("the two pages differ by more than the marker")
	}
	if plain.Header().Get("Content-Security-Policy") != auth.Header().Get("Content-Security-Policy") {
		t.Error("the marker changed the CSP")
	}
	page := string(pageHTML)
	for _, want := range []string{`id="token" type="password"`, `headers.set("Authorization", "Bearer " + token)`, `u.origin !== location.origin`, `redirect: "error"`, `signal: ctl.signal`, `let token = ""`, `id="signout"`, "tokenInput.focus()"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	for _, bad := range []string{"localStorage", "sessionStorage", "document.cookie", "indexedDB", "location.search", "cookieStore"} {
		if strings.Contains(page, bad) {
			t.Errorf("the page mentions %q: the token must live in memory only", bad)
		}
	}
}

// TestAControlThatNamesItsFieldsDrawsThoseAndStartsThemEmpty: the control of a move carries `fields` (its inputs); the form draws them
// and no field of the record, and does not fill them with the record's values (a move sends what the user typed). The page is not run
// here: the test holds the two lines that say it.
func TestAControlThatNamesItsFieldsDrawsThoseAndStartsThemEmpty(t *testing.T) {
	t.Parallel()
	page := string(pageHTML)
	for _, line := range []string{
		`const fs = c.fields || (!asQuery && c.type ? fields || [] : []);`,
		`const input = inputFor(f, c.fields ? undefined : doc[f.name]);`,
	} {
		if !strings.Contains(page, line) {
			t.Errorf("the page lacks %q", line)
		}
	}
}

// TestAHighImpactControlAsksBeforeItRuns: the page asks only for a control that carries `high_impact: true`
// (the server's flag, read from the control and nowhere else), and asks before anything is sent. The page is not
// run here: the test holds the lines that say it, and that no other member decides it.
func TestAHighImpactControlAsksBeforeItRuns(t *testing.T) {
	t.Parallel()
	page := string(pageHTML)
	ask := `if (c.high_impact === true && !confirm(name + " (" + c.method + " " + c.href + ") is high impact. " + (c.description ? c.description + " " : "") + "Run it?")) return;`
	send := `const r = await send(c.method, href,`
	i, j := strings.Index(page, ask), strings.Index(page, send)
	if i < 0 || j < 0 || i > j {
		t.Fatalf("the confirm must come before the send: confirm at %d, send at %d", i, j)
	}
	if n := strings.Count(page, "confirm("); n != 1 {
		t.Errorf("%d confirm calls, want one (only for a high-impact control)", n)
	}
	if !strings.Contains(page, `if (c.high_impact === true) card.append(`) {
		t.Error("the card does not name a high-impact control")
	}
}
