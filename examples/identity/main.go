// Command identity is a z0 app with users: sign up, verify the email by a code, log in, API keys (also for an AI agent on /mcp),
// a forgotten password and a change of password. A person works with their notes at /app: z0 UI, behind the sign-in of contrib/identity. The two
// modules do the work; this file is the wiring.
package main

import (
	"context"
	"crypto/tls"
	_ "embed"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"net/smtp"
	"net/url"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/contrib/ui"
)

// appName is what the pages call this app: the sign-in and z0 UI.
const appName = "Notes"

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

// types are the app's own types, what z0.Run gets. The module's come with id.Plugin(), made with the options of the module: one that is listed here
// takes the place of the plugin's, and loses them.
func types() []z0.Interface { return []z0.Interface{User{}, Note{}} }

// resources are types and the module's resources, for the names of the scopes alone: the module needs those before it exists, and z0.Scopes sees a
// plugin's types only with the plugin's option. z0.Scopes(resources()) is the one list of scope names: one for each
// operation (notes:read, notes:list, notes:create..., and the module's: api_keys:create, passkeys:delete...), which identity.WithScopes takes, so a
// key or a client token holds exactly the names z0 checks.
func resources() []z0.Interface {
	return append(types(), identity.APIKey{}, identity.Invitation{}, identity.SigningKey{}, identity.OAuthClient{}, identity.OAuthClientSecret{}, identity.OAuthGrant{}, identity.Session{}, identity.LoginIdentity{}, identity.ClientMetadata{}, identity.Passkey{})
}

// seed is who may do what, as permission tables (seed.json; the module has no rule of its own, so without its tables the users and the
// keys are closed): a note is only your own (a login has every scope and a key the ones it was made with; z0 itself holds a key to the
// scope of each operation, so a row need not ask for it); a user reads their own record and nothing else; an owner (Z0_OWNER) reads the
// users and the invitations and, in person and within five minutes of a sign-in, invites somebody and disables an account; a user reads and lists
// their own keys and, with the scope api_keys:patch or api_keys:delete, renames or deletes one; a key is core's create (POST /api_keys), judged by the
// table of api_key (a person's own access token may make a key) and by the Hook of identity.APIKey.
//
//go:embed seed.json
var seed []byte

func main() {
	resource := env("Z0_RESOURCE", "http://localhost:8080") // the address clients use: the audience of the tokens
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL")) // the primary: the login throttle counts its own commits; it connects at its first use
	if err != nil {
		log.Fatal(err)
	}
	id, err := users(ctx, pool, resource)
	if err != nil {
		log.Fatal(err)
	}
	defer id.Close()
	_, mailPlugin := mail.New(sender)
	// the module's plugin brings its tables (token, otp, mfa...) and its SQL file: migrate diff writes both into the next migration
	tables := []z0.Option{id.Plugin(), mailPlugin, z0.WithSeed(seed)}
	if len(os.Args) > 1 && (os.Args[1] == "migrate" || os.Args[1] == "ddl") {
		z0.Run(types(), tables...) // they read the declarations only
		return
	}
	pages, err := screens(id)
	if err != nil {
		log.Fatal(err)
	}
	z0.Run(types(), append(append(tables,
		pages,
		z0.WithPool(pool),
		z0.WithAuth(resource, id.Verify, id.Issuer()),
	), kek()...)...)
}

// users is the identity module of this app. Issuer turns its pages on (the sign-in at /login, the account at /account) and makes the app an
// authorization server for other clients; who may sign up is then a client's sign-up mode, "open" for the client notes of seed.json.
func users(ctx context.Context, pool *pgxpool.Pool, resource string) (*identity.Identity, error) {
	scopes, err := z0.Scopes(resources())
	if err != nil {
		return nil, err
	}
	return identity.New(ctx, pool, identity.Config{
		Prefix:   "/auth", // /auth/signup, /auth/login, /auth/otp, /auth/otp/verify ...
		Resource: resource,
		Issuer:   resource, // /login, /account, /authorize, /token, /revoke ...
	}, identity.WithScopes(scopes...), identity.WithAppName(appName))
}

// screens is z0 UI at /app: the notes of whoever is signed in, with the session of the sign-in, its sign-out and the page of the account. The owner
// finds Users and Invitations there too, in the group "System": the rows of seed.json open them, no line here.
func screens(id *identity.Identity) (z0.Option, error) {
	u, err := ui.New([]z0.Interface{Note{}}, ui.WithName(appName), ui.WithSession(id.Session()), ui.WithLogout("/end_session"), ui.WithAccount("/account"))
	if err != nil {
		return nil, err
	}
	return u.Plugin(), nil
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

// sender is the Transport of the mail plugin, where a code goes: the SMTP server at Z0_SMTP_ADDR (default 127.0.0.1:1025, the Mailpit of compose.yaml, whose inbox is
// http://127.0.0.1:8025), or, when Z0_SMTP_ADDR is "print", the terminal of the app. Never print with a real server: a code is a password
// for ten minutes. Mailpit accepts any sender and any login, so there is no credential here. A real server needs smtp.PlainAuth and TLS
// (send uses STARTTLS when the server offers it), both from your own configuration, never from a file of the repository.
// A verify, a reset or a change mail must say what the code is for and to ignore a mail nobody asked for (docs/identity.md); a warning must not say that.
func sender(ctx context.Context, m mail.Message) error {
	addr := env("Z0_SMTP_ADDR", "127.0.0.1:1025")
	if addr == "print" {
		_, err := fmt.Printf("mail to=%s purpose=%s code=%s\n", m.To, m.Purpose, m.Code)
		return err
	}
	const ignore = "If you did not ask for this, ignore this message.\r\n"
	code := func(what, more string) string {
		return fmt.Sprintf("%s: %s\r\nIt is valid for %d minutes.\r\n%s%s", what, m.Code, int(m.ExpiresIn.Minutes()), more, ignore)
	}
	const factors = "Your passkeys and your authenticator app stay: if you have one, you are asked for it after the new password. Delete any passkey you do not know.\r\n"
	subject, body := m.Purpose, "This is a message about your account.\r\n"
	switch m.Purpose {
	case "invite":
		subject = "You are invited to " + appName
		body = fmt.Sprintf("Open this link, choose a password, and sign in with it:\r\n%s\r\nThe link is good until %s. If you do not know who invited you, ignore this message.\r\n",
			invitationLink(env("Z0_RESOURCE", "http://localhost:8080"), m.Code), z0.At(ctx).Add(m.ExpiresIn).UTC().Format("2 January 2006"))
	case "verify":
		subject, body = "Verify your email address", code("Your code to verify your email address", "")
	case "change":
		subject, body = "Confirm your new email address", code("Your code to change the email address of your account to this one", "")
	case "reset":
		subject, body = "Reset your password", code("Your code to reset your password", factors)
	case "account_exists":
		subject, body = "You have an account already", "Somebody asked for a new account with your address. You have one: sign in with it.\r\n"+ignore
	case "password_changed":
		subject, body = "Your password is changed", "If it was not you, choose a new one now: \"Forgot your password?\" on the sign-in page.\r\n"+factors
	case "authenticator_locked":
		subject, body = "Your authenticator is locked", "Too many wrong codes: sign in with a recovery code. If it was not you, change your password.\r\n"
	}
	msg := "From: noreply@example.test\r\nTo: " + m.To + "\r\nSubject: " + subject + "\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + body
	return send(ctx, addr, "noreply@example.test", m.To, []byte(msg))
}

// invitationLink is the page of the module where the person who holds the token of an invitation chooses a password. client_id is the client of
// seed.json they come through: an invitation is accepted through one whose sign-up mode is invitation_only or open.
func invitationLink(resource, token string) string {
	return resource + "/invitation?" + url.Values{"client_id": {"notes"}, "token": {token}}.Encode()
}

// send is smtp.SendMail with a deadline on the whole exchange: SendMail has none, so a server that never answers would hold
// one delivery past its 90 s lease.
func send(ctx context.Context, addr, from, to string, msg []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return err
	}
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer func() { _ = c.Close() }()
	if err := c.Hello("localhost"); err != nil {
		return err
	}
	if ok, _ := c.Extension("STARTTLS"); ok {
		if err := c.StartTLS(&tls.Config{ServerName: host}); err != nil {
			return err
		}
	}
	if err := c.Mail(from); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

func env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}
