package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, src := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAUseThatGoesUpOrSidewaysIsFound(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{
		"low.go":    "package p\n\ntype T struct{ N int }\n\nfunc F() int { return 1 }\n",
		"high.go":   "package p\n\nfunc G() int { return F() + T{}.N }\n",
		"x_test.go": "package p\n\nfunc init() { G() }\n", // a test file is not read
	})
	cases := map[string]struct {
		table map[string]string
		want  string // a part of the report, or "" for none
	}{
		"a use of a lower layer":           {map[string]string{"low.go": "model", "high.go": "rest"}, ""},
		"a use of the same package":        {map[string]string{"low.go": "rest", "high.go": "rest"}, ""},
		"a use of a higher layer":          {map[string]string{"low.go": "rest", "high.go": "model"}, "high.go (model) uses low.go (rest): F, N, T"},
		"a use of the same layer":          {map[string]string{"low.go": "explorer", "high.go": "rest"}, "high.go (rest) uses low.go (explorer)"},
		"a use that crosses to the facade": {map[string]string{"low.go": "facade", "high.go": "rest"}, "high.go (rest) uses low.go (facade)"},
	}
	for name, c := range cases {
		bad, err := check(dir, c.table)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := strings.Join(bad, "\n")
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	if _, err := check(dir, map[string]string{"low.go": "model"}); err == nil || !strings.Contains(err.Error(), "high.go is not in the table") {
		t.Errorf("a file that is not in the table: %v", err)
	}
	if _, err := check(dir, map[string]string{"low.go": "model", "high.go": "rest", "gone.go": "rest"}); err == nil || !strings.Contains(err.Error(), "gone.go is in the table") {
		t.Errorf("a file in the table that is not there: %v", err)
	}
}

func TestTheTableIsRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.txt")
	for name, c := range map[string]struct {
		text string
		ok   bool
	}{
		"a table":                 {"# c\n\na.go model\nb.go rest\n", true},
		"a package with no layer": {"a.go nowhere\n", false},
		"a file twice":            {"a.go model\na.go rest\n", false},
		"a line of one word":      {"a.go\n", false},
	} {
		if err := os.WriteFile(path, []byte(c.text), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := readTable(path); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAnImportThatGoesUpOrSidewaysIsFound(t *testing.T) {
	mod := "example.com/m"
	pkgs := []listedPkg{
		{ImportPath: mod + "/internal/model", Module: struct{ Path string }{mod}, Imports: []string{"fmt", mod + "/internal/rest"}},
		{ImportPath: mod + "/internal/rest", Module: struct{ Path string }{mod}, Imports: []string{mod + "/internal/model"}, TestImports: []string{mod + "/internal/explorer"}},
		{ImportPath: mod, Module: struct{ Path string }{mod}, Imports: []string{mod + "/internal/rest", mod + "/other"}, XTestImports: []string{mod}},
		// a test file may import the shared suite of the stores from any layer; the package itself may not
		{ImportPath: mod + "/internal/memstore", Module: struct{ Path string }{mod}, Imports: []string{mod + "/internal/storetest"}, XTestImports: []string{mod + "/internal/storetest", mod + "/storetest"}},
		// the public storetest may import internal/storetest and the root; no test of a package below may import the public one
		{ImportPath: mod + "/storetest", Module: struct{ Path string }{mod}, Imports: []string{mod, mod + "/internal/storetest"}},
		// the tests of internal/postgres may import the root (for z0.SQL); those of another package may not
		{ImportPath: mod + "/internal/postgres", Module: struct{ Path string }{mod}, XTestImports: []string{mod}},
		{ImportPath: mod + "/internal/migrate", Module: struct{ Path string }{mod}, XTestImports: []string{mod}},
		{ImportPath: mod + "/internal/engine", Module: struct{ Path string }{mod}, TestImports: []string{mod + "/internal/storetest"}},
	}
	got := strings.Join(checkImports(pkgs), "\n")
	want := "package internal/memstore (layer 2) imports internal/storetest (layer 4)\npackage internal/memstore (layer 2) imports storetest (layer 6)\npackage internal/migrate (layer 2) imports . (layer 5)\npackage internal/model (layer 0) imports internal/rest (layer 3)\npackage internal/rest (layer 3) imports internal/explorer (layer 3)"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}
