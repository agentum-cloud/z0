// Command ui-page is the app of a bicycle shop. It has one resource, the repairs, and one page of its own in z0 UI: a board of them by status, whose
// React is in web/src/board.tsx. Everything else on the screen is z0's.
package main

import (
	"embed"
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

// dist is the build of web: `pnpm run build` there writes it.
//
//go:embed web/dist
var dist embed.FS

func main() {
	login, err := trialLogin(os.Getenv)
	if err != nil {
		log.Fatal(err)
	}
	screens, err := pages()
	if err != nil {
		log.Fatal(err)
	}
	z0.Run(schema.All, append(login, screens, z0.WithSeed(seed))...)
}

// pages is z0 UI with the board in it, for whoever may list the repairs.
func pages(more ...ui.Option) (z0.Option, error) {
	files, err := fs.Sub(dist, "web/dist")
	if err != nil {
		return nil, err
	}
	u, err := ui.New(schema.All, append([]ui.Option{
		ui.WithName("Northside Cycles"),
		ui.WithSession(z0.Session{Cookie: cookie, Verify: trialVerify, Login: "/login"}),
		ui.WithLogout("/logout"),
		ui.Bundle(files),
		ui.Page("/board", "Board", ui.Need("repair", z0.OpList)),
	}, more...)...)
	if err != nil {
		return nil, err
	}
	return u.Plugin(), nil
}
