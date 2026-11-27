package z0

import (
	"context"
	"fmt"
	"io"
	"path/filepath"

	"github.com/agentum-cloud/z0/internal/migrate"
)

// migrateCommand runs migrate diff NAME, lint or check over the directory of -dir and the development database of Z0_DEV_DATABASE_URL.
func migrateCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer, schemas []any) int {
	if len(args) == 0 || args[0] != "diff" && args[0] != "lint" && args[0] != "check" {
		return usageError(stderr)
	}
	sub := args[0]
	f := flagSet("migrate "+sub, stderr)
	dir := f.String("dir", "z0/migrations", "")
	want := 0
	if sub == "diff" {
		want = 1
	}
	if f.Parse(args[1:]) != nil || f.NArg() != want {
		return usageError(stderr)
	}
	rs, err := resources(schemas)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	url := getenv("Z0_DEV_DATABASE_URL")
	if url == "" {
		_, _ = fmt.Fprintln(stderr, "z0: Z0_DEV_DATABASE_URL is not set: migrate replays the migrations on a scratch database and wipes it, so it is never DATABASE_URL")
		return 1
	}
	cfg := migrate.Config{Dir: *dir, DevURL: url}
	switch sub {
	case "diff":
		name, err := migrate.Diff(ctx, cfg, rs, f.Arg(0))
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "z0:", err)
			return 1
		}
		if name == "" {
			name = "no changes"
		} else {
			name = filepath.Join(*dir, name)
		}
		_, _ = fmt.Fprintln(stdout, name)
	case "lint":
		ds, err := migrate.Lint(ctx, cfg, 0)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "z0:", err)
			return 1
		}
		for _, d := range ds {
			_, _ = fmt.Fprintf(stdout, "%s:%d %s %s\n", d.File, d.Line, d.Code, d.Text)
		}
		if len(ds) > 0 {
			return 1
		}
	case "check":
		if err := migrate.Check(ctx, cfg, rs); err != nil {
			_, _ = fmt.Fprintln(stderr, "z0:", err)
			return 1
		}
	}
	return 0
}
