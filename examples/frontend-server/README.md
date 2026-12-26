# A front end on a server of its own

The program of [docs/frontend.md](../../docs/frontend.md), which explains each step. `server.ts` signs a person in at a z0 app, keeps the tokens, and lists and adds
notes as that person. It needs Node 22.18 or later and `@agentum-cloud/z0-sdk`, nothing else.

| File | What it is |
|---|---|
| `server.ts` | the front end: sign-in, sessions, two calls of the API, sign-out |
| `app.go`, `seed.json` | the app behind it: one resource, `contrib/identity` as the provider, the client `web` as first data, and two rows for the person who makes its secret |
| `frontend_test.go` | runs the two together and plays the browser |

## Use it with your app

1. Declare the client in your seed, as `seed.json` does, with your own addresses. Its scopes are those of the operations you call.
2. Give one person the rows `admin-keeps-clients` and `admin-makes-secrets` of `seed.json` (put their id there): they extend the tables of the module, which let nobody do it. The row on the client matters: who may not
   get a client cannot make its secret. Signed in at the app (`POST /auth/login`), they send `POST /oauth_client_secrets` with
   `{"oauth_client_id": "<the id of the client's record>"}`. The answer shows the secret once.
3. Copy `server.ts`, `package.json` and `tsconfig.json`, and run:

```sh
pnpm install
curl -f -H "Authorization: Bearer $TOKEN" https://api.example.com/openapi.json -o openapi.json
pnpm run types && pnpm run typecheck
API_URL=https://api.example.com FRONTEND_URL=https://app.example.com CLIENT_ID=web CLIENT_SECRET=... node server.ts
```

It listens on `127.0.0.1:3000` (`HOST` and `PORT` change that); a proxy with HTTPS goes in front. `API_URL` is the issuer, so the app is at the root of its host.
On your own machine use `FRONTEND_URL=http://localhost:3000` in Chrome or Firefox: Safari keeps no `Secure` cookie without HTTPS, and the sign-in ends at "the form is not valid: go back and
try again".

## The test

`go test .` needs PostgreSQL (`Z0_TEST_PG`), Node, and the packages of `contrib/ui/web` (`pnpm install --frozen-lockfile` there). With no Node or no packages it is
skipped, unless `Z0_WEB=1`.
