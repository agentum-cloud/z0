// Command identity is a z0 app with users: sign up, verify the email by a code, log in, API keys (also for an AI agent on /mcp),
// a forgotten password and a change of password. contrib/identity does the work; this file is the wiring.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"slices"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// User is the module's user with one more column. Hold z0.Schema as well as identity.User, or "z0 generate" does not see the type.
type User struct {
	z0.Schema
	identity.User
}

// Fields are the module's fields and ours; the Policy of identity.User is kept: a user reads their own record, nothing else.
func (User) Fields() []z0.Field {
	return append(identity.User{}.Fields(), z0.String("display_name").MaxLen(100).Optional())
}

// Note belongs to whoever made it.
type Note struct{ z0.Schema }

// Fields lists the fields of a note.
func (Note) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(1000)} }

// Policy: the scope notes:read for a get and a list, notes:write for the rest (z0 never checks a scope itself), and only your own notes.
// A login has every scope; a key has the ones it was made with.
func (Note) Policy() z0.Rule {
	return func(ctx context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		p, ok := z0.PrincipalFrom(ctx) // none on stdio: deny
		if !ok || req.Actor == "" {
			return z0.Deny(), nil
		}
		need := "notes:write"
		if req.Op == z0.OpGet || req.Op == z0.OpList {
			need = "notes:read"
		}
		if !slices.Contains(p.Scopes, need) {
			return z0.Decision{}, z0.InsufficientScope(need)
		}
		return z0.Allow(z0.Eq("created_by", req.Actor)), nil
	}
}

func main() {
	schemas := []z0.Interface{User{}, Note{}, identity.APIKey{}}
	if len(os.Args) > 1 && (os.Args[1] == "migrate" || os.Args[1] == "ddl") {
		z0.Run(schemas) // they read the declarations only, and identity.New needs the tables they are about to make
		return
	}
	resource := env("Z0_RESOURCE", "http://localhost:8080") // the address clients use: the audience of the tokens
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL")) // the primary: the login throttle counts its own commits
	if err != nil {
		log.Fatal(err)
	}
	id, err := identity.New(ctx, pool, identity.Config{
		Prefix:     "/auth", // /auth/signup, /auth/login, /auth/otp, /auth/otp/verify, /auth/token, /auth/revoke, /auth/keys, /auth/password, /auth/email
		Resource:   resource,
		SignupOpen: true,
		Sender:     sender,
	}, identity.WithScopes("notes:read", "notes:write"))
	if err != nil {
		log.Fatal(err)
	}
	defer id.Close()
	z0.Run(schemas, append(id.Options(),
		z0.WithPool(pool),
		z0.WithAuth(resource, id.Verify, id.Issuer()),
	)...)
}

// sender is where a code goes. Here: the terminal of the app, so the example needs no mail server. Never do this with a real one: a code is
// a password for ten minutes. For SMTP, call net/smtp from here:
//
//	return smtp.SendMail("smtp.example.com:587", smtp.PlainAuth("", user, pass, "smtp.example.com"), "noreply@example.com",
//		[]string{m.To}, []byte("Subject: "+m.Purpose+"\r\n\r\nYour code: "+m.Code+"\r\nIf you did not ask for this, ignore this message.\r\n"))
//
// A verify or a reset mail must say what the code is for and end with that last line (docs/identity.md).
func sender(_ context.Context, m identity.Message) error {
	_, err := fmt.Printf("mail to=%s purpose=%s code=%s\n", m.To, m.Purpose, m.Code)
	return err
}

func env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}
