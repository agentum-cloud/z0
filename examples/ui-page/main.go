// Command ui-page is the app of a bicycle shop. It has one resource, the repairs, and one page of its own in z0 UI: a board of them by status, whose
// React is in web/src/board.tsx. Everything else on the screen is z0's.
package main

import (
	"embed"
	"errors"
	"io/fs"
	"log"
	"os"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/ui"
	"github.com/agentum-cloud/z0/examples/ui-page/z0/schema"
)

//go:generate go tool z0 generate ./z0/schema

// seed is who may do what with a repair, put in force at the first start: ann, the mechanic, and ben, at the front desk, work with all of them, and only
// ann says that one is finished. kim has no row, so for kim there is no repair and no board.
//
//go:embed policy/seed.json
var seed []byte

// dist is the build of web, which the README says how to make. Git keeps one file of it, so that the program compiles without.
//
//go:embed all:web/dist
var dist embed.FS

func main() {
	if len(os.Args) > 1 {
		z0.Run(schema.All, z0.WithSeed(seed)) // ddl and init: they need no login and no pages
		return
	}
	login, err := trialLogin(os.Getenv)
	if err != nil {
		log.Fatal(err)
	}
	board, err := fs.Sub(dist, "web/dist")
	if err != nil {
		log.Fatal(err)
	}
	screens, err := pages(board)
	if err != nil {
		log.Fatal(err)
	}
	z0.Run(schema.All, append(login, screens, z0.WithSeed(seed))...)
}

// errNotBuilt is what the start says when nobody has built the board.
var errNotBuilt = errors.New(`build the board first: "pnpm run consumer --write" in contrib/ui/web of this repository, or in a folder of your own "pnpm install && pnpm run build" in web`)

// pages is z0 UI with the board in it, for whoever may list the repairs; board is the build of web.
func pages(board fs.FS) (z0.Option, error) {
	if _, err := fs.Stat(board, "manifest.json"); errors.Is(err, fs.ErrNotExist) {
		return nil, errNotBuilt
	}
	u, err := ui.New(schema.All,
		ui.WithName("Northside Cycles"),
		ui.WithSession(z0.Session{Cookie: cookie, Verify: trialVerify, Login: "/login"}),
		ui.WithLogout("/logout"),
		ui.Bundle(board),
		ui.Page("/board", "Board", ui.Need("repair", z0.OpList), ui.PageIcon("square-kanban")),
		ui.Resource("repair", ui.Icon("wrench"), ui.Tones("status", map[string]string{"in_progress": "info", "ready": "success"})))
	if err != nil {
		return nil, err
	}
	return u.Plugin(), nil
}
