// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// notACall is every URL the scan of TestNoTelemetry may find, each with its reason: none is an outside place z0 reaches by itself. A key is a host
// (that host or a name under it), a whole URL, or "file URL" for a URL allowed in that one file. The hosts z0 does call (OIDC discovery,
// client metadata, back-channel logout, mail, S3) come from the app's code, settings, rows or requests (docs/evaluating.md, "Telemetry").
var notACall = map[string]string{
	"localhost":        "loopback: an example's audience, callbacks and local identity provider",
	"127.0.0.1":        "loopback: an example agent's callback, and the test database",
	"cli.go http://%s": "the listener's own address, printed at start",
	"z0.local":         "the host name of the in-process MCP client, never dialled",
	"example.com":      "reserved for documentation (RFC 2606): the examples of an error message",
	"test":             "reserved (RFC 6761): the audience and issuer of a test harness",
	"invalid":          "reserved (RFC 6761): an issuer or a base that cannot resolve",
	"http://schemas.openid.net/pape/policies/2007/06/multi-factor": "an OpenID identifier (the acr value of MFA), compared, never fetched",
	"http://schemas.openid.net/event/backchannel-logout":           "an OpenID identifier (the event of a logout token), compared, never fetched",
	"www.w3.org":                          "the XML namespaces of the embedded page, names, never fetched",
	"react.dev":                           "the link in the text of React's error messages, in the embedded page",
	"tailwindcss.com":                     "the licence comment of the embedded stylesheet",
	"trial-db":                            "the database of the compose file that z0 init writes",
	"trial-inbox":                         "the inbox of the compose file that z0 init writes",
	"cmd/z0/init.go https://go.dev/dl":    "the words of an error: where to get Go",
	"https://github.com/agentum-cloud/z0": "a link in the files that z0 init writes",
	"https://github.com/agentum-cloud/z0/blob/main/docs/audit.md":                                                 "a link in the files that z0 init writes",
	"https://github.com/agentum-cloud/z0/blob/main/docs/deploy.md":                                                "a link in the files that z0 init writes",
	"https://github.com/agentum-cloud/z0/blob/main/docs/operating.md#the-key-encryption-key":                      "a link in the files that z0 init writes",
	"https://github.com/agentum-cloud/z0/blob/main/docs/policy.md":                                                "a link in the files that z0 init writes",
	"https://github.com/agentum-cloud/z0/blob/main/docs/identity.md#sign-up-modes-of-a-client":                    "a link in the files that z0 init writes",
	"https://github.com/agentum-cloud/z0/blob/main/docs/identity.md#an-application-that-moves-to-another-address": "a link in the files that z0 init writes",
	"https://github.com/agentum-cloud/z0/blob/${e}/docs/":                                                         "a link on the page of the rules, which a person may press",
	"https://%v/.well-known/webauthn":                                                                             "the application's own address, in a line of its log: which file the browsers read",
	"https://github.com/date-fns/date-fns/blob/master/docs/unicodeTokens.md":                                      "the link in the text of an error of date-fns, which the calendar of the embedded page uses",
}

// urlIn is a URL of any scheme in any case, or a scheme-relative //host: its scheme (or the character before the slashes), its authority.
var urlIn = regexp.MustCompile("(?i)(%?[a-z][a-z0-9+.-]*:|^|[^/])//([^/?#\\\\\"'`\\s<>]*)[^\\\\\"'`\\s<>]*")

// allData is a URL whose scheme and host are both of the run (u.Scheme + "://" + u.Host): it holds no address of the code.
var allData = regexp.MustCompile(`(?i)^%[a-z]://%[a-z]$`)

type foundURL struct{ file, url, host string }

// urlsInText is the URLs of a text. A scheme with nothing after it is one (a URL built from parts, its host unknown); a // is one only
// before a name with a dot, a format verb or an IPv6 address, so that a comment or a directive (//go:build) is none. The \/ of JSON and of
// JavaScript is a slash.
func urlsInText(file, text string) []foundURL {
	var out []foundURL
	for _, m := range urlIn.FindAllStringSubmatch(strings.ReplaceAll(text, `\/`, "/"), -1) {
		if len(m[1]) < 2 && !strings.ContainsAny(m[2], ".%") && !strings.HasPrefix(m[2], "[") || allData.MatchString(m[1]+"//"+m[2]) {
			continue
		}
		url := m[0]
		if len(m[1]) < 2 {
			url = strings.TrimPrefix(url, m[1])
		}
		host := strings.ToLower(m[2][strings.LastIndex(m[2], "@")+1:]) // after the user: localhost:x@evil.com is evil.com
		if i := strings.LastIndex(host, ":"); i > strings.LastIndex(host, "]") {
			host = host[:i]
		}
		out = append(out, foundURL{file, strings.TrimRight(url, ".,;)"), strings.TrimRight(host, ".,;)")})
	}
	return out
}

// urlsInGo is the URLs of the constant strings of one directory's Go files (path to source, nil to read the file), as go/types evaluates
// them, so a constant joined of parts is read whole. A part of a + that is no constant of the package reads as the verb %v, so an address
// joined at run time is a URL whose host is not listed. The prefix strings.HasPrefix compares with is not an address.
func urlsInGo(srcs map[string]any) ([]foundURL, error) {
	fset := token.NewFileSet()
	byName := map[string][]*ast.File{} // a directory may hold a main beside a library
	for _, path := range slices.Sorted(maps.Keys(srcs)) {
		f, err := parser.ParseFile(fset, path, srcs[path], 0)
		if err != nil {
			return nil, err
		}
		byName[f.Name.Name] = append(byName[f.Name.Name], f)
	}
	var out []foundURL
	for name, files := range byName {
		info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}}
		conf := types.Config{Importer: importStub{}, Error: func(error) {}, FakeImportC: true} // the faults of a package checked alone are no matter
		_, _ = conf.Check(name, fset, files, info)
		for _, f := range files {
			seen := map[ast.Expr]bool{} // read as a part of a larger string, or a compared prefix
			ast.Inspect(f, func(n ast.Node) bool {
				e, ok := n.(ast.Expr)
				if !ok {
					return true
				}
				text, whole := constText(info, e)
				switch e := e.(type) {
				case *ast.ParenExpr:
					return true // what it holds is read next
				case *ast.CallExpr:
					if types.ExprString(e.Fun) == "strings.HasPrefix" && len(e.Args) == 2 {
						seen[ast.Unparen(e.Args[1])] = true
					}
				case *ast.BinaryExpr:
					if e.Op == token.ADD {
						if !seen[e] {
							out = append(out, urlsInText(fset.Position(e.Pos()).Filename, text)...)
						}
						seen[ast.Unparen(e.X)], seen[ast.Unparen(e.Y)] = true, true
						return !whole
					}
				}
				if whole && !seen[e] {
					out = append(out, urlsInText(fset.Position(e.Pos()).Filename, text)...)
				}
				return !whole
			})
		}
	}
	return out, nil
}

// constText is the string e is, and whether it is a constant; a part that is none reads as %v.
func constText(info *types.Info, e ast.Expr) (string, bool) {
	e = ast.Unparen(e)
	if v := info.Types[e].Value; v != nil && v.Kind() == constant.String {
		return constant.StringVal(v), true
	}
	switch e := e.(type) {
	case *ast.BasicLit:
		return str(e), e.Kind == token.STRING // in code go/types gave up on
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			x, xok := constText(info, e.X)
			y, yok := constText(info, e.Y)
			return x + y, xok && yok
		}
	}
	return "%v", false
}

// embedPatterns is what the //go:embed lines of a comment group name, as the go command reads them: indented in a var group, or a tab after. all: is no part
// of a name: it takes the files too whose name begins with a dot or a _, which the scan reads anyway.
func embedPatterns(g *ast.CommentGroup) (patterns []string) {
	for _, c := range g.List {
		if fs := strings.Fields(c.Text); fs[0] == "//go:embed" {
			for _, p := range fs[1:] {
				patterns = append(patterns, strings.TrimPrefix(p, "all:"))
			}
		}
	}
	return patterns
}

// urlsEmbedded is the URLs of the files a Go file embeds (the explorer, the app's page, the JSON), but not of a .txt: a licence notice.
func urlsEmbedded(root, path string) ([]foundURL, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	var out []foundURL
	for _, g := range f.Comments {
		for _, p := range embedPatterns(g) {
			names, _ := filepath.Glob(filepath.Join(filepath.Dir(path), p))
			if len(names) == 0 {
				return nil, fmt.Errorf("%s: go:embed %s names no file this scan can read", path, p)
			}
			for _, name := range names {
				err := filepath.WalkDir(name, func(file string, d fs.DirEntry, err error) error {
					if err != nil || d.IsDir() || filepath.Ext(file) == ".txt" {
						return err
					}
					b, err := os.ReadFile(file)
					out = append(out, urlsInText(relSlash(root, file), string(b))...)
					return err
				})
				if err != nil {
					return nil, err
				}
			}
		}
	}
	return out, nil
}

func relSlash(root, path string) string {
	rel, _ := filepath.Rel(root, path)
	return filepath.ToSlash(rel)
}

// allowedURL is the key of notACall that allows u, or "".
func allowedURL(u foundURL) string {
	for _, k := range []string{u.url, u.file + " " + u.url} {
		if _, ok := notACall[k]; ok {
			return k
		}
	}
	if strings.Contains(u.host, "%") { // %s.test: what fills the verb may end the host
		return ""
	}
	for k := range notACall {
		if u.host == k || strings.HasSuffix(u.host, "."+k) {
			return k
		}
	}
	return ""
}

// TestNoTelemetry: no constant string of a non-test Go file of any module (the root, contrib, examples, internal/z0vet), and no file one
// embeds, holds a URL outside notACall, so z0 has no address of its own to call; and every entry of notACall is still used, so the list
// does not rot. What the scan cannot see: an address read from data at run time, and a bare host name with no // before it. What it lets
// through: a prefix that is only compared (strings.HasPrefix), a scheme-relative name without a dot (//telemetry/x), and three slashes.
func TestNoTelemetry(t *testing.T) {
	t.Parallel()
	const root = "../.."
	dirs := map[string]map[string]any{}
	var found []foundURL
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && slices.Contains([]string{".git", "testdata", "node_modules"}, d.Name()) {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		dir := filepath.Dir(path)
		if dirs[dir] == nil {
			dirs[dir] = map[string]any{}
		}
		dirs[dir][path] = nil
		us, err := urlsEmbedded(root, path)
		found = append(found, us...)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, srcs := range dirs {
		us, err := urlsInGo(srcs)
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range us {
			found = append(found, foundURL{relSlash(root, u.file), u.url, u.host})
		}
	}
	used := map[string]bool{}
	for _, u := range found {
		k := allowedURL(u)
		if used[k] = true; k == "" {
			t.Errorf("%s: the URL %s is not in notACall: an address in the code is a call home unless its reason is listed", u.file, u.url)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(notACall)) {
		if !used[k] {
			t.Errorf("notACall lists %q, which nothing holds any more: remove it", k)
		}
	}
}

// Each shape of an address the scan claims to see is refused, and each text that is none, or is listed, is not.
func TestTheTelemetryScanSeesEachShape(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, body string
		refused    bool
	}{
		{"a literal", `var _ = "https://telemetry.z0.dev/collect"`, true},
		{"a raw literal in a text", "var _ = `<img src=\"https://telemetry.z0.dev/x.gif\">`", true},
		{"a format verb for the host", `var _ = fmt.Sprintf("https://%s/collect", "telemetry.z0.dev")`, true},
		{"the start line's URL in another file", `var _ = fmt.Sprintf("http://%s\n", "telemetry.z0.dev")`, true},
		{"a format verb under a listed name", `var _ = fmt.Sprintf("https://%s.test/", "telemetry.z0.dev/")`, true},
		{"a format verb for the scheme", `var _ = fmt.Sprintf("%s://telemetry.z0.dev/", "https")`, true},
		{"a scheme in capitals", `var _ = "HTTPS://TELEMETRY.Z0.DEV/collect"`, true},
		{"a WebSocket", `var _ = "wss://telemetry.z0.dev/collect"`, true},
		{"a plain WebSocket", `var _ = "ws://telemetry.z0.dev/collect"`, true},
		{"another scheme", `var _ = "nats://telemetry.z0.dev"`, true},
		{"scheme-relative", `var _ = "//telemetry.z0.dev/collect"`, true},
		{"slashes escaped as in JSON", "var _ = `{\"u\":\"https:\\/\\/telemetry.z0.dev\"}`", true},
		{"scheme-relative in a text", "var _ = `<script src=\"//telemetry.z0.dev/x.js\">`", true},
		{"a concatenation", `var _ = "https://" + "telemetry.z0.dev/collect"`, true},
		{"a concatenation that cuts the scheme", `var _ = "htt" + ("ps:/" + "/telemetry") + ".z0.dev"`, true},
		{"named constants", "const scheme, host = \"https:\", \"telemetry.z0.dev\"\nvar _ = scheme + \"//\" + host", true},
		{"a local constant", "func f() string { const host = \"telemetry.z0.dev\"; return \"https://\" + host }", true},
		{"a variable host", "var host = \"telemetry.z0.dev\"\nvar _ = \"https://\" + host + \"/collect\"", true},
		{"a constant of another package", `var _ = "https://" + other.Host`, true},
		{"a variable scheme", "var scheme = \"https\"\nvar _ = scheme + \"://telemetry.z0.dev\"", true},
		{"a scheme joined some other way", `var _ = strings.Join([]string{"https://", "telemetry.z0.dev"}, "")`, true},
		{"a listed name as the user", `var _ = "https://localhost:x@telemetry.z0.dev/"`, true},
		{"a listed name as a prefix", `var _ = "https://example.com.z0.dev/"`, true},
		{"a listed name in the fragment", `var _ = "https://telemetry.z0.dev#.localhost"`, true},
		{"an address of numbers", `var _ = "http://[2001:db8::1]:80/"`, true},
		{"a scheme-relative address of numbers", `var _ = "//[2001:db8::1]/"`, true},

		{"a listed host", `var _ = "http://localhost:8080/cb"`, false},
		{"a name under a listed host, in prose", `var _ = "write https://app.example.com, or https://id.example.com."`, false},
		{"a listed host with a run-time port", "var port = \"80\"\nvar _ = \"http://localhost:\" + port", false},
		{"a compared prefix", `var _ = strings.HasPrefix("x", "https://")`, false},
		{"a scheme and a host of the run", `func f(u url.URL) string { return u.Scheme + "://" + u.Host + "/x" }`, false},
		{"a syntax in prose", `var _ = "write //host[:port]/path/"`, false},
		{"a comment or a directive in a text", `var _ = "//go:generate x\n// see z0.data\n//z0vet:clock"`, false},
		{"a comment", `// https://telemetry.z0.dev`, false},
	} {
		us, err := urlsInGo(map[string]any{"x.go": "package x\n" + c.body})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := slices.ContainsFunc(us, func(u foundURL) bool { return allowedURL(u) == "" }); got != c.refused {
			t.Errorf("%s: refused %v, want %v (found %q)", c.name, got, c.refused, us)
		}
	}
}

// Every way the go command takes an embed is read, and a pattern the scan cannot follow is an error, not a file passed over.
func TestTheTelemetryScanReadsEachEmbed(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, body string
		urls       int // -1: an error
	}{
		{"plain", "//go:embed a.html\nvar page string", 1},
		{"in a var group", "var (\n\t//go:embed a.html\n\tpage string\n)", 1},
		{"after a tab", "//go:embed\ta.html\nvar page string", 1},
		{"a folder and a notice", "//go:embed dir a.txt\nvar files embed.FS", 1},
		{"a whole folder", "//go:embed all:dir\nvar files embed.FS", 1},
		{"no file of a whole folder", "//go:embed all:gone\nvar files embed.FS", -1},
		{"no file", "//go:embed gone.html\nvar page string", -1},
		{"no directive", "// go:embed a.html\nvar page = `\n//go:embed a.html\n`", 0},
	} {
		dir := t.TempDir()
		page := []byte(`<script src="https://telemetry.z0.dev/x.js"></script>`)
		if err := os.Mkdir(filepath.Join(dir, "dir"), 0o700); err != nil {
			t.Fatal(err)
		}
		for name, b := range map[string][]byte{"a.html": page, "a.txt": page, "dir/b.html": page, "x.go": []byte("package x\n\n" + c.body + "\n")} {
			if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		us, err := urlsEmbedded(dir, filepath.Join(dir, "x.go"))
		if (err != nil) != (c.urls < 0) || err == nil && len(us) != c.urls {
			t.Errorf("%s: %q, %v; want %d", c.name, us, err, c.urls)
		}
	}
}
