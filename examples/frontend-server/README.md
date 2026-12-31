# A front end on a server of its own

The program of [docs/frontend.md](../../docs/frontend.md), which explains each step. `server.ts` signs a person in at a z0 app, keeps the tokens, and lists and adds
notes as that person. It needs Node 22.18 or later and `@agentum-cloud/z0-sdk`, nothing else.

| File | What it is |
|---|---|
| `server.ts` | the front end: sign-in, sessions, two calls of the API, sign-out |
| `app.go` | the app behind it: one resource, and `contrib/identity` as the provider. It starts closed: an owner opens the notes and makes the client |
| `frontend_test.go` | runs the two together and plays the browser |

## Use it with your app

An owner of the app does the first two, signed in there (`POST /auth/login`).

1. Put in force who may use your resources, and a row more in two rules of the module, which let nobody make a client that skips the consent, or a secret: [the guide](../../docs/frontend.md#1-tell-the-app-about-the-client) has them.
2. Send `POST /oauth_clients` with the client, your own addresses in it. Its scopes are those of the operations you call. The answer has its `client_id` and its `id`. Send `POST /oauth_client_secrets` with
   `{"oauth_client_id": "<the id>"}`. The answer shows the secret once.
3. Copy `server.ts`, `package.json` and `tsconfig.json`, and run:

```sh
pnpm install
curl -f -H "Authorization: Bearer $TOKEN" https://api.example.com/openapi.json -o openapi.json
pnpm run types && pnpm run typecheck
API_URL=https://api.example.com FRONTEND_URL=https://app.example.com CLIENT_ID=... CLIENT_SECRET=... node server.ts
```

It listens on `127.0.0.1:3000` (`HOST` and `PORT` change that); a proxy with HTTPS goes in front. `API_URL` is the issuer, so the app is at the root of its host.
On your own machine use `FRONTEND_URL=http://localhost:3000` in Chrome or Firefox: Safari keeps no `Secure` cookie without HTTPS, and the sign-in ends at "the form is not valid: go back and
try again".

## The test

`go test .` needs PostgreSQL (`Z0_TEST_PG`), Node, and the packages of `contrib/ui/web` (`pnpm install --frozen-lockfile` there). With no Node or no packages it is
skipped, unless `Z0_WEB=1`.
