// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// notListed are the request headers z0 reads that no cross-origin script is asked to send (so the preflight does not list them), each with
// why. A header the code reads and that is in neither RequestHeaders nor here fails TestEveryRequestHeaderZ0ReadsIsListedOrNamed.
var notListed = map[string]string{
	"Accept":                         "a CORS-safelisted request header: a script may send it with no preflight listing",
	"Accept-Language":                "a CORS-safelisted request header",
	"Access-Control-Request-Method":  "what the preflight asks, never reflected",
	"Access-Control-Allow-Origin":    "a response header: a body refusal reads what the handler already set, and adds * only when none is there",
	"Cookie":                         "never sent by a script of another origin: the preflight answers no credentials",
	"Sec-Fetch-Dest":                 "a forbidden header name: only the browser sets it",
	"Sec-Fetch-Mode":                 "a forbidden header name: only the browser sets it",
	"Sec-Fetch-Site":                 "a forbidden header name: only the browser sets it",
	"Mcp-Param-":                     "the prefix of a tool's header parameters: no tool of z0 declares one, and CORS has no wildcard, so a script of another origin cannot send it",
	"ETag":                           "a response header: the in-process MCP client reads the answers of the API it calls",
	"Location":                       "a response header (the same client)",
	"Cache-Control":                  "a response header (the same client)",
	"WWW-Authenticate":               "a response header (the same client)",
	"Content-Length":                 "set by the browser, never listed",
	"Access-Control-Request-Headers": "what the preflight asks, never reflected",
	"X-Forwarded-For":                "set by a proxy in front, never by a script: /mcp hands it, with RemoteAddr, to the requests it runs in process",
}

// headerRead finds the header names the non-test code of the folders reads: Header.Get, Header.Values and a variable of a header
// (h.Values) with a literal name in the canonical form, and the constants named header*.
var headerRead = regexp.MustCompile(`\.(?:Get|Values|Peek)\("([A-Z][A-Za-z0-9]*(?:-[A-Za-z0-9]+)*)"\)|\bheader[A-Za-z]* += "([A-Z][A-Za-z0-9-]*)"`)

func sourcesOf(t *testing.T, dirs ...string) (all string, names map[string]bool) {
	t.Helper()
	names = map[string]bool{}
	var sb strings.Builder
	for _, d := range dirs {
		files, err := filepath.Glob(filepath.Join(d, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("no sources in %s: %v", d, err)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			sb.Write(b)
			for _, m := range headerRead.FindAllStringSubmatch(string(b), -1) {
				names[http.CanonicalHeaderKey(m[1]+m[2])] = true
			}
			if strings.Contains(string(b), `"Mcp-Param-`) {
				names["Mcp-Param-"] = true
			}
		}
	}
	return sb.String(), names
}

// Every request header the code of core reads is in the one list of the preflight (RequestHeaders) or named here with the reason it is not:
// a header read and not listed is a script of another origin that cannot send it (If-None-Match of the JWKS was one).
func TestEveryRequestHeaderZ0ReadsIsListedOrNamed(t *testing.T) {
	t.Parallel()
	_, found := sourcesOf(t, "../..", ".", "../mcp")
	listed := map[string]bool{}
	for _, n := range strings.Split(RequestHeaders, ", ") {
		listed[http.CanonicalHeaderKey(n)] = true
	}
	named := map[string]bool{}
	for name := range notListed {
		named[http.CanonicalHeaderKey(name)] = true
	}
	for name := range found {
		if !listed[name] && !named[name] {
			t.Errorf("the code reads the request header %s: add it to RequestHeaders, or to notListed with the reason", name)
		}
	}
	for name := range notListed {
		if listed[http.CanonicalHeaderKey(name)] {
			t.Errorf("%s is listed and also named not listed", name)
		}
	}
}

// Every name of the list has a reader: z0's own code, or the MCP SDK it serves /mcp with.
func TestEveryListedRequestHeaderHasAReader(t *testing.T) {
	t.Parallel()
	own, _ := sourcesOf(t, "../..", ".", "../mcp")
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/modelcontextprotocol/go-sdk").Output()
	if err != nil {
		t.Fatalf("the MCP SDK is not found: %v", err)
	}
	sdk, _ := sourcesOf(t, filepath.Join(strings.TrimSpace(string(out)), "mcp"))
	read := strings.ToLower(own + sdk)
	for _, n := range strings.Split(RequestHeaders, ", ") {
		if !strings.Contains(read, `"`+strings.ToLower(n)+`"`) {
			t.Errorf("no code reads the request header %s: take it out of RequestHeaders", n)
		}
	}
}
