// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import "strings"

// The first tables of the module's resources (z0.Plugin.Rules). Every row says beside it why it is
// there; what no row names is refused. $request.handler is identity for the module's own code alone, so no person, agent, flow or other plugin meets
// a row that names it.

// table is the first table of res. Its fields output lets a row show part of a record.
func table(res, inputs string, rows ...string) string {
	if inputs != "" {
		inputs = `"inputs":[` + inputs + `],`
	}
	return `{"name":"` + res + `","resource":"` + res + `","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],` +
		`"default":{"effect":"deny"},` + inputs + `"rows":[` + strings.Join(rows, ",") + `]}}`
}

// allow is the row key that lets through what meets every condition of when.
func allow(key string, when ...string) string {
	return `{"key":"` + key + `","when":{"all":[` + strings.Join(when, ",") + `]},"then":{"effect":"allow"}}`
}

// deny is the row key that refuses it, whatever another row allows.
func deny(key string, when ...string) string {
	return `{"key":"` + key + `","when":{"all":[` + strings.Join(when, ",") + `]},"then":{"effect":"deny"}}`
}

// does is the condition that the request is one of the actions.
func does(actions ...string) string {
	return `{"field":"$request.action","in":["` + strings.Join(actions, `","`) + `"]}`
}

// The conditions the rows share.
const (
	byModule = `{"field":"$request.handler","eq":"identity"}`
	byPerson = `{"field":"$request.kind","eq":"person"}`
	byOwner  = `{"field":"$actor.owner","eq":true}`
	// ownKey: the record is held by whoever asks, or whoever an agent asks for.
	ownKey = `{"field":"actor_id","eq":{"ref":"$actor.id"}}`
	// noneBetween: no application, no agent and no run of a flow acts for them.
	noneBetween = `{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}}`
	// direct: by a sign-in of their own, with nobody between.
	direct = noneBetween + `,{"field":"$request.token","in":["session","access","key","oauth"]}`
	// inPerson: the owner, who signed in within five minutes. $actor.owner alone is true for a key of theirs and for an agent that acts for them.
	inPerson = byPerson + `,` + direct + `,{"field":"$request.auth_age","lte":300},` + byOwner
)

// userTable: an account is read by its person and by the owners, and the owners alone, in person, end or open somebody's way in. Nobody else lists the
// accounts, makes one or changes a field of one through the API.
func userTable() string {
	return table("user", `{"name":"invitations","value":{"count":{"resource":"invitation","where":{"field":"id","eq":{"ref":"$actor.id"}}}}}`,
		// the page of one's own account, and the check of each reference to oneself
		allow("own-record", does("get"), `{"field":"id","eq":{"ref":"$actor.id"}}`),
		// whom to help or to disable; a program of theirs may look too
		allow("owners-read-users", byOwner, does("get", "list")),
		allow("owners-offboard", does("end_sessions", "reset_factors", "disable"), inPerson),
		// a row of its own: the button is offered for a disabled account alone
		allow("owners-enable", does("enable"), `{"field":"$old.disabled_at","ne":null}`, inPerson),
		// a sign-up, an invitation, an owner the deploy names
		allow("identity-writes-user", byModule, does("create")),
		// what a person does to their own account, whose proof (a password, a code, a passkey) the module has checked
		allow("identity-own-user", byModule, does("end_other_sessions", "change_password", "request_email_change", "enrol_authenticator", "regenerate_recovery_codes", "begin_link", "link", "begin_passkey", "add_passkey"),
			`{"field":"id","eq":{"ref":"$actor.id"}}`),
		// the check of the account a session, a link or a consent names
		allow("identity-reads-users", byModule, does("get")),
		// the write after owners-offboard, or a row of yours, let the administrator
		allow("identity-resets-factors", byModule, does("reset_factors")),
		// the mail of an invitation says who invites. The module asks this as the invitation itself, of the one who made it ([Identity.inviter]): no token has its id
		`{"key":"invited-see-who-invites","when":{"all":[`+does("get")+`,{"field":"$request.kind","eq":"unknown"},{"field":"$actor.present","eq":true},{"field":"$input.invitations","gte":1}]},"then":{"effect":"allow"}}`,
	)
}

// apiKeyTable: a person makes, reads, renames and ends their own keys. A key makes and changes none, itself included: a key that leaked could give
// itself a name nobody suspects.
func apiKeyTable() string {
	return table("api_key", `{"name":"keys","value":{"count":{"resource":"api_key","where":{"field":"actor_id","eq":{"ref":"$record.actor_id"}}}}}`,
		// a list a person can still read, and a bound on a loop
		deny("key-limit", does("create"), `{"field":"$input.keys","gte":100}`),
		// a key outlives the login that made it: ten minutes, as the module asks too
		deny("login-required", does("create", "activate"), `{"field":"$request.auth_age","gt":600}`),
		// a program may ask what it holds
		allow("own-read", does("get", "list"), ownKey),
		// in person: see above. The two states are all there are; they are named, or the save warns of a write allowed whatever the state
		allow("login-changes-own", does("update", "patch", "delete"), direct, byPerson, ownKey, `{"field":"$old.status","in":["pending","active"]}`),
		// from a login of the API: the session of a page has no scopes to bound a key by
		allow("person-mints", does("create"), byPerson, direct, `{"field":"$request.token","eq":"access"}`),
		// the second half of a mint: the key is shown once, to its person
		allow("person-activates", does("activate"), byPerson, direct, `{"field":"$request.token","eq":"access"}`, ownKey),
		// a revoke, a new password, the hourly prune
		allow("module-ends-keys", byModule, does("delete")),
	)
}

// clientTable: the applications that sign people in are the deploy's (WithOwnClient), register themselves, or are made by an owner, who says who may
// join through each. One that has to prove itself waits for a row of yours that lets somebody make its secret (clientSecretTable).
func clientTable() string {
	return table("oauth_client", `{"name":"live_client","value":{"count":{"resource":"oauth_client","where":{"field":"id","eq":{"ref":"$record.id"}}}}}`,
		// the client of the pages and a registration, the check of a consent, the prune of the unused
		allow("module-keeps-clients", byModule, does("create", "get", "delete")),
		// who may join, and through what; a program of theirs may look too
		allow("owners-read-clients", byOwner, does("get", "list")),
		// Only owners in person can create API clients under this table. A registration has source dynamic.
		`{"key":"people-find-assistants","when":{"all":[`+byPerson+`,`+direct+`,`+does("get", "list")+`,
   {"field":"$input.live_client","eq":1},{"field":"kind_ceiling","eq":"agent"},{"field":"token_endpoint_auth_method","eq":"none"},
   {"field":"pkce_required","eq":true},{"field":"trusted","eq":false},{"field":"actor_id","eq":null},
   {"any":[{"field":"source","eq":"static"},{"all":[{"field":"source","eq":"api"},{"field":"created_kind","eq":"person"},{"field":"created_via","eq":null}]}]}
  ]},"then":{"effect":"allow","fields":["name","client_id","redirect_uris","allowed_scopes"]}}`,
		// in person, for it opens the way in to others; and none that goes past the question of a consent, stands for a person or acts by itself. An application
		// that wants such a one has a row of its own for it, beside this
		allow("owners-make-clients", does("create"), inPerson, `{"field":"trusted","eq":false}`, `{"field":"pkce_required","eq":true}`, `{"field":"kind_ceiling","ne":"person"}`,
			`{"field":"resource","eq":null}`, `{"field":"actor_id","eq":null}`),
		// of any client, one of the deploy too: the pages of the application go through one
		`{"key":"owners-change-clients","when":{"all":[`+does("patch")+`,`+inPerson+`]},"then":{"effect":"allow","fields":["name","signup_mode"]}}`,
		// not of one of the deploy, whose addresses are its own word, nor of a trusted one: nobody is asked before that gets a code
		`{"key":"owners-change-addresses","when":{"all":[`+does("patch")+`,`+inPerson+`,{"field":"$old.source","ne":"static"},{"field":"$old.trusted","eq":false}]},"then":{"effect":"allow","fields":["redirect_uris","post_logout_redirect_uris","allowed_scopes"]}}`,
	)
}

// clientSecretTable has no rows. The client secrets start closed.
func clientSecretTable() string { return table("oauth_client_secret", "") }

// grantTable: a person gives, reads and withdraws their own consents.
func grantTable() string {
	return table("oauth_grant", `{"name":"user_cut","value":{"count":{"resource":"user","where":{"all":[{"field":"id","eq":{"ref":"$record.actor_id"}},{"any":[`+
		`{"all":[{"field":"credentials_changed_at","ne":null},{"field":"credentials_changed_at","gte":{"ref":"$record.updated_at"}}]},`+
		`{"all":[{"field":"factors_reset_at","ne":null},{"field":"factors_reset_at","gte":{"ref":"$record.updated_at"}}]}]}]}}}},`+
		`{"name":"added","value":{"count":{"resource":"oauth_client","where":{"all":[{"field":"client_id","eq":{"ref":"$record.client_id"}},`+
		`{"any":[{"field":"source","eq":"static"},{"all":[{"field":"source","eq":"api"},{"field":"created_kind","eq":"person"},{"field":"created_via","eq":null}]}]}]}}}}`,
		// the yes on the page of the consent
		allow("identity-writes-grant", byModule, does("create", "widen"), byPerson, ownKey),
		// the same yes to an application that acts as an assistant (kind_ceiling agent), where the deploy added it, or a person themselves whom the table of oauth_client
		// lets: one that made itself known, or that an agent or a program made, needs a row of yours. The delete is of the consent of before, when the application has changed and the person says yes again. No agent says
		// it for them: the person's own yes has nobody between
		allow("identity-writes-agent-grant", byModule, does("create", "widen", "delete"), `{"field":"$request.kind","eq":"agent"}`, noneBetween, ownKey, `{"field":"$input.added","gte":1}`),
		// the applications that have access
		allow("own-grants", does("get", "list"), byPerson, ownKey),
		// direct: no application ends the consent another one has
		allow("own-grants-end", does("delete"), byPerson, direct, ownKey),
		// the same from the page of the account
		allow("own-grants-end-by-identity", byModule, does("delete"), byPerson, ownKey),
		// Identity.RevokeGrant: nobody acts, which the three facts say together (each is true of no request that has an actor, and of no visitor's)
		allow("module-ends-grants", byModule, does("delete"), `{"field":"$request.kind","eq":"unknown"}`, `{"field":"$actor.present","eq":false}`, `{"field":"$request.anonymous","eq":false}`),
		// what a new password or a reset of the factors has ended already
		allow("module-ends-cut-grants", byModule, does("delete"), `{"field":"$input.user_cut","eq":1}`),
	)
}

// signingKeyTable: the keys that sign the tokens are the module's; nobody reads or writes one.
func signingKeyTable() string {
	return table("signing_key", "", allow("module-signs", byModule, does("create", "rotate", "retire"))) // the first key, and the rotation by the clock
}

// clientMetadataTable: the documents by which unknown applications name themselves are the module's cache.
func clientMetadataTable() string {
	return table("client_metadata", `{"name":"consents","value":{"count":{"resource":"oauth_grant","where":{"all":[{"field":"client_id","eq":{"ref":"$record.url"}},{"field":"revoked_at","eq":null}]}}}}`,
		// a fetch, a refresh, a failure
		allow("identity-writes-documents", byModule, does("create", "update", "patch")),
		// never one that a consent still stands on
		allow("identity-erases-documents", byModule, does("erase"), `{"field":"$input.consents","eq":0}`),
	)
}

// seed is the seed of the module: identitySeed and the tables above, those of the provider only with it (a table names a resource of the app).
func (m *Identity) seed() []byte {
	tables := []string{userTable(), apiKeyTable()}
	if m.provider() {
		tables = append(tables, clientTable(), clientSecretTable(), grantTable(), signingKeyTable(), clientMetadataTable())
	}
	return []byte(string(identitySeed[:len(identitySeed)-1]) + "," + strings.Join(tables, ",") + "]")
}
