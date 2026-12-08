// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command z0identity is the operator's door to the identity module, by the database (DATABASE_URL), off the API:
//
//	z0identity user add --email ADDRESS --password-stdin
//	z0identity mfa reset --email ADDRESS (a person who lost the authenticator and the recovery codes)
//	z0identity session end --email ADDRESS   (ends every login and browser session of a person; API keys stay)
//	z0identity key add-next [--alg RS256|ES256]    (needs Z0_IDENTITY_KEK, the key encryption key, 64 hex digits, and Z0_IDENTITY_ISSUER)
//	z0identity key add-next --jwks-max-age 0s --reason TEXT   (a conformance run: clears the horizon, see docs/identity.md; one row of z0_operator_log)
//	z0identity key rotate [--alg RS256|ES256]
//	z0identity kek rewrap    (needs Z0_IDENTITY_KEK, the new key encryption key, and Z0_IDENTITY_ISSUER; Z0_IDENTITY_KEK_PREVIOUS, the old ones, comma-separated)
//	z0identity client add --name NAME --redirect URI [--redirect URI ...] --scope "a b" [--ceiling person|agent|service] [--confidential] [--auth none|client_secret_basic|client_secret_post] [--trusted] [--no-pkce --reason TEXT] [--resource URI]
//	z0identity client set --id CLIENT_ID [--trusted=BOOL] [--no-pkce=BOOL (true needs --reason TEXT, static client)] [--ceiling person|agent|service] [--resource URI]
//	z0identity client add --name NAME --actor USER_ID --confidential --scope "a b" [--ceiling agent|service]
//	z0identity client secret --id CLIENT_ID [--overlap 24h]
//
// client add and client set give the three values the API never gives anyone (trusted, no PKCE, a person ceiling) and record operator as who
// did. --no-pkce (a client with pkce_required false does not meet ASVS 5.0 V10.4.6, L2: use it for a conformance client only) needs --reason
// TEXT, which goes with the client into one row of z0_operator_log in the same transaction; without that table the command refuses and writes
// nothing. --resource makes a confidential client a resource server: tokens may be issued for the https address, and the client may ask at
// /introspect about them. client add prints the id and, for a client that authenticates, its secret: shown this once.
//
// kek rewrap seals every sealed row again with Z0_IDENTITY_KEK and prints how many it did and the rows that open with no key given; it
// exits 1 when there is such a row. The two key commands read Z0_IDENTITY_KEK_PREVIOUS too.
//
// user add makes the first person of a closed application: a verified address and the password read from standard input (one line), never
// from an argument. It prints the id and the address and nothing secret.
package main

import (
	"bufio"
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/user"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

const usage = "usage: z0identity user add --email ADDRESS --password-stdin\n       z0identity mfa reset --email ADDRESS\n       z0identity session end --email ADDRESS\n       z0identity key add-next|rotate [--alg RS256|ES256] [--jwks-max-age DURATION (add-next; 0s needs --reason TEXT)]\n       z0identity kek rewrap\n       z0identity client add --name NAME --redirect URI --scope SCOPES [--ceiling KIND] [--confidential] [--auth METHOD] [--trusted] [--no-pkce --reason TEXT] [--post-logout-redirect URI] [--resource URI] [--actor USER_ID]\n       z0identity client secret --id CLIENT_ID [--overlap DURATION]\n       z0identity client set --id CLIENT_ID [--trusted=BOOL] [--no-pkce=BOOL (true needs --reason TEXT)] [--ceiling KIND] [--resource URI]"

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	fail := func(a ...any) int { _, _ = fmt.Fprintln(stderr, append([]any{"z0identity:"}, a...)...); return 1 }
	if len(args) < 2 {
		_, _ = fmt.Fprintln(stderr, usage)
		return 2
	}
	fs := flag.NewFlagSet("z0identity", flag.ContinueOnError)
	fs.SetOutput(stderr)
	email := fs.String("email", "", "the address of the user")
	pwStdin := fs.Bool("password-stdin", false, "read the password from standard input")
	alg := fs.String("alg", "RS256", "the signing algorithm")
	var redirects stringList
	fs.Var(&redirects, "redirect", "a redirect address of the client (repeat for more)")
	var postLogout stringList
	fs.Var(&postLogout, "post-logout-redirect", "a post logout redirect address of the client (repeat for more)")
	jwksAge := fs.Duration("jwks-max-age", 10*time.Minute, "add-next: how long the new key is published before rotate may use it. Default: identity.keys.jwks_max_age as the table settings stores it, else 10m; give the application's own value when its code sets another. 0s is for a conformance run only: it clears the horizon of the signing keys and needs --reason")
	reason := fs.String("reason", "", "why the horizon is cleared (key add-next with --jwks-max-age 0s) or PKCE is turned off (client add or set with --no-pkce): written to z0_operator_log")
	name := fs.String("name", "", "the name of the client")
	scope := fs.String("scope", "", "the scopes of the client, separated by spaces")
	ceiling := fs.String("ceiling", "", "the kind ceiling of the client: person, agent or service")
	auth := fs.String("auth", "", "the token endpoint auth method of the client")
	confidential := fs.Bool("confidential", false, "the client has a secret the tool makes (client_secret_basic unless --auth says another)")
	trusted := fs.Bool("trusted", false, "the client skips the consent page")
	noPKCE := fs.Bool("no-pkce", false, "the client does not send a PKCE challenge; =true needs --reason and a static client, and does not meet ASVS V10.4.6 (L2): a conformance client only")
	cid := fs.String("id", "", "the id of the client")
	resource := fs.String("resource", "", "the https address of the resource server the confidential client is")
	actor := fs.String("actor", "", "the id of the user a machine client acts as (client_credentials)")
	overlap := fs.Duration("overlap", 24*time.Hour, "client secret: how long the replaced secret still works; 0 ends it now")
	if err := fs.Parse(args[2:]); err != nil {
		return 2
	}
	cmd := args[0] + " " + args[1]
	if cmd != "user add" && cmd != "mfa reset" && cmd != "session end" && cmd != "key add-next" && cmd != "key rotate" && cmd != "kek rewrap" && cmd != "client add" && cmd != "client set" && cmd != "client secret" {
		_, _ = fmt.Fprintln(stderr, usage)
		return 2
	}
	var password string
	if cmd == "user add" {
		if *email == "" || !*pwStdin {
			return fail("user add needs --email and --password-stdin (a password is never an argument)")
		}
		line, err := bufio.NewReader(io.LimitReader(stdin, 4096)).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return fail("the password cannot be read")
		}
		password = strings.TrimRight(line, "\r\n")
	}
	url := getenv("DATABASE_URL")
	if url == "" {
		return fail("DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return fail("the database cannot be reached")
	}
	defer pool.Close()
	if cmd == "client add" {
		if err := addClient(ctx, pool, *confidential, identity.ClientSpec{Name: *name, RedirectURIs: redirects, PostLogoutRedirectURIs: postLogout, Scopes: strings.Fields(*scope), Ceiling: *ceiling, Method: *auth, Trusted: *trusted, NoPKCE: *noPKCE, NoPKCEReason: *reason, Resource: *resource, Actor: *actor}, stdout); err != nil {
			return fail(operatorError(err))
		}
		return 0
	}
	if cmd == "client set" || cmd == "client secret" {
		var err error
		if cmd == "client secret" {
			err = rotateSecret(ctx, pool, *cid, *overlap, stdout)
		} else {
			err = setClient(ctx, pool, *cid, clientChange(fs, trusted, noPKCE, ceiling, resource, *reason), stdout)
		}
		if err != nil {
			return fail(operatorError(err))
		}
		return 0
	}
	if cmd == "user add" || cmd == "mfa reset" || cmd == "session end" {
		if err := userCommand(ctx, pool, cmd, *email, password, stdout, stderr); err != nil {
			return fail(operatorError(err))
		}
		return 0
	}
	kek, previous, err := keyEncryptionKeys(getenv)
	if err != nil {
		return fail(err)
	}
	if cmd == "kek rewrap" {
		return rewrap(ctx, pool, kek, previous, getenv("Z0_IDENTITY_ISSUER"), stdout, fail)
	}
	if err := keyCommand(ctx, pool, cmd, fs, *alg, *jwksAge, *reason, getenv("Z0_IDENTITY_ISSUER"), kek, previous, stdout); err != nil {
		return fail(err)
	}
	return 0
}

// operatorError is the error a command of the operator prints. The engine answers "no such record" for a patch the rows do not let the
// operator make (z0's rule: a caller who may not read a record is not told it exists); the operator is told the other cause too, and the
// engine's error stays as it is for every other caller.
func operatorError(err error) error {
	if errors.Is(err, z0.ErrNotFound) {
		return errors.New("not found, or the rows do not allow the operator (docs/identity.md, \"The rows the module needs\")")
	}
	return err
}

// keyCommand is key add-next or key rotate. The application makes the first key of an algorithm at its start and a command must not make one
// as a side effect, so the algorithm has to be one the application already has a key of: an active one, or the next one of an algorithm added
// to a running application, which waits for its publication time and which key rotate then makes active.
func keyCommand(ctx context.Context, pool *pgxpool.Pool, cmd string, fs *flag.FlagSet, alg string, age time.Duration, reason, issuer string, kek []byte, previous [][]byte, stdout io.Writer) error {
	var has bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM signing_keys WHERE alg = $1 AND status IN ('active', 'next') AND deleted_at IS NULL)`, alg).Scan(&has); err != nil {
		return fmt.Errorf("the keys cannot be read: %w", err)
	}
	if !has {
		return fmt.Errorf("there is no key of %s: the application makes the first one at its start (WithSigningAlgorithms)", alg)
	}
	if cmd == "key add-next" && flagGiven(fs, "jwks-max-age") && age == 0 { // the operator's override of the horizon
		if err := resetHorizon(ctx, pool, reason, stdout); err != nil {
			return err
		}
	}
	if cmd == "key add-next" { // rotate reads the instant the key was given at add-next
		if err := storedJWKSAge(ctx, pool, fs, &age); err != nil {
			return err
		}
	}
	m, app, err := openApp(ctx, pool, issuer, kek, previous, alg, age)
	if err != nil {
		return err
	}
	defer m.Close()
	defer app.Close()
	var kid string
	if cmd == "key add-next" {
		kid, err = m.AddNextKey(app.Context(ctx), alg)
	} else {
		kid, err = m.Rotate(app.Context(ctx), alg)
	}
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(stdout, cmd, "ok", kid)
	return nil
}

// keyEncryptionKeys reads Z0_IDENTITY_KEK and, when set, the keys of Z0_IDENTITY_KEK_PREVIOUS. No error says a value.
func keyEncryptionKeys(getenv func(string) string) (kek []byte, previous [][]byte, err error) {
	if kek, err = hex.DecodeString(getenv("Z0_IDENTITY_KEK")); err != nil || len(kek) != 32 {
		return nil, nil, errors.New("Z0_IDENTITY_KEK must be 64 hex digits")
	}
	list := getenv("Z0_IDENTITY_KEK_PREVIOUS")
	if list == "" {
		return kek, nil, nil
	}
	for s := range strings.SplitSeq(list, ",") {
		k, err := hex.DecodeString(strings.TrimSpace(s))
		if err != nil || len(k) != 32 {
			return nil, nil, errors.New("Z0_IDENTITY_KEK_PREVIOUS must be keys of 64 hex digits, separated by commas")
		}
		previous = append(previous, k)
	}
	return kek, previous, nil
}

// rewrap prints the rows that open with no key given, then the counts, and returns the exit status: such a row is a failure.
func rewrap(ctx context.Context, pool *pgxpool.Pool, kek []byte, previous [][]byte, issuer string, stdout io.Writer, fail func(...any) int) int {
	if issuer == "" {
		return fail("Z0_IDENTITY_ISSUER is not set: the signing keys are sealed again through the app of the module, which needs its issuer")
	}
	m, app, err := openApp(ctx, pool, issuer, kek, previous, "RS256", 0)
	if err != nil {
		return fail(err)
	}
	defer m.Close()
	defer app.Close()
	n, unopened, err := m.Rewrap(app.Context(ctx))
	if err != nil {
		return fail(err)
	}
	for _, row := range unopened {
		_, _ = fmt.Fprintln(stdout, "opens with no key given:", row)
	}
	_, _ = fmt.Fprintf(stdout, "kek rewrap: %d re-sealed, %d open with no key given\n", n, len(unopened))
	if len(unopened) > 0 {
		return fail("some rows are not sealed with a key given")
	}
	return 0
}

// userCommand is user add, or mfa reset or session end: each removes something of a person and logs who did it.
func userCommand(ctx context.Context, pool *pgxpool.Pool, cmd, email, password string, stdout, stderr io.Writer) error {
	if cmd == "user add" {
		a, err := identity.AddUser(ctx, pool, email, password)
		if err == nil {
			_, _ = fmt.Fprintln(stdout, "created user", a.ID, a.Email)
		}
		return err
	}
	act, done := identity.ResetSecondFactor, "identity: the second factor of a user was removed"
	if cmd == "session end" {
		act, done = identity.EndSessions, "identity: the sessions of a user were ended"
	}
	id, err := act(ctx, pool, email)
	if err != nil {
		return err
	}
	operator := "unknown"
	if u, err := user.Current(); err == nil {
		operator = u.Username
	}
	slog.New(slog.NewTextHandler(stderr, nil)).Warn(done, "user", id, "operator", operator)
	_, _ = fmt.Fprintln(stdout, cmd, "ok", id)
	return nil
}

// addClient makes the client and prints its id, and its secret the one time it can be read.
func addClient(ctx context.Context, pool *pgxpool.Pool, confidential bool, spec identity.ClientSpec, stdout io.Writer) error {
	if confidential && spec.Method == "" {
		spec.Method = "client_secret_basic"
	}
	id, secret, err := identity.AddClient(ctx, pool, spec)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(stdout, "created client", id)
	if secret != "" {
		_, _ = fmt.Fprintln(stdout, "secret", secret, "(shown once)")
	}
	return nil
}

// clientChange is the values client set was given: a flag that is absent is left alone.
func clientChange(fs *flag.FlagSet, trusted, noPKCE *bool, ceiling, resource *string, reason string) (c identity.ClientChange) {
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "trusted":
			c.Trusted = trusted
		case "no-pkce":
			c.NoPKCE, c.NoPKCEReason = noPKCE, reason
		case "ceiling":
			c.Ceiling = ceiling
		case "resource":
			c.Resource = resource
		}
	})
	return c
}

func setClient(ctx context.Context, pool *pgxpool.Pool, id string, c identity.ClientChange, stdout io.Writer) error {
	if err := identity.SetClient(ctx, pool, id, c); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(stdout, "client set ok", id)
	return nil
}

// rotateSecret prints the new secret of a client the one time it can be read.
func rotateSecret(ctx context.Context, pool *pgxpool.Pool, id string, overlap time.Duration, stdout io.Writer) error {
	secret, err := identity.RotateClientSecret(ctx, pool, id, overlap)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(stdout, "secret", secret, "(shown once)")
	return nil
}

// openApp opens the module as the application opens it, with its own issuer (the keys are the application's), and builds an app of its resources
// over the pool: the module writes the keys as itself through the engine (z0.Do), which needs an app, and the context of one is app.Context. The
// app is never served and makes no first key (identity.WithoutFirstKey: a command makes no key as a side effect; an algorithm with no key is the
// application's start). Its start checks the rows of the application in force in the database, as at the application's own start: a row the
// module lacks stops the command, naming it. What the application's own code adds (a Hook on its own User) does not run here: the app holds the
// module's resources only.
func openApp(ctx context.Context, pool *pgxpool.Pool, issuer string, kek []byte, previous [][]byte, alg string, age time.Duration) (*identity.Module, *z0.App, error) {
	algs := []string{"RS256"} // the module signs with RS256 always (OpenID Connect requires it); the command works on alg
	if alg != "RS256" {
		algs = append(algs, alg)
	}
	m, err := identity.New(ctx, pool, identity.Config{Prefix: "/auth", Resource: issuer, Issuer: issuer}, identity.WithKeyEncryptionKey(kek), identity.WithPreviousKeyEncryptionKeys(previous...), identity.WithSigningAlgorithms(algs...), identity.WithJWKSMaxAge(age), identity.WithoutFirstKey())
	if err != nil {
		return nil, nil, err
	}
	verify := func(context.Context, string) (z0.Principal, error) { return z0.Principal{}, z0.ErrInvalidToken } // the app serves no one
	app, err := z0.New(m.Resources(), append(m.Options(), z0.WithPool(pool), z0.WithAuth(issuer, verify, m.Issuer()))...)
	if err != nil {
		m.Close()
		return nil, nil, err
	}
	return m, app, nil
}

// storedJWKSAge puts into age, unless the flag was given, the application's override of identity.keys.jwks_max_age (milliseconds), when its table settings holds one: the
// command has no settings store of its own, and a shorter time would let rotate sign while relying parties still cache the old keys.
// ponytail: the table of contrib/settings by its usual name; under another name, give the flag.
func storedJWKSAge(ctx context.Context, pool *pgxpool.Pool, fs *flag.FlagSet, age *time.Duration) error {
	if flagGiven(fs, "jwks-max-age") {
		return nil
	}
	var ms int64
	err := pool.QueryRow(ctx, `SELECT value::bigint FROM settings WHERE key = 'identity.keys.jwks_max_age' AND status = 'active' AND deleted_at IS NULL`).Scan(&ms)
	var pg *pgconn.PgError
	switch {
	case err == nil:
		*age = time.Duration(ms) * time.Millisecond
	case errors.Is(err, pgx.ErrNoRows), errors.As(err, &pg) && (pg.Code == "42P01" || pg.Code == "42703"): // no override, or no such table
	default:
		return fmt.Errorf("reading the setting identity.keys.jwks_max_age (or give --jwks-max-age): %w", err)
	}
	return nil
}

// flagGiven is whether the command line named the flag.
func flagGiven(fs *flag.FlagSet, name string) (given bool) {
	fs.Visit(func(f *flag.Flag) { given = given || f.Name == name })
	return given
}

// resetHorizon is the operator's override of the horizon (like policy force-activate, outside the module's API and its Hook): in one
// SERIALIZABLE transaction it clears the stored horizon, records 0 as the max-age seen (so the add-next that follows is not read as a
// lowering) and appends one row of z0_operator_log: the reason, no value. The table belongs to an app with a settings resource; without
// it the override would leave no trace, so the command refuses and writes nothing.
// ponytail: no retry on 40001, the operator runs the command again.
func resetHorizon(ctx context.Context, pool *pgxpool.Pool, reason string, stdout io.Writer) error {
	if reason == "" {
		return errors.New("--jwks-max-age 0s clears the horizon of the signing keys and needs --reason TEXT")
	}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `INSERT INTO identity.signing_horizon (max_age_ms) VALUES (0) ON CONFLICT (id) DO UPDATE SET max_age_ms = 0, horizon = NULL`); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO z0_operator_log (id, at, actor, kind, action, key, reason) VALUES (gen_random_uuid(), now(), 'operator', 'system', 'identity.horizon.reset', 'identity.keys.jwks_max_age', $1)`, reason)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "42P01" {
		return errors.New("the table z0_operator_log does not exist (the application has no settings resource): the horizon is not cleared, since it would leave no trace")
	}
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(stdout, "horizon reset: clients holding a JWKS answer older than this may fail to verify tokens until they refetch")
	return nil
}

// stringList is a flag that may be repeated.
type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, " ") }
func (l *stringList) Set(v string) error { *l = append(*l, v); return nil }
