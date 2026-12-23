// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/agentum-cloud/z0/internal/generate"
)

const mainTemplate = `package main

import (
	_ "embed"
	"fmt"
	"os"

	"github.com/agentum-cloud/z0"

	SCHEMA_IMPORT
)

//go:generate go tool z0 generate ./z0/schema

// seed is the first permission table of the app. It has one row, creator-reads-and-changes-their-own: a signed-in user creates invoices, and
// reads and changes those they created. No row lets a user reach the invoice of another, and a request no row allows is refused.
// The first start puts it in force, or "go run . init --owner ID", with ID as the one who may change the tables; after that they are changed
// through the API, never by editing the file again (docs/policy.md).
//
//go:embed policy/seed.json
var seed []byte

func main() {
	opts, err := trialLogin(os.Getenv) // no option unless DEV_LOGIN is set: put your own z0.WithAuth here (docs/auth.md)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	z0.Run(schema.All, append(opts, z0.WithSeed(seed))...)
}
`

// devTemplate is the trial login: a sign-in with no secret, so it is off unless its variable is set, starts on loopback only and refuses a
// request that is not direct from this machine.
const devTemplate = `package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"slices"

	"github.com/agentum-cloud/z0"
)

// This file is a TRIAL login, never for a deployment. It asks for no password: whoever names a user of trialUsers is that user. It is off
// unless DEV_LOGIN=1. Before you serve anyone, delete the file and wire a real sign-in in main.go (z0.WithAuth, docs/auth.md).

// trialUsers are the bearer tokens the trial login takes, each a person: ann, the owner that "go run . init --owner ann" declares, and bob,
// another user, who sees none of ann's invoices.
var trialUsers = []string{"ann", "bob"}

const trialAudience = "http://localhost:8080"

func trialVerify(_ context.Context, token string) (z0.Principal, error) {
	if !slices.Contains(trialUsers, token) {
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return z0.Principal{Actor: token, Kind: z0.KindPerson, Audience: []string{trialAudience, trialAudience + "/mcp"}}, nil
}

// trialLogin is the trial login when DEV_LOGIN is 1, and no option when it is not set. It refuses another value, and an address other
// machines reach (Z0_LISTEN; empty is localhost).
func trialLogin(getenv func(string) string) ([]z0.Option, error) {
	switch v := getenv("DEV_LOGIN"); v {
	case "":
		return nil, nil
	case "1":
	default:
		return nil, fmt.Errorf("DEV_LOGIN=%q: the only value is 1", v)
	}
	if listen := getenv("Z0_LISTEN"); listen != "" {
		host, _, err := net.SplitHostPort(listen)
		if err != nil || (host != "localhost" && !net.ParseIP(host).IsLoopback()) {
			return nil, fmt.Errorf("DEV_LOGIN signs in anyone who names a trial user: Z0_LISTEN=%q is not a loopback address; unset DEV_LOGIN or listen on 127.0.0.1", listen)
		}
	}
	return []z0.Option{z0.WithAuth(trialAudience, trialVerify, "https://idp.invalid"), z0.WithMiddleware(thisMachineOnly)}, nil
}

// thisMachineOnly refuses a caller that is not on this machine, and a request that carries a forwarding header: behind a proxy on this machine
// every caller looks local. A proxy or a tunnel that adds none of these headers is not seen, and whoever reaches it signs in as ann: never put
// one in front of the trial login.
func thisMachineOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		forwarded := slices.ContainsFunc([]string{"Forwarded", "X-Forwarded-For", "X-Real-IP"}, func(h string) bool { return len(r.Header.Values(h)) > 0 })
		if err != nil || !net.ParseIP(host).IsLoopback() || forwarded {
			http.Error(w, "the trial login serves only a caller on this machine, direct", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
`

// seedTemplate is the first permission table of the app: JSON holds no comment, so the key of its row says what the row does.
const seedTemplate = `[
  {
    "name": "invoice-creator-only",
    "resource": "invoice",
    "table": {
      "hit": "PRIORITY",
      "outputs": [{"name": "effect", "values": ["deny", "allow"]}],
      "default": {"effect": "deny"},
      "rows": [
        {
          "key": "creator-reads-and-changes-their-own",
          "when": {"field": "created_by", "eq": {"ref": "$actor.id"}},
          "then": {"effect": "allow"}
        }
      ]
    }
  }
]
`

const invoiceTemplate = `// Package schema declares the resources of the application.
package schema

import "github.com/agentum-cloud/z0"

// Invoice is one invoice: a day, an amount and a free note. Who may reach it is a row of a permission table (policy/seed.json), not code.
type Invoice struct {
	z0.Schema
}

// Fields lists the fields of an invoice.
func (Invoice) Fields() []z0.Field {
	return []z0.Field{
		z0.String("number").MaxLen(100).Unique().Filter(),
		z0.Date("issued").Filter().Sort(),
		z0.Decimal("amount", 10, 2).Filter().Sort(),
		z0.Text("note").Optional(),
	}
}
`

// agentsTemplate points an AI agent that works on the app to the guide of the z0 version the app uses.
const agentsTemplate = `# For an AI agent that works on this application

This application is built with z0. Before you change it, read ` + "`AGENTS.md`" + ` of the z0 version in ` + "`go.mod`" + `: the file is in the directory this prints.

    go list -m -f '{{.Dir}}' github.com/agentum-cloud/z0
`

// refusal is an error of the request, not of the machine: exit 2.
type refusal string

func (r refusal) Error() string { return string(r) }

// initApp writes main.go, dev.go (the trial login), AGENTS.md (where an AI agent finds the guide), policy/seed.json (the first permission
// table), z0/schema/invoice.go and z0/migrations/ into dir, then the list of the schema types. The table is put in force by `<app> init --owner ID`. It writes nothing when dir has no go.mod or
// already holds one of them.
func initApp(dir string, stdout io.Writer) error {
	mod, err := generate.ModulePath(filepath.Join(dir, "go.mod"))
	var none generate.NoModule
	if errors.As(err, &none) {
		return refusal(none)
	} else if err != nil {
		return err
	}
	for _, name := range []string{"main.go", "dev.go", "AGENTS.md", "policy", "z0"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			return refusal(fmt.Sprintf("%s already exists in %s: nothing written", name, dir))
		}
	}
	schemaDir := filepath.Join(dir, "z0", "schema")
	migrations := filepath.Join(dir, "z0", "migrations")
	policy := filepath.Join(dir, "policy")
	for _, d := range []string{schemaDir, migrations, policy} {
		if err := os.MkdirAll(d, 0o755); err != nil { // #nosec G301 -- the source tree of a project, readable like any directory git makes
			return err
		}
	}
	files := map[string]string{
		filepath.Join(dir, "main.go"):          strings.Replace(mainTemplate, "SCHEMA_IMPORT", strconv.Quote(mod+"/z0/schema"), 1),
		filepath.Join(dir, "dev.go"):           devTemplate,
		filepath.Join(dir, "AGENTS.md"):        agentsTemplate,
		filepath.Join(policy, "seed.json"):     seedTemplate,
		filepath.Join(schemaDir, "invoice.go"): invoiceTemplate,
		// git keeps no empty directory.
		filepath.Join(migrations, ".gitkeep"): "",
	}
	for p, content := range files {
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil { // #nosec G306 -- project source, readable like any file git checks out
			return err
		}
	}
	if _, err := generate.Generate(schemaDir); err != nil {
		return err
	}
	say(stdout, "z0 init: wrote main.go, dev.go, AGENTS.md, policy/seed.json, z0/schema/invoice.go, z0/schema/"+generate.File+", z0/migrations/")
	say(stdout, "z0 init: policy/seed.json lets a signed-in user create invoices and reach only their own: the first start puts it in force, or `go run . init --owner ann`, and then ann alone may change it; every other resource is closed until a table names it (docs/policy.md)")
	say(stdout, "z0 init: every request is refused until there is a sign-in. For a TRIAL only, on this machine only: `DEV_LOGIN=1 go run .` takes the token ann or bob, with no password (dev.go). Before you serve anyone, delete dev.go and wire z0.WithAuth (docs/auth.md)")
	return nil
}
