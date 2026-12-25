// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// around is a program the sample of a page is the main of: what the page speaks of in words, and nothing else.
const around = `package main

import (
	"context"
	"encoding/hex"
	"log"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
)

type User struct {
	z0.Schema
	identity.User
}

type Note struct{ z0.Schema }

func (Note) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(1000)} }

var (
	ctx    = context.Background()
	seed   []byte
	schema struct{ All []z0.Interface }
	_      = pgxpool.New
	_      = os.Getenv
	_, _   = hex.DecodeString("")
)

func send(context.Context, mail.Message) error { return nil }
`

// The program that a person copies to install the module, in docs/identity.md and in the README of the module, compiles as it stands.
func TestTheInstallSamplesCompile(t *testing.T) {
	t.Parallel()
	here, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for page, before := range map[string]string{
		"../../docs/identity.md":           "",
		"../../contrib/identity/README.md": "var (\n\tpool *pgxpool.Pool\n\tkek  []byte\n)\n",
	} {
		doc, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		_, rest, _ := strings.Cut(string(doc), "```go\n")
		sample, _, ok := strings.Cut(rest, "```\n")
		if !ok || !strings.Contains(sample, "z0.Run(") {
			t.Fatalf("%s: its first Go block is no install sample:\n%s", page, sample)
		}
		dir := t.TempDir()
		file, overlay := filepath.Join(dir, "main.go"), filepath.Join(dir, "overlay.json")
		program := around + before + "\nfunc main() {\n" + sample + "}\n"
		files, _ := json.Marshal(map[string]any{"Replace": map[string]string{filepath.Join(here, "sample", "main.go"): file}})
		for name, content := range map[string]string{file: program, overlay: string(files)} {
			if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if out, err := exec.Command("go", "build", "-overlay", overlay, "-o", filepath.Join(dir, "app"), "./sample").CombinedOutput(); err != nil { // #nosec G204 -- the paths of the test
			t.Errorf("%s: %v\n%s", page, err, out)
		}
	}
}
