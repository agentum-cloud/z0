// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	_ "embed"
	"os"
	"regexp"
	"strings"
	"testing"
)

// The symbols another encoder makes of the same texts at level M (CoreImage's CIQRCodeGenerator): a text, a tab, and its rows, 1 for a dark module. The
// texts are in lower case, which that encoder too writes as bytes: it packs capitals and digits closer.
//
//go:embed testdata/qr.txt
var otherQR string

// rowsOf is a symbol as a row of testdata/qr.txt writes it.
func rowsOf(q *qrCode) string {
	rows := make([]string, q.size)
	for r, row := range q.dark {
		for _, dark := range row {
			rows[r] += string("01"[btoi(dark)])
		}
	}
	return strings.Join(rows, "/")
}

// The code is, module for module, the one another encoder makes: a symbol of the smallest version, one with the version written in it, one whose count
// takes two bytes, and one whose blocks differ in length. The mask is the encoder's choice, so each symbol is compared under the other's.
func TestTheQRCodeIsTheOneAnotherEncoderMakes(t *testing.T) {
	t.Parallel()
	for line := range strings.Lines(otherQR) {
		text, want, _ := strings.Cut(strings.TrimSpace(line), "\t")
		same := -1
		for mask := range 8 {
			if rowsOf(qrOf(text, mask)) == want {
				same = mask
			}
		}
		if same < 0 {
			t.Errorf("no mask gives the other encoder's code of %q (%d bytes)", text, len(text))
		}
	}
	if q := qrOf(strings.Repeat("a", 2331), -1); q == nil || q.size != 177 {
		t.Error("the longest text at level M has no code")
	}
	if qrOf(strings.Repeat("a", 2332), -1) != nil {
		t.Error("a text one byte longer has a code")
	}
}

// The picture is a path of the symbol with its margin: nothing of the address is in the page's markup, whatever the address holds, and it is left out
// when no code holds the address.
func TestTheQRPictureIsNumbersOnly(t *testing.T) {
	t.Parallel()
	got := string(qrPicture(`otpauth://totp/"><script>alert(1)</script>`))
	if !regexp.MustCompile(`^<svg id="totp_qr" class="qr" role="img" aria-label="QR code of the key" viewBox="0 0 37 37" shape-rendering="crispEdges"><path fill="#fff" d="M0 0h37v37H0z"/><path fill="#000" d="[Mhvz0-9 -]+"/></svg>$`).MatchString(got) {
		t.Errorf("the picture: %s", got)
	}
	if qrPicture(strings.Repeat("a", 3000)) != "" {
		t.Error("an address no code holds has a picture")
	}
	if path := os.Getenv("Z0_QR_ROWS"); path != "" { // the symbols for a reader of another program, by hand: Z0_QR_ROWS=<file>
		var out strings.Builder
		for n := 1; n < 2331; n += 37 {
			out.WriteString(rowsOf(qrOf(strings.Repeat("Aa1-", 600)[:n], -1)) + "\n")
		}
		if err := os.WriteFile(path, []byte(out.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
