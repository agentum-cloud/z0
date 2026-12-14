// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// maxTracked is the size over which a tracked file is refused; the allowlist is empty: a file that must be larger does not belong here.
const maxTracked = 1 << 20

// executableMagic are the first bytes of an ELF, a Mach-O (thin, both byte orders, and fat) and a PE executable.
var executableMagic = [][]byte{
	{0x7f, 'E', 'L', 'F'},
	{0xfe, 0xed, 0xfa, 0xce}, {0xfe, 0xed, 0xfa, 0xcf}, {0xce, 0xfa, 0xed, 0xfe}, {0xcf, 0xfa, 0xed, 0xfe}, {0xca, 0xfe, 0xba, 0xbe},
	{'M', 'Z'},
}

// TestNoTrackedBinary: no file in the index is over 1 MB or is a compiled executable. A built binary was committed once and the history
// was rewritten to drop it; `go build` in a directory writes one next to the code, so this is the check that stops the next.
func TestNoTrackedBinary(t *testing.T) {
	t.Parallel()
	root := "../.."
	cmd := exec.Command("git", "ls-files", "-z")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("no git index here: %v", err)
	}
	for _, name := range bytes.Split(bytes.TrimRight(out, "\x00"), []byte{0}) {
		p := filepath.Join(root, string(name))
		f, err := os.Open(p)
		if err != nil {
			continue // in the index and deleted in the tree
		}
		fi, _ := f.Stat()
		head := make([]byte, 4)
		n, _ := io.ReadFull(f, head)
		_ = f.Close()
		if !fi.Mode().IsRegular() {
			continue
		}
		if fi.Size() > maxTracked {
			t.Errorf("%s is tracked and %d bytes: over 1 MB", name, fi.Size())
		}
		for _, m := range executableMagic {
			if n >= len(m) && bytes.Equal(head[:len(m)], m) {
				t.Errorf("%s is tracked and is a compiled executable", name)
			}
		}
	}
}
