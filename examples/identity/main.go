// Command identity is a z0 app with users: sign up, verify the email by a code, log in, API keys (also for an AI agent on /mcp),
// a forgotten password and a change of password. A person works with their notes at /app: z0 UI, behind the sign-in of contrib/identity. The
// modules do the work and bring their own rules; this file says which modules, and what is the app's own.
package main

import (
	"context"
	"encoding/hex"
	"log"
	"os"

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

// types are the app's own resources; each module brings its own.
var types = []z0.Interface{User{}, Note{}}

// main is an app with no rule for a note and no client: nobody may use the notes, or sign up, before the owner has said so (README.md). The rules of the accounts, the
// keys and the rest come with the modules (docs/identity.md, "The first tables").
func main() {
	opts, err := options(env("Z0_RESOURCE", "http://localhost:8080"), os.Getenv("NOTES_CLIENT")) // the address clients use, which is the audience of the tokens
	if err != nil {
		log.Fatal(err)
	}
	z0.Run(types, opts...)
}

// options is the whole app beside its types, for every command. client is the client_id of the client that people join through at its own pages and by an invitation:
// the owner makes it in the running app, and it is "" before that.
func options(address, client string) ([]z0.Option, error) {
	id, err := users(address, client)
	if err != nil {
		return nil, err
	}
	mails, err := mails(id, client)
	if err != nil {
		return nil, err
	}
	pages, err := screens(id)
	if err != nil {
		return nil, err
	}
	return append(kek(), id.Plugin(), mails, pages, z0.WithAuth(address, id.Verify, id.Issuer())), nil
}

// users is the sign-in. Issuer turns its pages on (the sign-in at /login, the account at /account) and makes the app an authorization server for other
// clients; who may sign up is then a client's sign-up mode.
func users(address, client string) (*identity.Identity, error) {
	return identity.New(context.Background(), nil, identity.Config{
		Prefix:   "/auth", // /auth/signup, /auth/login, /auth/otp, /auth/otp/verify ...
		Resource: address,
		Issuer:   address, // /login, /account, /authorize, /token, /revoke ...
	}, identity.WithAppName(appName), identity.WithPagesClient(client)) // whose mode says who may make an account at the sign-in page: nobody with none
}

// screens is z0 UI at /app: the notes of whoever is signed in, with the session of the sign-in, its sign-out and the page of the account. The owner
// finds Users and Invitations there too, in the group "System": the rows of identity open them, no line here.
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

// mails is the mail plugin: it sends what the module writes, in the module's words, through the SMTP server at SMTP_URL and from the address MAIL_FROM. With
// neither set it is the Mailpit of compose.yaml, whose inbox is http://127.0.0.1:8025. A real server is smtps://user:password@smtp.example.com, from your own
// configuration, never from a file of the repository. An invitation is accepted through client.
func mails(id *identity.Identity, client string) (z0.Option, error) {
	send, err := mail.SMTP(env("SMTP_URL", "smtp://127.0.0.1:1025"), env("MAIL_FROM", appName+" <noreply@example.test>"), id.MailText(client))
	if err != nil {
		return nil, err
	}
	_, plugin := mail.New(send)
	return plugin, nil
}

func env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}
