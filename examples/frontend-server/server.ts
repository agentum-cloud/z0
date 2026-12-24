// A front end of its own in front of a z0 app, on a server of its own (docs/frontend.md). The app signs the person in (authorization code with
// PKCE), this server keeps the tokens and calls the API with them, and the browser holds one cookie that is worth nothing anywhere else.
//
// Run by Node 22.18 or later as it is: node server.ts
import { createHash, randomBytes, timingSafeEqual } from 'node:crypto'
import { type IncomingMessage, type ServerResponse, createServer } from 'node:http'
import { type Failure, type Hypermedia, createHypermedia, createTransport, isWrite, newDraft } from '@agentum-cloud/z0-sdk'
import type { components } from './api.d.ts' // pnpm run types

type Note = components['schemas']['note']

const API = env('API_URL') // the app, which is its own issuer: https://api.example.com
const FRONTEND = env('FRONTEND_URL') // the origin people open, as the client's record has it: https://app.example.com
const BASIC = `Basic ${Buffer.from(`${encodeURIComponent(env('CLIENT_ID'))}:${encodeURIComponent(env('CLIENT_SECRET'))}`).toString('base64')}`
const SCOPE = 'openid offline_access notes:list notes:create' // what this front end does, and no more
const SESSION_SECONDS = 12 * 60 * 60

function env(name: string): string {
  const value = process.env[name]
  if (!value) throw new Error(`set ${name}`)
  return value
}

// ---- the provider ----

interface Provider {
  readonly issuer: string
  readonly authorization_endpoint: string
  readonly token_endpoint: string
  readonly revocation_endpoint: string
  readonly end_session_endpoint: string
}

interface Tokens {
  readonly access_token: string
  readonly expires_in: number
  readonly refresh_token?: string
  readonly id_token?: string
}

const discovery = await fetch(`${API}/.well-known/openid-configuration`, { redirect: 'error' })
if (!discovery.ok) throw new Error(`${API} has no discovery document: ${discovery.status}`)
const provider = (await discovery.json()) as Provider
if (provider.issuer !== API) throw new Error(`the issuer is ${provider.issuer}, not ${API}`)

/** A form to the provider, with the secret of this client: it never goes to a browser. */
function post(url: string, form: Record<string, string>): Promise<Response> {
  return fetch(url, { method: 'POST', headers: { Authorization: BASIC }, body: new URLSearchParams(form), redirect: 'error', signal: AbortSignal.timeout(10_000) })
}

/** Tokens for a code or a refresh token; undefined when it is spent, too old or withdrawn. */
async function redeem(form: Record<string, string>): Promise<Tokens | undefined> {
  const response = await post(provider.token_endpoint, form)
  if (response.status === 400) return undefined
  if (!response.ok) throw new Error(`the token endpoint answered ${response.status}`)
  return (await response.json()) as Tokens
}

// ---- the sessions ----

interface Session {
  readonly csrf: string
  access: string
  expires: number
  refresh: string
  idToken: string // a hint for the sign-out, not checked: check it (OpenID Connect Core 3.1.3.7) before you read a claim of it
  refreshing: Promise<void> | undefined
}

// In the memory of one process, so a restart signs everybody out; two instances need a store they share, with the tokens encrypted.
const sessions = new Map<string, Session>()

function keep(session: Session, tokens: Tokens): void {
  session.access = tokens.access_token
  session.expires = Date.now() + tokens.expires_in * 1000
  session.refresh = tokens.refresh_token ?? session.refresh
  session.idToken = tokens.id_token ?? session.idToken
}

/** An access token that is still good; undefined when the sign-in has ended. */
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

/** Ends a session here and its tokens at the provider: a refresh token takes every token made from it along. */
async function end(id: string): Promise<void> {
  const session = sessions.get(id)
  sessions.delete(id)
  if (!session) return
  try {
    const response = await post(provider.revocation_endpoint, { token: session.refresh })
    if (!response.ok) throw new Error(`the revocation endpoint answered ${response.status}`)
  } catch (error) {
    console.error('a session has ended here, and its tokens may live on:', error)
  }
}

// ---- sign-in and sign-out ----

const LOGIN_COOKIE = '__Host-login'
const SESSION_COOKIE = '__Host-session'

const random = (): string => randomBytes(32).toString('base64url')

/** A cookie no script reads and no other host sets or gets. An empty value ends it. */
function cookie(name: string, value: string, seconds: number, sameSite: 'Strict' | 'Lax'): string {
  return `${name}=${value}; Path=/; Secure; HttpOnly; SameSite=${sameSite}; Max-Age=${value === '' ? 0 : seconds}`
}
const loginCookie = (value: string): string => cookie(LOGIN_COOKIE, value, 600, 'Lax') // the callback comes from another site: Strict would leave it out
const sessionCookie = (value: string): string => cookie(SESSION_COOKIE, value, SESSION_SECONDS, 'Strict')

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

async function signOut(response: ServerResponse, id: string, session: Session): Promise<void> {
  await end(id)
  const url = new URL(provider.end_session_endpoint) // the provider has a session of its own: left alive, the next sign-in asks for no password
  url.search = new URLSearchParams({ id_token_hint: session.idToken, post_logout_redirect_uri: `${FRONTEND}/` }).toString()
  redirect(response, url.href, sessionCookie(''))
}

// ---- the API ----

/** The client of the API for one person. */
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

async function showNotes(response: ServerResponse, id: string, session: Session, z0: Hypermedia): Promise<void> {
  const notes = await z0.list<Note>('/notes')
  if (!notes.ok) return refused(response, id, notes)
  const items = notes.data.items.map((note) => `<li>${html(note.text ?? '(hidden)')}</li>`).join('')
  const csrf = `<input type="hidden" name="csrf" value="${session.csrf}">`
  // The API says what this person may do now: with no control, no form.
  const form = notes.data.controls.create ? `<form method="post" action="/notes">${csrf}<input name="text" aria-label="Note" required><button>Add</button></form>` : ''
  page(response, 200, `<ul>${items}</ul>${form}<form method="post" action="/logout">${csrf}<button>Sign out</button></form>`)
}

async function addNote(response: ServerResponse, id: string, z0: Hypermedia, text: string): Promise<void> {
  const notes = await z0.list<Note>('/notes', { pages: 1 })
  if (!notes.ok) return refused(response, id, notes)
  const create = notes.data.controls.create
  if (!create || !isWrite(create)) return page(response, 403, '<p>You may not add a note now. <a href="/">Back</a></p>')
  const note: components['schemas']['note_create'] = { text }
  const made = await z0.run<Note>(create, note, newDraft())
  if (!made.ok) return refused(response, id, made)
  redirect(response, '/')
}

/** What the API refused, in its words. A 401 ends the session here: the person, or an administrator, ended the sign-in. A page of something in front of the API does not. */
async function refused(response: ServerResponse, id: string, failure: Failure): Promise<void> {
  if (failure.kind === 'unauthorized' && failure.status === 401) {
    await end(id)
    return signedOut(response)
  }
  page(response, failure.status < 400 ? 502 : failure.status, `<p>${html(failure.problem.detail ?? failure.problem.title)}. <a href="/">Back</a></p>`)
}

// ---- the pages ----

const headers = {
  'Cache-Control': 'no-store',
  // form-action holds the provider too: the answer to the sign-out form is a redirect to it
  'Content-Security-Policy': `default-src 'none'; form-action 'self' ${new URL(provider.end_session_endpoint).origin}; base-uri 'none'; frame-ancestors 'none'`,
  'Referrer-Policy': 'no-referrer',
  'X-Content-Type-Options': 'nosniff',
}

function page(response: ServerResponse, status: number, body: string): void {
  response.writeHead(status, { ...headers, 'Content-Type': 'text/html; charset=utf-8' }).end(`<!doctype html><html lang="en"><title>Notes</title><h1>Notes</h1>${body}</html>`)
}

function redirect(response: ServerResponse, location: string, setCookie: string[] | string = []): void {
  response.writeHead(303, { ...headers, Location: location, 'Set-Cookie': setCookie }).end()
}

function signedOut(response: ServerResponse): void {
  page(response, 200, '<p><a href="/login">Sign in</a></p>') // a link, not a redirect: a token the API keeps refusing would go round for ever
}

function html(text: string): string {
  return text.replace(/[&<>"']/g, (c) => `&#${c.charCodeAt(0)};`)
}

function readCookie(request: IncomingMessage, name: string): string {
  const pair = request.headers.cookie?.split('; ').find((c) => c.startsWith(`${name}=`))
  return pair?.slice(name.length + 1) ?? ''
}

/** The form of a request; an empty one when it is over 16 KiB. */
async function readForm(request: IncomingMessage): Promise<URLSearchParams> {
  let body = ''
  for await (const chunk of request.setEncoding('utf8')) {
    body += chunk
    if (body.length > 16_384) return new URLSearchParams()
  }
  return new URLSearchParams(body)
}

/** Says the form is one this server drew for this session: another site can post here with the person's cookie, but cannot read the token. */
function genuine(form: URLSearchParams, session: Session): boolean {
  const sent = Buffer.from(form.get('csrf') ?? '')
  const want = Buffer.from(session.csrf)
  return sent.length === want.length && timingSafeEqual(sent, want)
}

async function handle(request: IncomingMessage, response: ServerResponse): Promise<void> {
  const url = new URL(request.url ?? '/', FRONTEND)
  const route = `${request.method} ${url.pathname}`
  // Signed in already: a second session would stay alive after the sign-out of the first (a link from another site opens a page without the Strict cookie).
  if (route === 'GET /login') return sessions.has(readCookie(request, SESSION_COOKIE)) ? redirect(response, '/') : signIn(response)
  if (route === 'GET /callback') return callback(request, response, url.searchParams)
  if (!['GET /', 'POST /notes', 'POST /logout'].includes(route)) return page(response, 404, '<p>There is no such page. <a href="/">Notes</a></p>')

  const id = readCookie(request, SESSION_COOKIE)
  const session = sessions.get(id)
  if (!session) return signedOut(response)
  const form = request.method === 'POST' ? await readForm(request) : undefined
  if (form && !genuine(form, session)) return page(response, 403, '<p>This form is not valid any more. <a href="/">Back</a></p>')
  if (route === 'POST /logout') return signOut(response, id, session)

  const access = await accessToken(id, session)
  if (access === undefined) return signedOut(response)
  const z0 = connect(access)
  if (form) return addNote(response, id, z0, form.get('text') ?? '')
  return showNotes(response, id, session, z0)
}

const server = createServer((request, response) => {
  handle(request, response).catch((error: unknown) => {
    console.error(error) // the reason goes to the log, not to the browser
    if (!response.headersSent) page(response, 502, '<p>That did not work. <a href="/">Try again</a></p>')
  })
})
// This machine alone, unless HOST says otherwise: put a proxy that speaks HTTPS in front.
server.listen(Number(process.env.PORT ?? 3000), process.env.HOST ?? '127.0.0.1', () => console.log(`the front end listens for ${FRONTEND}`))
