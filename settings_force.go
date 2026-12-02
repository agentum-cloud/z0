// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// maxForceReason is the longest reason of settings force, in characters; a value is at most the size of the column that holds it.
const (
	maxForceReason = 500
	maxForceValue  = 4096
)

// settingsCommand runs `settings force -reason TEXT KEY VALUE`: one SERIALIZABLE transaction that makes VALUE (the JSON text; - reads it
// from stdin) the active override of KEY, clears a pending proposal, enqueues the event of the write (move force) and appends one row of
// z0_operator_log with digests and the reason. It is outside the request path like ddl and migrate: whoever runs the binary with the
// database credentials is the operator, and no token, rule, hook or confirmation applies. Nothing is written for a wrong setup (exit 2);
// a value of a Redacted setting is never printed, logged or put in an error.
func settingsCommand(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer, schemas []Interface, c config) int {
	if len(args) > 0 && isHelp(args[0]) {
		_, _ = io.WriteString(stdout, usage())
		return 0
	}
	if len(args) == 0 || !known("settings", args[0]) {
		return usageError(stderr)
	}
	f := flagSet("settings force", stderr)
	reason := f.String("reason", "", "")
	if code, done := parseFlags(f, args[1:], 2, stdout, stderr); done {
		return code
	}
	fail := func(code int, a ...any) int {
		_, _ = fmt.Fprintln(stderr, append([]any{"z0: settings force:"}, a...)...)
		return code
	}
	key, text := f.Arg(0), f.Arg(1)
	if text == "-" {
		b, err := io.ReadAll(io.LimitReader(stdin, maxForceValue+1))
		if err != nil {
			return fail(2, "reading the value from the standard input:", err)
		}
		text = strings.TrimRight(string(b), "\r\n")
	}
	rs, err := resources(schemas)
	if err == nil {
		err = c.check(rs)
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "z0:", err)
		return exitCode(err)
	}
	r, ok := c.settingsResource(rs)
	switch {
	case !ok || len(c.settings) == 0:
		return fail(2, "the app keeps no settings in a resource (WithSettings and WithSettingsResource)")
	case c.memory || getenv("Z0_STORE") != "":
		return fail(2, "a memory store ends with its process: set DATABASE_URL")
	case strings.TrimSpace(*reason) == "" || utf8.RuneCountInString(*reason) > maxForceReason || !utf8.ValidString(*reason) || strings.ContainsRune(*reason, 0):
		return fail(2, fmt.Sprintf("-reason is required: 1 to %d characters of text", maxForceReason))
	case strings.HasPrefix(key, "z0.http.") || strings.HasPrefix(key, "z0.db."):
		return fail(2, fmt.Sprintf("%q is a startup setting: it is read before any store is, and is never stored", key))
	}
	decls := make([]settingDecl, len(c.settings))
	for i, s := range c.settings {
		decls[i] = s.decl()
	}
	snap, err := newSettingSnap(ctx, decls, nil)
	if err != nil {
		return fail(2, err)
	}
	sctx := withSettings(ctx, snap)
	info, ok := LookupSetting(sctx, key)
	if !ok || strings.Contains(key, "@") { // one setting, not a qualified row of it
		return fail(2, fmt.Sprintf("%q is no setting of this app", key))
	}
	if len(text) > maxForceValue || !json.Valid([]byte(text)) {
		return fail(2, "the value is not JSON text of at most", maxForceValue, "bytes") // never the text: it may be a Redacted value
	}
	if err := CheckSetting(sctx, key, json.RawMessage(text)); err != nil {
		if info.Redacted {
			return fail(2, fmt.Sprintf("the value is outside what %q accepts", key))
		}
		return fail(2, err)
	}
	ers := rs
	if len(c.handlers) > 0 {
		if ers, err = model.EnableOutbox(rs, c.outboxHandlers()); err != nil {
			return fail(2, err)
		}
	}
	store, closeStore, err := openStore(ctx, rs, getenv, stderr, c)
	if err != nil {
		return fail(exitCode(err), err)
	}
	defer closeStore()
	for _, er := range ers {
		if er.Name == r.Name {
			r = er
		}
	}
	wctx := model.WithRequestID(model.WithAt(ctx), model.NewID())
	var was, now string
	err = store.Do(wctx, func(tx model.Tx) (err error) {
		was, now, err = engine.ForceSetting(wctx, tx, r, key, text, *reason, info.Redacted, model.Stamp{At: model.AtFrom(wctx)})
		return err
	})
	if err != nil {
		if info.Redacted {
			return fail(1, "the write failed (the error of a Redacted setting is not printed; see the log of the database)")
		}
		return fail(1, err)
	}
	db := databaseOf(getenv("DATABASE_URL"))
	if info.Redacted { // no digest of a secret is printed or logged
		_, _ = fmt.Fprintf(stdout, "z0: settings force: %s set (the value of a Redacted setting is not shown or digested), logged in %s\n", key, db)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "z0: settings force: %s set (was %s, now %s), logged in %s\n", key, short(was), short(now), db)
	return 0
}

// databaseOf names the database of a URL as host:port/name, so the operator sees which one was changed; never the user or the password.
func databaseOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "a database (its address is not a URL)"
	}
	return "db " + u.Host + "/" + strings.TrimPrefix(u.Path, "/")
}

// short is the first 12 characters of a digest, "none" for no value.
func short(d string) string {
	if d == "" {
		return "none"
	}
	return d[:12]
}
