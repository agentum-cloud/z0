# Your own front end

An application can serve z0 UI, your own pages, both or neither. The API applies the same rules to each.

[`contrib/ui`](ui.md) is a module: it draws every list, record and form. `/_explorer` is for developers: `z0.WithoutExplorer()` leaves it out.

## Which shape

| Shape | What it needs | Today |
|---|---|---|
| **A server of the front end in the middle**: Next.js, TanStack Start and the like, or a small Node server | A confidential client. That server keeps the tokens and calls the API; the API may be on any host | Works, and is the one we recommend: below |
| A mobile or desktop app | A public client, and code with PKCE in the system's browser ([RFC 8252](https://www.rfc-editor.org/rfc/rfc8252)) | Works: [identity.md](identity.md#the-authorization-server) |
| Pages the app itself serves: z0 UI, with [pages of your own](ui.md#a-page-of-your-own) or none, or your bundle in a plugin (`z0.Plugin.Pages`) | `id.Session()` of `contrib/identity` | Works, with a cookie read under their prefix alone (`/app/api`) ([identity.md](identity.md#the-pages-of-your-application-z0-ui)) |
| A page on the origin of the API, behind a proxy | A proxy that sends a path such as `/api` to z0; an address of its own for the sign-in pages, which are at the root of the issuer's host; a public client with PKCE | The calls work, with the token in the page, where an injected script can read it. The sign-in was not run in this form. No session cookie |
| A page on another origin that calls the API itself | CORS on the API | **Does not work.** z0 answers no CORS for the API, and `Z0_TRUSTED_ORIGINS` lifts only z0's own check of a write. Use the first shape |

[RFC 10017](https://www.rfc-editor.org/rfc/rfc10017), OAuth for browser-based apps, ranks a server in the middle above tokens in the page. For business apps and personal data it
strongly recommends the first (§6.1.4.3) and does not recommend the second (§6.3.4.3).

Behind a prefix, tell z0 what the proxy does. If it removes the prefix, use `z0.WithBasePath("/api")`. If it keeps it, wrap the app in
`http.StripPrefix`. Either way the links in the answers are right, and [the SDK](../contrib/ui/web/packages/sdk/README.md) follows them.

## The server in the middle

[`examples/frontend-server`](../examples/frontend-server/README.md) is the whole program: one TypeScript file, Node and the SDK. The code below is parts of
it, and a test runs it against a real app, sign-in included. In a framework the steps are the same: `/login` and `/callback` are two route
handlers, and the API is called in the code that runs on the server. We have not run them in a framework.

### 1. Tell the app about the client

An owner makes it, signed in at the app, with `POST /oauth_clients`:

```json
{"name": "Notes",
 "redirect_uris": ["http://localhost:3000/callback"],
 "post_logout_redirect_uris": ["http://localhost:3000/"],
 "allowed_scopes": "openid offline_access notes:list notes:create",
 "token_endpoint_auth_method": "client_secret_basic",
 "kind_ceiling": "person", "trusted": true, "signup_mode": "closed"}
```

The answer has the `client_id`, for `CLIENT_ID` below, and the record's `id`. `POST /oauth_client_secrets` with `{"oauth_client_id": "<the id>"}` makes the secret, shown once. Keep it where the front end's server reads its secrets.

`trusted` skips consent. Use it only for your own front end. The owner first puts two changes in force.

- In `oauth_client`, replace `owners-make-clients`, `owners-change-clients` and `owners-change-addresses` with the row below. Keep the other rows.
- In `oauth_client_secret`, add the same row with the actions `create`, `activate` and `regenerate`.

```json
{"key": "owners-keep-clients", "then": {"effect": "allow"}, "when": {"all": [
  {"field": "$request.action", "in": ["get", "list", "create", "patch"]}, {"field": "$request.kind", "eq": "person"},
  {"field": "$actor.owner", "eq": true}]}}
```

### 2. Sign in

Authorization code with PKCE. `state` ties the answer to the browser that asked; the verifier and the state wait in a short cookie.

```ts
function signIn(response: ServerResponse): void {
  const state = random()
  const verifier = random()
  const url = new URL(provider.authorization_endpoint)
  url.search = new URLSearchParams({
    response_type: 'code',
    client_id: env('CLIENT_ID'),
    redirect_uri: `${FRONTEND}/callback`,
    scope: SCOPE,
    state,
    code_challenge: createHash('sha256').update(verifier).digest('base64url'),
    code_challenge_method: 'S256',
  }).toString()
  redirect(response, url.href, loginCookie(`${state}.${verifier}`))
}

async function callback(request: IncomingMessage, response: ServerResponse, query: URLSearchParams): Promise<void> {
  const [state, verifier] = readCookie(request, LOGIN_COOKIE).split('.')
  // The answer belongs to the sign-in this browser began, and comes from this provider.
  const ours = state && verifier && query.get('state') === state && query.get('iss') === provider.issuer
  const code = ours && query.get('code')
  const tokens = code ? await redeem({ grant_type: 'authorization_code', code, redirect_uri: `${FRONTEND}/callback`, code_verifier: verifier }) : undefined
  response.setHeader('Set-Cookie', loginCookie('')) // the state is for one answer, a good one or not
  if (!tokens?.refresh_token || !tokens.id_token) return page(response, 400, '<p>You are not signed in. <a href="/login">Try again</a></p>')

  const id = random() // a new one at each sign-in, so an id somebody planted is worth nothing
  const session: Session = { csrf: random(), access: '', expires: 0, refresh: '', idToken: '', refreshing: undefined }
  keep(session, tokens)
  sessions.set(id, session)
  setTimeout(() => void end(id), SESSION_SECONDS * 1000).unref()
  // A page that opens the next one, not a redirect: a redirect here is still the other site's navigation, and the browser would send no Strict cookie.
  response.setHeader('Set-Cookie', [sessionCookie(id), loginCookie('')])
  page(response, 200, '<meta http-equiv="refresh" content="0;url=/"><p><a href="/">Go on</a></p>')
}
```

The browser holds only this cookie, `Secure`, `HttpOnly`, `SameSite=Strict` and with no `Domain` (§6.1.3.2). The tokens stay on the server, and
every answer is `Cache-Control: no-store`. With `Strict`, a person who follows a link from another site sees the sign-in link first; one click
brings them back, to the session they have: `/login` starts no second one.

### 3. Call the API as the person

```ts
function connect(access: string): Hypermedia {
  return createHypermedia(
    createTransport({
      baseUrl: API,
      fetch: (input, init) => {
        const request = new Request(input, init)
        request.headers.set('Authorization', `Bearer ${access}`)
        return fetch(request, { signal: AbortSignal.timeout(10_000) })
      },
    }),
  )
}
```

z0 judges each call as that person, and an answer lists the changes they may make now. Draw a button only for a control that is there.

### 4. Refresh, one at a time

A refresh token works once, so two requests that refresh together would end the session.

```ts
async function accessToken(id: string, session: Session): Promise<string | undefined> {
  if (Date.now() > session.expires - 30_000) {
    // One refresh at a time: a refresh token works once, and the requests of one page come together.
    session.refreshing ??= redeem({ grant_type: 'refresh_token', refresh_token: session.refresh })
      .then((tokens) => {
        if (tokens) keep(session, tokens)
        else sessions.delete(id)
      })
      .finally(() => {
        session.refreshing = undefined
      })
    await session.refreshing
  }
  return sessions.has(id) ? session.access : undefined
}
```

### 5. Guard your own forms

Your server has a cookie, so it needs its own defence against cross-site requests (§6.1.3.3); z0 sees only your server. Each form carries a token of
the session, and a write without it is refused:

```ts
function genuine(form: URLSearchParams, session: Session): boolean {
  const sent = Buffer.from(form.get('csrf') ?? '')
  const want = Buffer.from(session.csrf)
  return sent.length === want.length && timingSafeEqual(sent, want)
}
```

### 6. Sign out in both places

End the session, revoke its refresh token (which ends the access tokens made from it), then send the person to the app, which has a session of its own:

```ts
async function signOut(response: ServerResponse, id: string, session: Session): Promise<void> {
  await end(id)
  const url = new URL(provider.end_session_endpoint) // the provider has a session of its own: left alive, the next sign-in asks for no password
  url.search = new URLSearchParams({ id_token_hint: session.idToken, post_logout_redirect_uri: `${FRONTEND}/` }).toString()
  redirect(response, url.href, sessionCookie(''))
}
```

### Before you serve anyone

Use HTTPS. On your own machine use Chrome or Firefox: Safari keeps no `Secure` cookie from `http://localhost`, and the sign-in ends at "the form is not valid".

The example keeps its sessions in memory: a restart signs everybody out, and two instances need a store they share. Your server is one client at one address, so raise the setting `identity.revoke.rate` (100 in 15 minutes) for many sign-outs.

## Types

`openapi-typescript` makes them from the app's `/openapi.json` ([how](../contrib/ui/web/packages/sdk/README.md#make-the-types)). Make them again when the app's schema changes:

- a new optional field changes nothing until you use it;
- a new required field stops the compiler where you create the record;
- a field that is gone stops it where you read it.

The app and the front end are deployed apart, so for a while an old front end meets a new app. Add a field as optional, or with a default, and
remove one only when no front end uses it.

## What not to do

- **No token in `localStorage`.** Any script in the page can read it (RFC 10017 §8.5).
- **No `SameSite=None`.** It sends the cookie along with requests that other sites make, and Safari blocks third-party cookies anyway.
- **No CORS with credentials** on the API. z0 does not need it in any shape above.
