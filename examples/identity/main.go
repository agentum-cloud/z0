// Command identity is a z0 app with users: sign up, verify the email by a code, log in, API keys (also for an AI agent on /mcp),
// a forgotten password and a change of password. A person works with their notes at /app: z0 UI, behind the sign-in of contrib/identity. The two
// modules do the work; this file is the wiring.
package main

import (
	"context"
	_ "embed"
	"encoding/hex"
	"log"
	"os"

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
	mailPlugin, err := mails(id)
	if err != nil {
		log.Fatal(err)
	}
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

// mails is the mail plugin: it sends what the module writes, in the module's words, through the SMTP server at SMTP_URL and from the address MAIL_FROM. With
// neither set it is the Mailpit of compose.yaml, whose inbox is http://127.0.0.1:8025. A real server is smtps://user:password@smtp.example.com, from your own
// configuration, never from a file of the repository. notes is the client of seed.json an invitation is accepted through.
func mails(id *identity.Identity) (z0.Option, error) {
	send, err := mail.SMTP(env("SMTP_URL", "smtp://127.0.0.1:1025"), env("MAIL_FROM", appName+" <noreply@example.test>"), id.MailText("notes"))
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
