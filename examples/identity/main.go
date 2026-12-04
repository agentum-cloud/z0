// Command identity is a z0 app with users: sign up, verify the email by a code, log in, API keys (also for an AI agent on /mcp),
// a forgotten password and a change of password. contrib/identity does the work; this file is the wiring.
package main

import (
	"context"
	"fmt"
	"log"
	"net/smtp"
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

// Fields are the module's fields and ours.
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

// rules is what this app says about the module's two resources, as code (an app that wires contrib/policy says it as rows, rows of api_key
// and owner-only rows of user; the module has no rule of its own, so without these two the users and the keys are closed): a user reads their own record
// and nothing else; a user reads and lists their own keys and, with the scope identity:keys, renames or deletes one; the API makes none
// (POST /auth/keys does, and asks this rule through a dry run of a create: a person's access token may make a key).
func rules(resource string) z0.Rule {
	switch resource {
	case "user":
		return func(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
			if req.Op == z0.OpGet && req.Actor != "" {
				return z0.Allow(z0.Eq("id", req.Actor)), nil
			}
			return z0.Deny(), nil
		}
	case "api_key":
		return func(ctx context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
			p, ok := z0.PrincipalFrom(ctx)
			switch {
			case req.Actor == "":
				return z0.Deny(), nil
			case req.Op == z0.OpGet || req.Op == z0.OpList:
				return z0.Allow(z0.Eq("actor", req.Actor)), nil
			case req.Op == z0.OpUpdate || req.Op == z0.OpPatch || req.Op == z0.OpDelete:
				if !ok || !slices.Contains(p.Scopes, "identity:keys") {
					return z0.Decision{}, z0.InsufficientScope("identity:keys")
				}
				return z0.Allow(z0.Eq("actor", req.Actor)), nil
			case req.Op == z0.OpCreate && req.Kind == z0.KindPerson && req.Via == "" && p.Claims["token_kind"] == "access":
				return z0.Allow(), nil
			}
			return z0.Deny(), nil
		}
	}
	return nil
}

func main() {
	schemas := []z0.Interface{User{}, Note{}, identity.APIKey{}, identity.SigningKey{}, identity.OAuthClient{}, identity.OAuthGrant{}}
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
		z0.WithRules(rules),
		z0.WithAuth(resource, id.Verify, id.Issuer()),
	)...)
}

// sender is where a code goes: the SMTP server at Z0_SMTP_ADDR (default 127.0.0.1:1025, the Mailpit of compose.yaml, whose inbox is
// http://127.0.0.1:8025), or, when Z0_SMTP_ADDR is "print", the terminal of the app. Never print with a real server: a code is a password
// for ten minutes. Mailpit accepts any sender and any login, so there is no credential here. A real server needs smtp.PlainAuth and TLS
// (smtp.SendMail uses STARTTLS when the server offers it), both from your own configuration, never from a file of the repository.
// A verify or a reset mail must say what the code is for and end with that last line (docs/identity.md).
// ponytail: smtp.SendMail has no timeout of its own (a server that never answers holds one of the 64 goroutines until the app stops);
// use a net.Dialer with a deadline and smtp.NewClient when the server is not yours.
func sender(_ context.Context, m identity.Message) error {
	addr := env("Z0_SMTP_ADDR", "127.0.0.1:1025")
	if addr == "print" {
		_, err := fmt.Printf("mail to=%s purpose=%s code=%s\n", m.To, m.Purpose, m.Code)
		return err
	}
	subject, what := m.Purpose, "This is a message about your account."
	switch m.Purpose {
	case "verify":
		subject, what = "Verify your email address", "Your code to verify your email address"
	case "reset":
		subject, what = "Reset your password", "Your code to reset your password"
	case "factor_locked":
		subject, what = "Your authenticator is locked", "Too many wrong codes: sign in with a recovery code. If it was not you, change your password"
	}
	body := what + "\r\n"
	if m.Code != "" {
		body = fmt.Sprintf("%s: %s\r\nIt is valid for %d minutes.\r\n", what, m.Code, int(m.ExpiresIn.Minutes()))
	}
	if m.Purpose != "factor_locked" { // that one is a warning, not something to ignore
		body += "If you did not ask for this, ignore this message.\r\n"
	}
	msg := "From: noreply@example.test\r\nTo: " + m.To + "\r\nSubject: " + subject + "\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + body
	return smtp.SendMail(addr, nil, "noreply@example.test", []string{m.To}, []byte(msg))
}

func env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}
