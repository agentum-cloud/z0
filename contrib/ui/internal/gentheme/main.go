// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command gentheme writes the default token set of the web bundle (web/src/theme.default.css) from the default theme (theme/default.json),
// with the writer that serves the stored theme (theme.CSS): the bundle ships values and never holds a second copy of them written by hand.
// Run it with `go generate` in contrib/ui; a test fails when the committed file is not what it writes.
package main

import (
	"fmt"
	"os"

	"github.com/agentum-cloud/z0/contrib/ui/theme"
)

const header = `/* Copyright 2026 Agentum Cloud, LLC
   SPDX-License-Identifier: Apache-2.0 */

/* Written by ` + "`go generate`" + ` in contrib/ui from theme/default.json (theme.CSS): do not edit. A test fails when this file is not what the
   writer produces. The server's /app/theme.css is the same writer on the stored theme and overrides these values. */

`

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: gentheme <file.css>")
		os.Exit(2)
	}
	css := header + theme.CSS(theme.Merge(theme.Theme{}, theme.Theme{}, theme.Default()))
	if err := os.WriteFile(os.Args[1], []byte(css), 0o644); err != nil { // #nosec G306 G703 -- a stylesheet of the source tree, at the path `go generate` gives, read by everyone
		fmt.Fprintln(os.Stderr, "gentheme:", err)
		os.Exit(1)
	}
}
