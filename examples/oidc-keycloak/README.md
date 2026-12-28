# oidc-keycloak: a z0 app whose tokens come from Keycloak

A z0 app with two resources, `Order` and `Membership`, behind a real Keycloak (26.8.2, pinned in `compose.yaml`) through `contrib/identity/oidc`. It shows:

- `oidc.New(ctx, issuer)` as the `Verifier` of `z0.WithAuth`: the app trusts the signature, the issuer and the expiry of Keycloak's tokens, and z0 checks the audience.
- The org is data, not a claim: a `Membership` (user_id, org) says who belongs to which org, and the rule of `order` that
  `e2e.sh` puts in force counts it. A member reads with `orders:read` and writes with `orders:write`, and only the orders of their org; anything else is a
  403 `forbidden`. A token holds the catalogue names (`orders:create`, `memberships:read`, ...) as default scopes; `orders:write` is the one
  scope the realm maps to a role, and the rows test it. The owner (the user id the `membership` table names, alice)
  writes the memberships through the API. Copying a claim of the IdP (here the `org_id` claim, from the user attribute `org`) into
  memberships is the app's job: no row reads a token's claims.
- The same rows through `/mcp`: the tool call of an agent carries the caller's actor and principal.

It is a module of its own (`replace` lines point at this checkout), so z0 itself imports no JOSE library. `main.go` is the
whole app; `main_test.go` runs the rows with a verifier in place of Keycloak.

## Run it

Needs docker (OrbStack or Docker Desktop), Go, curl and python3. Keycloak is on `127.0.0.1:8180`, the app on `127.0.0.1:8181`.

```bash
docker compose -p z0-keycloak-example up -d      # Keycloak, with realm.json imported (about 10 s)
Z0_OWNER=00000000-0000-4000-8000-0000000a11ce go run . # alice owns it; on 127.0.0.1:8181; the app, on the PostgreSQL of DATABASE_URL; Z0_LISTEN and Z0_RESOURCE move it
docker compose -p z0-keycloak-example down -v    # when done
```

**The app starts closed**: a request with a good token is a 403 until an owner has put rules in force. Alice is the owner, by the `sub` of her token (`Z0_OWNER`). `owner_opens` in `e2e.sh` is what she sends: for each resource
a decision, a version of it, and the version in force ([docs/policy.md](../../docs/policy.md)). She asks Keycloak for the scopes of that, `decisions:create` and its like, which are optional ones of `z0-cli` with no role mapping: whoever asks
has them, and z0's first rules admit the owner alone.

`./e2e.sh` does all of it (start, the rules, the memberships, 44 checks, tear down, also on a failure) and prints PASS or FAIL per line; it takes about a minute, part of it
the wait for an expired token. `APP_PORT=8282 ./e2e.sh` serves the app elsewhere (the port is the audience in the tokens: the script passes it to
the realm as `Z0_RESOURCE`).

The realm `z0` has users `alice` and `bob` (password: their name; org `acme`) and `carol` (org `beta`), with fixed ids (`realm.json`), so
`Z0_OWNER` can name alice as the owner. All can read; alice and carol can write, bob cannot. A fresh app has no memberships: as alice, add
them first (`e2e.sh` does), e.g. `curl -s -X POST localhost:8181/memberships -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d '{"user_id":"00000000-0000-4000-8000-0000000a11ce","org":"acme"}'`.

## A token by hand

```bash
TOKEN=$(curl -s -d grant_type=password -d client_id=z0-cli -d username=alice -d password=alice \
  --data-urlencode 'scope=orders:read orders:write' http://localhost:8180/realms/z0/protocol/openid-connect/token | python3 -c 'import sys,json; print(json.load(sys.stdin)["access_token"])')
curl -s -X POST localhost:8181/orders -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d '{"number":"A-1","org":"acme"}'
curl -s localhost:8181/orders -H "Authorization: Bearer $TOKEN"
curl -si localhost:8181/orders | head -4     # no token: 401 and the address of the metadata document
```

`orders:read` and `orders:write` are optional client scopes: a token has one only when it asks (`scope=`) and the user has the matching realm role
(`realm.json`: a role scope mapping per scope). Asking for both as `bob` gives `orders:read` only. The other names of the catalogue (`orders:list`, `orders:create`,
`orders:update`, `orders:patch`, `orders:delete`, `orders:restore`, and the seven `memberships:*`) are default client scopes with no role mapping: every token of `z0-cli` and `z0-short` and of a dynamically registered client holds them (`z0-other` holds `basic` only).
The verifier names no login client (`oidc.WithLoginClient`), so every token is held to its scopes; `z0-cli` serves the CLI and MCP and must never be named the login client.

## What was checked in a real token

Read from the tokens of the run in `e2e.sh`: the JWT header has `"typ": "JWT"`; `iss` is `http://localhost:8180/realms/z0`; `aud` is the two addresses
(`http://localhost:8181` and `http://localhost:8181/mcp`, from the audience mappers of the client scope `z0-api`); `scope` is `orders:read orders:write` and the default catalogue names
(the order is Keycloak's); `org_id` is the user attribute `org`; `sub` is the user's UUID, which becomes `created_by`.
`sub` comes from the built-in client scope `basic`, and a `realm.json` that lists its own `clientScopes` gets none of the built-in ones: this realm defines
`basic`, `profile` and `email` itself, or its tokens have no `sub` and z0 refuses them.

## A real MCP client

Keycloak serves the authorization server metadata (RFC 8414) at `/.well-known/oauth-authorization-server/realms/z0`, and the realm's discovery document lists
`S256` and a `registration_endpoint`. Anonymous dynamic client registration is refused by Keycloak's default policy for a request that does not come from a trusted host
(403, seen from the Docker bridge); `realm.json` lets any host register (see Dev only), and a registration of a client with a `localhost` redirect then answers 201 and the client gets the
scope `z0-api` (the audiences and `org_id`) and the catalogue names as defaults, and `orders:read` and `orders:write` as optional.

Not run: an MCP client (for Claude Code, `claude mcp add --transport http z0 http://localhost:8181/mcp`) doing the whole browser login. What `e2e.sh` runs is the
resource side: `/mcp` answers 401 with `resource_metadata` and, with a token, `initialize` and a `run` tool call whose record has `created_by` = the token's `sub`.
A client that takes a client id and a localhost redirect can use `z0-cli` (public client, standard flow with PKCE S256).

## Dev only

**Never copy this realm to one with real users.** `start-dev` and `http` (the realm has `sslRequired: none`), the admin console `admin`/`admin` on
`127.0.0.1:8180`, the password grant on `z0-cli`, `z0-short` and `z0-other` (a script gets tokens without a browser), users whose password is their name, and
nothing kept on disk.
`realm.json` also replaces Keycloak's anonymous client registration policies by one: any host may register a client, with `localhost` redirect URIs only, and a client
registered this way has no consent screen, full scope and the password grant, and there is no limit on their number. That is what lets an MCP client register itself in a
demo; a realm with real users keeps Keycloak's defaults.
The catalogue names are default client scopes with no role mapping, so z0's scope check narrows nothing here: the permission rows are the one gate.
A real realm maps each name to a role, so that a token holds only the scopes its user was granted (RFC 6749 §3.3).
`z0-short` has a token that lives 5 seconds, and `z0-other` a token for the audience `account`: the two are there for the checks of an expired token and a
wrong audience.
