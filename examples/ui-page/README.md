# ui-page: a page of your own in z0 UI

The app of a bicycle shop. z0 draws the list, the record and the form of a repair; the shop has written one page itself, a board of the repairs by status. A card is moved by the
actions its record offers to whoever looks at it, so the board has no rule in it: whoever may finish a repair sees "Finish", and nobody else does. Who may not list the repairs has
no board in the menu and none at its address.

| File | What it is |
|---|---|
| `main.go` | the app: `ui.Page` names the board and who has it, `ui.Bundle` gives the build |
| `z0/schema/repair.go` | what a repair is and what can happen to it. Who may do it is data, which an owner chooses |
| `web/src/board.tsx` | the board, about 120 lines of React |
| `web/src/main.tsx`, `web/vite.config.ts` | the start of the interface, and its build |
| `dev.go` | a trial login with no password, for your own machine. In an app of your own the sign-in is [`contrib/identity`](../../docs/identity.md) |

[docs/ui.md](../../docs/ui.md#a-page-of-your-own) is the guide.

## Run it

You need Go 1.27, PostgreSQL 18, Node 26 and pnpm. In a clone of z0, build the board first, with the packages of this checkout; do it again after a change of the page:

```sh
cd contrib/ui/web
pnpm install --frozen-lockfile
pnpm run consumer --write
```

Then, in this folder:

```sh
createdb shop
export DATABASE_URL=postgres://localhost/shop DEV_LOGIN=1 Z0_OWNER=ann
go run . ddl | psql "$DATABASE_URL"
go run .
```

Open <http://localhost:8080/app> in Chrome or Firefox (Safari keeps no `Secure` cookie from `http://localhost`), and choose Ann.

**It is closed**, and there is no board: nobody may use the repairs until an owner has chosen who may do what. Ann is the owner (`Z0_OWNER`). Press "Choose who may use them", pick "Everybody together", press "Next: read the rule", and then
"Put in force…". Now "Board" is in the menu. Sign out, be Ben, and take a bike in with "New repair": he moves no card. The rule gives the steps to the owner alone. Open the repair to read why Ben cannot start it. Sign out, and be Ann, who does.

In the tests Ann puts another rule in force, one that somebody wrote for this shop: Ben starts a repair and hands the bike over, Ann alone finishes one, and Kim, who is in no line of it, has no board.

## Make your own, from an empty folder

The app first, as [Learn z0 with one small app](../../docs/start.md) does it:

```sh
go run github.com/agentum-cloud/z0/cmd/z0@latest init shop
cd shop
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
cd .. && docker compose up --build --force-recreate
```

Commit `web/dist` with the sources, and whoever works on the Go side alone needs no Node; or leave it out of git, as this example does, with one file in it so that `go build` finds the folder.
After a change of the page, build and start again.

## The tests

`go test .` needs PostgreSQL (`Z0_TEST_PG`), no Node and no build. The browser tests of the board are in `contrib/ui/web/e2e/board.spec.ts`: `bin/check --web-e2e` builds the board, with the
packages as npm will have them, and runs them.
