// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"strings"
	"testing"
)

// the name an upload keeps is a base name with nothing that disguises it
func TestUploadName(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		`attachment; filename="../../etc/passwd"`:                   "passwd",
		`attachment; filename="..\\..\\win.ini"`:                    "win.ini",
		`attachment; filename="photo.png"`:                          "photo.png",
		`attachment; filename="..."`:                                "file",
		`attachment; filename=".."`:                                 "file",
		`attachment; filename="a/.."`:                               "file",
		`attachment; filename="."`:                                  "file",
		"attachment; filename=\"a\u202egnp.exe\"":                   "agnp.exe",
		"attachment; filename=\"\u2066x\u2069.png\"":                "x.png",
		"attachment; filename=\"\u202e\"":                           "file",
		"attachment; filename=\"a\nb\"":                             "file",
		"attachment; filename=\"" + strings.Repeat("a", 256) + "\"": "file",
		"attachment; filename=\"א\u200d.png\"":                      "א\u200d.png", // a joiner is part of some scripts and stays
		"attachment; filename*=UTF-8''%FF%FE.png":                   "file",        // invalid UTF-8 is not mended into U+FFFD
		"attachment; filename=\"\u200b\"":                           "file",        // nothing to see
		"attachment; filename=\"\u200b. \u2060\"":                   "file",
		"attachment; filename=\"\u200ba.png\"":                      "\u200ba.png",
		"":                                                          "file",
	} {
		if got := uploadName(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
