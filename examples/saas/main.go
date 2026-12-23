// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command saas is a multi-org SaaS on z0: people sign up (contrib/identity), make an org and become its admin, invite others by address,
// and an org is an Immutable edge on every record, so an org sees its own and nothing else. There is no tenancy in core: who may do what
// is seed.json, put in force at the first start. The plan and the isolation matrix are in the hub's docs/trial-flow/saas-orgs-plan.md.
package main

import (
	"context"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/audit"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/examples/saas/z0/schema"
)

//go:generate go run github.com/agentum-cloud/z0/cmd/z0 generate ./z0/schema

// seed is who may do what, as permission tables (seed.json).
//
//go:embed seed.json
var seed []byte

// schemas are the resources of the app, identity's beside them (audit's come with its plugin).
func schemas() []z0.Interface {
	return append(schema.All, identity.APIKey{}, identity.Invitation{}, identity.SigningKey{}, identity.OAuthClient{}, identity.OAuthGrant{}, identity.Session{}, identity.LoginIdentity{}, identity.ClientMetadata{})
}

func main() {
	resource := os.Getenv("Z0_RESOURCE") // the address clients use: the audience of the tokens
	if resource == "" {
		resource = "http://localhost:8080"
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL")) // it connects at its first use: migrate and ddl never use it
	if err != nil {
		log.Fatal(err)
	}
	id, err := identity.New(ctx, pool, identity.Config{Prefix: "/auth", Resource: resource, SignupOpen: true})
	if err != nil {
		log.Fatal(err)
	}
	defer id.Close()
	_, mailPlugin := mail.New(sender)
	// the module's plugin brings its Private tables and its SQL file: migrate diff and ddl write both after the tables
	opts := []z0.Option{id.Plugin(), audit.Plugin(), mailPlugin, z0.WithSeed(seed), inviteMail(mailInvite)}
	if len(os.Args) > 1 && (os.Args[1] == "migrate" || os.Args[1] == "ddl") {
		z0.Run(schemas(), opts...) // they read the declarations only
		return
	}
	z0.Run(schemas(), append(append(opts, z0.WithPool(pool), z0.WithAuth(resource, id.Verify, id.Issuer())), kek()...)...)
}

// kek is the key encryption key of the app, 64 hex digits in APP_KEK: the private signing keys and the codes of the mail plugin are Secret fields,
// sealed at rest under it, so the app needs one to serve. Keep it out of git (an .env file in development, the platform's secret manager in
// production). With none, kek gives no option: migrate and ddl, which seal nothing, run, and the start of serve is refused, naming the field
// that needs one. A value that is not 64 hex digits is refused by every command.
func kek() []z0.Option {
	v := os.Getenv("APP_KEK")
	if v == "" {
		return nil
	}
	k, _ := hex.DecodeString(v) // a value that is no hex is short of 32 bytes: WithKeyEncryptionKey refuses it
	return []z0.Option{z0.WithKeyEncryptionKey(k)}
}

// inviteMail is the handler that mails an invite (gap 1: z0 has no mail of its own). It reads the invite as the person who made it, through the
// authority of its own name for that person: no row names the handler, so it sees what the inviting admin sees and nothing of another org. It
// writes nothing.
func inviteMail(mail func(ctx context.Context, to, member string) error) z0.Option {
	var h z0.Handler
	h, opt := z0.WithPlugin(z0.Plugin{Name: "invite_mail", Handler: z0.Handler{
		Resources: []string{"member"},
		Match: func(_ context.Context, r z0.Request) []string {
			if r.Op == z0.OpCreate && r.New != nil && r.New["status"] == "invited" {
				return []string{"invited"}
			}
			return nil
		},
		Func: func(ctx context.Context, api http.Handler, e z0.Event) error {
			as := z0.AsHandlerFor(h, z0.Principal{Actor: e.Actor, Via: e.Via, Kind: e.Kind})
			req := httptest.NewRequestWithContext(z0.WithAuthority(ctx, as), "GET", "/members/"+e.RecordID, nil)
			w := httptest.NewRecorder()
			api.ServeHTTP(w, req)
			var m struct {
				Email string `json:"email"`
			}
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &m) != nil || m.Email == "" {
				return fmt.Errorf("read the invite: %d %s", w.Code, w.Body)
			}
			return mail(ctx, m.Email, e.RecordID)
		},
	}})
	return opt
}

// mailInvite prints the mail of an invite to the terminal of the app: a trial.
func mailInvite(_ context.Context, to, member string) error {
	_, err := fmt.Printf("mail to=%s invite=%s\n", to, member)
	return err
}

// sender is the Transport of the mail plugin: it prints the code to the terminal of the app, a trial. A real app sends mail (examples/identity
// has an SMTP Transport); a code is a password for ten minutes, so never print with a real deployment.
func sender(_ context.Context, m mail.Message) error {
	_, err := fmt.Printf("mail to=%s purpose=%s code=%s\n", m.To, m.Purpose, m.Code)
	return err
}
