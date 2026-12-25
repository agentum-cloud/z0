// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"fmt"
	"html/template"
	"strings"
)

// The QR code of the enrolment page: the otpauth address of the new secret, for the camera of the phone that holds the authenticator. The module draws
// it itself, as a path in the page, so that the secret goes to no other server and no script runs. It is ISO/IEC 18004 as far as an address needs it:
// one segment of bytes, error correction level M (a seventh of the code may be unreadable), the smallest version that holds the text.

// qrECC and qrBlocks are, for each version from 1, the error correction codewords of a block and the number of blocks at level M (table 9).
var (
	qrECC = [...]int{10, 16, 26, 18, 24, 16, 18, 22, 22, 26, 30, 22, 22, 24, 24, 28, 28, 26, 26, 26, 26, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28,
		28, 28, 28, 28}
	qrBlocks = [...]int{1, 1, 1, 2, 2, 4, 4, 4, 5, 5, 5, 8, 9, 9, 10, 10, 11, 13, 14, 16, 17, 17, 18, 20, 21, 23, 25, 26, 28, 29, 31, 33, 35, 37, 38, 40, 43, 45, 47, 49}
)

// qrCode is a symbol: dark holds its modules by row and column, and fixed says which of them are the patterns and the words about the code itself, which
// hold no data and take no mask.
type qrCode struct {
	size        int
	dark, fixed [][]bool
}

// qrOf is the symbol of text with the mask that reads best, or the one given (0 to 7; -1 for the best). It is nil for a text no version holds.
func qrOf(text string, mask int) *qrCode {
	version := 1
	for ; version <= len(qrECC); version++ {
		if 4+qrCountBits(version)+8*len(text) <= 8*qrDataWords(version) {
			break
		}
	}
	if version > len(qrECC) {
		return nil
	}
	q := qrPatterns(version)
	q.place(qrWords(text, version))
	if mask < 0 {
		best := -1
		for m := range 8 {
			q.mask(m)
			if p := q.penalty(); best < 0 || p < best {
				best, mask = p, m
			}
			q.mask(m) // the same mask again takes it off
		}
	}
	q.mask(mask)
	q.format(mask)
	return q
}

// qrCountBits is how many bits say the number of bytes.
func qrCountBits(version int) int {
	if version < 10 {
		return 8
	}
	return 16
}

// qrModules is how many modules of a version hold data or error correction.
func qrModules(version int) int {
	n := (16*version+128)*version + 64
	if version >= 2 {
		align := version/7 + 2
		n -= (25*align-10)*align - 55
	}
	if version >= 7 {
		n -= 36
	}
	return n
}

func qrDataWords(version int) int {
	return qrModules(version)/8 - qrECC[version-1]*qrBlocks[version-1]
}

// qrWords is the codewords of text in the order they are placed: the data in blocks, a word of each in turn, then their error correction.
func qrWords(text string, version int) []byte {
	var data []byte
	var held, bits int // the bits not in data yet
	push := func(v, n int) {
		for held, bits = held<<n|v, bits+n; bits >= 8; bits -= 8 {
			data = append(data, byte(held>>(bits-8))) // #nosec G115 -- the eight bits asked
		}
		held &= 1<<bits - 1
	}
	push(4, 4) // a segment of bytes
	push(len(text), qrCountBits(version))
	for i := range len(text) {
		push(int(text[i]), 8)
	}
	push(0, 4) // the end (the text and its head leave four bits always: whole bytes, and a head of 12 or 20 bits)
	for pad := 0xEC; len(data) < qrDataWords(version); pad ^= 0xEC ^ 0x11 {
		push(pad, 8)
	}
	blocks, ecc := qrBlocks[version-1], qrECC[version-1]
	generator := qrGenerator(ecc)
	short, long := len(data)/blocks, len(data)%blocks // the last blocks, long of them, have one word more
	columns := make([][]byte, short+1+ecc)
	for b, at := 0, 0; b < blocks; b++ {
		n := short
		if b >= blocks-long {
			n++
		}
		for i, w := range data[at : at+n] {
			columns[i] = append(columns[i], w)
		}
		for i, w := range qrRemainder(data[at:at+n], generator) {
			columns[short+1+i] = append(columns[short+1+i], w)
		}
		at += n
	}
	var out []byte
	for _, c := range columns {
		out = append(out, c...)
	}
	return out
}

// qrTimes multiplies in the field of the error correction, GF(256) with the polynomial 0x11D.
func qrTimes(a, b byte) byte {
	z := 0
	for i := 7; i >= 0; i-- {
		z = z<<1 ^ z>>7*0x11D
		z ^= int(b>>i&1) * int(a)
	}
	return byte(z) // #nosec G115 -- reduced to eight bits
}

// qrGenerator is the polynomial of n error correction words, its leading 1 left out.
func qrGenerator(n int) []byte {
	out := make([]byte, n)
	out[n-1] = 1
	root := byte(1)
	for range n {
		for i := range out {
			out[i] = qrTimes(out[i], root)
			if i+1 < n {
				out[i] ^= out[i+1]
			}
		}
		root = qrTimes(root, 2)
	}
	return out
}

func qrRemainder(data, generator []byte) []byte {
	out := make([]byte, len(generator))
	for _, w := range data {
		f := w ^ out[0]
		copy(out, out[1:])
		out[len(out)-1] = 0
		for i, g := range generator {
			out[i] ^= qrTimes(g, f)
		}
	}
	return out
}

// fix sets a module of a pattern, and leaves out one beyond the edge.
func (q *qrCode) fix(row, column int, dark bool) {
	if row >= 0 && row < q.size && column >= 0 && column < q.size {
		q.dark[row][column], q.fixed[row][column] = dark, true
	}
}

// qrPatterns is the symbol of a version with nothing but its patterns: the timing, the three finders, the alignments, the version, and room for the
// format.
func qrPatterns(version int) *qrCode {
	q := &qrCode{size: 4*version + 17}
	for range q.size {
		q.dark, q.fixed = append(q.dark, make([]bool, q.size)), append(q.fixed, make([]bool, q.size))
	}
	for i := range q.size {
		q.fix(6, i, i%2 == 0)
		q.fix(i, 6, i%2 == 0)
	}
	square := func(row, column, reach int, light ...int) { // rings around a middle, dark but at the distances light
		for r := -reach; r <= reach; r++ {
			for c := -reach; c <= reach; c++ {
				ring, dark := max(r, -r, c, -c), true
				for _, l := range light {
					dark = dark && ring != l
				}
				q.fix(row+r, column+c, dark)
			}
		}
	}
	square(3, 3, 4, 2, 4)
	square(3, q.size-4, 4, 2, 4)
	square(q.size-4, 3, 4, 2, 4)
	at := qrAlignments(version)
	for i, row := range at {
		for j, column := range at {
			if corner := i == 0 && j == 0 || i == 0 && j == len(at)-1 || i == len(at)-1 && j == 0; !corner {
				square(row, column, 2, 1)
			}
		}
	}
	if version >= 7 {
		rest := version
		for range 12 {
			rest = rest<<1 ^ rest>>11*0x1F25
		}
		for i := range 18 {
			dark := (version<<12|rest)>>i&1 == 1
			q.fix(i/3, q.size-11+i%3, dark)
			q.fix(q.size-11+i%3, i/3, dark)
		}
	}
	q.format(0)
	return q
}

// qrAlignments is the rows, and the columns, of the middles of the alignment patterns.
func qrAlignments(version int) []int {
	if version == 1 {
		return nil
	}
	n := version/7 + 2
	step := (4*version + 2*n + 1) / (2*n - 2) * 2
	if version == 32 {
		step = 26
	}
	out := make([]int, n)
	out[0] = 6
	for i := 1; i < n; i++ {
		out[i] = 4*version + 10 - step*(n-1-i)
	}
	return out
}

// format writes, twice, the level M and the mask.
func (q *qrCode) format(mask int) {
	rest := mask // the level M is 00
	for range 10 {
		rest = rest<<1 ^ rest>>9*0x537
	}
	bits := (mask<<10 | rest) ^ 0x5412
	bit := func(i int) bool { return bits>>i&1 == 1 }
	for i := range 6 {
		q.fix(i, 8, bit(i))
	}
	q.fix(7, 8, bit(6))
	q.fix(8, 8, bit(7))
	q.fix(8, 7, bit(8))
	for i := 9; i < 15; i++ {
		q.fix(8, 14-i, bit(i))
	}
	for i := range 8 {
		q.fix(8, q.size-1-i, bit(i))
	}
	for i := 8; i < 15; i++ {
		q.fix(q.size-15+i, 8, bit(i))
	}
	q.fix(q.size-8, 8, true)
}

// place writes the words, two columns at a time from the right, up and then down; what is left over stays light.
func (q *qrCode) place(words []byte) {
	i := 0
	for right := q.size - 1; right > 0; right -= 2 {
		if right == 6 { // the column of the timing is passed over
			right--
		}
		for step := range q.size {
			row := step
			if (right+1)&2 == 0 {
				row = q.size - 1 - step
			}
			for _, column := range [2]int{right, right - 1} {
				if !q.fixed[row][column] && i < 8*len(words) {
					q.dark[row][column] = words[i/8]>>(7-i%8)&1 == 1
					i++
				}
			}
		}
	}
}

// mask turns the modules of the data that the mask m names.
func (q *qrCode) mask(m int) {
	for r := range q.size {
		for c := range q.size {
			turn := [8]bool{(r+c)%2 == 0, r%2 == 0, c%3 == 0, (r+c)%3 == 0, (r/2+c/3)%2 == 0, r*c%2+r*c%3 == 0, (r*c%2+r*c%3)%2 == 0, ((r+c)%2+r*c%3)%2 == 0}[m]
			if turn && !q.fixed[r][c] {
				q.dark[r][c] = !q.dark[r][c]
			}
		}
	}
}

// penalty is how hard the symbol is to read: long runs of one colour, squares of one colour, what looks like a finder, and too much of one colour.
func (q *qrCode) penalty() (p int) {
	dark := 0
	for i := range q.size {
		var row, column strings.Builder
		for j := range q.size {
			row.WriteByte("01"[btoi(q.dark[i][j])])
			column.WriteByte("01"[btoi(q.dark[j][i])])
			dark += btoi(q.dark[i][j])
			if i > 0 && j > 0 && q.dark[i][j] == q.dark[i-1][j] && q.dark[i][j] == q.dark[i][j-1] && q.dark[i][j] == q.dark[i-1][j-1] {
				p += 3
			}
		}
		for _, line := range [2]string{row.String(), column.String()} {
			for run, j := 1, 1; j <= len(line); j++ {
				if j < len(line) && line[j] == line[j-1] {
					run++
					continue
				}
				if run >= 5 {
					p += run - 2
				}
				run = 1
			}
			for j := range line {
				if strings.HasPrefix(line[j:], "10111010000") || strings.HasPrefix(line[j:], "00001011101") {
					p += 40
				}
			}
		}
	}
	all := q.size * q.size
	return p + max(20*dark-10*all, 10*all-20*dark)/all*10
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// qrPicture is the QR code of an address as a picture of the page: one path of the dark modules on a white ground with the margin of four modules a camera
// needs, white and black in a dark page too. It is empty for an address no code holds; the letters of the key are beside it always.
func qrPicture(address string) template.HTML {
	q := qrOf(address, -1)
	if q == nil {
		return ""
	}
	var path strings.Builder
	for r, row := range q.dark {
		for c := 0; c < q.size; c++ {
			from := c
			for c < q.size && row[c] {
				c++
			}
			if c > from {
				fmt.Fprintf(&path, "M%d %dh%dv1h-%dz", from+4, r+4, c-from, c-from)
			}
		}
	}
	side := q.size + 8
	return template.HTML(fmt.Sprintf(`<svg id="totp_qr" class="qr" role="img" aria-label="QR code of the key" viewBox="0 0 %d %d" shape-rendering="crispEdges"><path fill="#fff" d="M0 0h%dv%dH0z"/><path fill="#000" d="%s"/></svg>`,
		side, side, side, side, path.String())) // #nosec G203 -- numbers only
}
