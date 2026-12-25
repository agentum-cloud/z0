# ui-page: a page of your own in z0 UI

The app of a bicycle shop. z0 draws the list, the record and the form of a repair; the shop has written one page itself, a board of the repairs by status. A card is moved by the
actions its record offers to whoever looks at it, so the board has no rule in it: Ann, the mechanic, sees "Finish", and Ben, at the front desk, does not. Kim, who has no rule about repairs, has
no board in the menu and none at its address.

| File | What it is |
|---|---|
| `main.go` | the app: `ui.Page` names the board and who has it, `ui.Bundle` gives the build |
| `z0/schema/repair.go`, `policy/seed.json` | what a repair is and what can happen to it, and who may do it |
| `web/src/board.tsx` | the board, about 140 lines of React |
| `web/src/main.tsx`, `web/vite.config.ts` | the start of the interface, and its build |
| `dev.go` | a trial login with no password, for your own machine. In an app of your own the sign-in is [`contrib/identity`](../../docs/identity.md) |

[docs/ui.md](../../docs/ui.md#a-page-of-your-own) is the guide.

## Run it

You need Go 1.27 and PostgreSQL 18. The build of the board is in the repository, so Node is not needed until you change it.

```sh
createdb shop
export DATABASE_URL=postgres://localhost/shop DEV_LOGIN=1 Z0_OWNER=ann
go run . ddl | psql "$DATABASE_URL"
go run .
```

Open <http://localhost:8080/app> in Chrome or Firefox (Safari keeps no `Secure` cookie from `http://localhost`), choose Ben, and take a bike in with "New repair". Sign out, and be Ann.

## Make your own, from an empty folder

The app first, as [Learn z0 with one small app](../../docs/start.md) does it:

```sh
mkdir shop && cd shop
go mod init example.com/shop
go get -tool github.com/agentum-cloud/z0/cmd/z0
go tool z0 init
go get github.com/agentum-cloud/z0/contrib/ui
```

Then the page. You need Node 22 and pnpm:

```sh
mkdir -p web/src && cd web
pnpm init
pnpm pkg set type=module scripts.build="tsc && vite build"
pnpm add @agentum-cloud/z0-ui react react-dom
pnpm add -D vite tailwindcss @tailwindcss/vite @vitejs/plugin-react typescript@5 @types/react @types/react-dom
```

Take four files from here into `web`: `tsconfig.json`, `vite.config.ts`, `src/main.tsx` and `src/board.tsx`, and write your own page in the place of the board. Build it, and name it in `main.go` as this
one does:

```sh
pnpm run build
cd .. && go mod tidy && go run .
```

Commit `web/dist` with the sources, and whoever works on the Go side alone needs no Node; or leave it out of git and build it before `go build`. After a change of the page, build and start again.

## The tests

`go test .` needs PostgreSQL (`Z0_TEST_PG`) and no Node. The browser tests of the board are in `contrib/ui/web/e2e/board.spec.ts`, and `bin/check --web-e2e` runs them.
`web/dist` is written by `pnpm run build` in `contrib/ui/web`, with the packages as npm will have them, and `bin/check --web` fails when it is not the build of the sources.
