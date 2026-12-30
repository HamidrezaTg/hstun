// Package qr makes QR codes (ISO/IEC 18004) for short texts: byte mode, error correction level M, versions 1 to 10 (up to 213 bytes).
// It exists so the panel can show a subscription URL as a QR code without a script or a library.
package qr

import (
	"errors"
	"strings"
)

// level M, versions 1..10: data codewords per block group, EC codewords per block
type blockInfo struct {
	ec         int
	n1, d1     int // blocks of d1 data codewords
	n2, d2     int // blocks of d2 data codewords
	alignments []int
}

var versions = [...]blockInfo{
	{},
	{10, 1, 16, 0, 0, nil},
	{16, 1, 28, 0, 0, []int{6, 18}},
	{26, 1, 44, 0, 0, []int{6, 22}},
	{18, 2, 32, 0, 0, []int{6, 26}},
	{24, 2, 43, 0, 0, []int{6, 30}},
	{16, 4, 27, 0, 0, []int{6, 34}},
	{18, 4, 31, 0, 0, []int{6, 22, 38}},
	{22, 2, 38, 2, 39, []int{6, 24, 42}},
	{22, 3, 36, 2, 37, []int{6, 26, 46}},
	{26, 4, 43, 1, 44, []int{6, 28, 50}},
}

func (b blockInfo) dataCodewords() int { return b.n1*b.d1 + b.n2*b.d2 }

// MaxBytes is the longest text that fits.
const MaxBytes = 213

// Code is a square matrix of modules; true is dark.
type Code struct {
	Size    int
	Modules [][]bool
}

// Encode makes the code for text.
func Encode(text string) (*Code, error) {
	data := []byte(text)
	if len(data) == 0 {
		return nil, errors.New("qr: empty text")
	}
	ver := 0
	for v := 1; v <= 10; v++ {
		capBits := versions[v].dataCodewords() * 8
		need := 4 + 8 + len(data)*8 // mode, count (8 bits up to version 9, 16 from 10)
		if v >= 10 {
			need += 8
		}
		if need <= capBits {
			ver = v
			break
		}
	}
	if ver == 0 {
		return nil, errors.New("qr: the text is too long for a code this small (at most 213 bytes)")
	}
	bi := versions[ver]
	var bits []bool
	put := func(v, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, v>>i&1 == 1)
		}
	}
	put(0b0100, 4)
	if ver >= 10 {
		put(len(data), 16)
	} else {
		put(len(data), 8)
	}
	for _, b := range data {
		put(int(b), 8)
	}
	total := bi.dataCodewords() * 8
	for i := 0; i < 4 && len(bits) < total; i++ {
		bits = append(bits, false)
	}
	for len(bits)%8 != 0 {
		bits = append(bits, false)
	}
	cw := make([]byte, 0, bi.dataCodewords())
	for i := 0; i < len(bits); i += 8 {
		var b byte
		for j := 0; j < 8; j++ {
			b <<= 1
			if bits[i+j] {
				b |= 1
			}
		}
		cw = append(cw, b)
	}
	for pad := byte(0xEC); len(cw) < bi.dataCodewords(); {
		cw = append(cw, pad)
		if pad == 0xEC {
			pad = 0x11
		} else {
			pad = 0xEC
		}
	}
	var blocks, ecs [][]byte
	pos := 0
	add := func(n, d int) {
		for i := 0; i < n; i++ {
			blk := cw[pos : pos+d]
			pos += d
			blocks = append(blocks, blk)
			ecs = append(ecs, rsEncode(blk, bi.ec))
		}
	}
	add(bi.n1, bi.d1)
	add(bi.n2, bi.d2)
	var final []byte
	maxD := max(bi.d1, bi.d2)
	for i := 0; i < maxD; i++ {
		for _, b := range blocks {
			if i < len(b) {
				final = append(final, b[i])
			}
		}
	}
	for i := 0; i < bi.ec; i++ {
		for _, e := range ecs {
			final = append(final, e[i])
		}
	}
	return layout(ver, final), nil
}

// ---- Reed-Solomon over GF(256), polynomial 0x11D ----

var expT [512]byte
var logT [256]int

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		expT[i] = byte(x)
		logT[x] = i
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11D
		}
	}
	for i := 255; i < 512; i++ {
		expT[i] = expT[i-255]
	}
}

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return expT[logT[a]+logT[b]]
}

func rsGenerator(n int) []byte {
	g := []byte{1}
	for i := 0; i < n; i++ {
		next := make([]byte, len(g)+1)
		for j, c := range g {
			next[j] ^= c
			next[j+1] ^= gfMul(c, expT[i])
		}
		g = next
	}
	return g
}

func rsEncode(data []byte, n int) []byte {
	g := rsGenerator(n)
	rem := make([]byte, n)
	for _, d := range data {
		f := d ^ rem[0]
		copy(rem, rem[1:])
		rem[n-1] = 0
		for j := 0; j < n; j++ {
			rem[j] ^= gfMul(g[j+1], f)
		}
	}
	return rem
}

// ---- layout ----

func layout(ver int, codewords []byte) *Code {
	size := 17 + 4*ver
	m := make([][]bool, size)
	fn := make([][]bool, size) // function modules (not data)
	for i := range m {
		m[i] = make([]bool, size)
		fn[i] = make([]bool, size)
	}
	set := func(x, y int, dark bool) {
		if x >= 0 && y >= 0 && x < size && y < size {
			m[y][x] = dark
			fn[y][x] = true
		}
	}
	finder := func(cx, cy int) {
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				d := max(abs(dx), abs(dy))
				set(cx+dx, cy+dy, d != 2 && d != 4)
			}
		}
	}
	finder(3, 3)
	finder(size-4, 3)
	finder(3, size-4)
	al := versions[ver].alignments
	for i, ay := range al {
		for j, ax := range al {
			if (i == 0 && j == 0) || (i == 0 && j == len(al)-1) || (i == len(al)-1 && j == 0) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					set(ax+dx, ay+dy, max(abs(dx), abs(dy)) != 1)
				}
			}
		}
	}
	for i := 0; i < size; i++ {
		set(6, i, i%2 == 0)
		set(i, 6, i%2 == 0)
	}
	for i := 0; i < 9; i++ {
		set(8, i, false)
		set(i, 8, false)
	}
	for i := 0; i < 8; i++ {
		set(size-1-i, 8, false)
		set(8, size-1-i, false)
	}
	set(8, size-8, true)
	if ver >= 7 {
		for i := 0; i < 6; i++ {
			for j := 0; j < 3; j++ {
				set(size-11+j, i, false)
				set(i, size-11+j, false)
			}
		}
	}
	i := 0
	for right := size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for v := 0; v < size; v++ {
			for j := 0; j < 2; j++ {
				x := right - j
				up := (right+1)&2 == 0
				y := v
				if up {
					y = size - 1 - v
				}
				if fn[y][x] {
					continue
				}
				if i < len(codewords)*8 {
					m[y][x] = codewords[i/8]>>(7-i%8)&1 == 1
				}
				i++
			}
		}
	}
	best := -1
	var bestM [][]bool
	for mask := 0; mask < 8; mask++ {
		t := copyM(m)
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				if !fn[y][x] && maskBit(mask, x, y) {
					t[y][x] = !t[y][x]
				}
			}
		}
		drawFormat(t, size, mask)
		if ver >= 7 {
			drawVersion(t, size, ver)
		}
		if p := penalty(t, size); best < 0 || p < best {
			best, bestM = p, t
		}
	}
	return &Code{Size: size, Modules: bestM}
}

func copyM(m [][]bool) [][]bool {
	o := make([][]bool, len(m))
	for i := range m {
		o[i] = append([]bool(nil), m[i]...)
	}
	return o
}

func abs(a int) int {
	if a < 0 {
		return -a
	}
	return a
}

func maskBit(mask, x, y int) bool {
	switch mask {
	case 0:
		return (x+y)%2 == 0
	case 1:
		return y%2 == 0
	case 2:
		return x%3 == 0
	case 3:
		return (x+y)%3 == 0
	case 4:
		return (x/3+y/2)%2 == 0
	case 5:
		return x*y%2+x*y%3 == 0
	case 6:
		return (x*y%2+x*y%3)%2 == 0
	}
	return ((x+y)%2+x*y%3)%2 == 0
}

func drawFormat(m [][]bool, size, mask int) {
	data := 0b00<<3 | mask // level M = 00
	rem := data
	for i := 0; i < 10; i++ {
		rem = rem<<1 ^ (rem>>9)*0x537
	}
	bits := (data<<10 | rem) ^ 0x5412
	bit := func(i int) bool { return bits>>i&1 == 1 }
	for i := 0; i <= 5; i++ {
		m[i][8] = bit(i)
	}
	m[7][8] = bit(6)
	m[8][8] = bit(7)
	m[8][7] = bit(8)
	for i := 9; i < 15; i++ {
		m[8][14-i] = bit(i)
	}
	for i := 0; i < 8; i++ {
		m[8][size-1-i] = bit(i)
	}
	for i := 8; i < 15; i++ {
		m[size-15+i][8] = bit(i)
	}
	m[size-8][8] = true
}

func drawVersion(m [][]bool, size, ver int) {
	rem := ver
	for i := 0; i < 12; i++ {
		rem = rem<<1 ^ (rem>>11)*0x1F25
	}
	bits := ver<<12 | rem
	for i := 0; i < 18; i++ {
		b := bits>>i&1 == 1
		a, c := size-11+i%3, i/3
		m[c][a] = b
		m[a][c] = b
	}
}

func penalty(m [][]bool, size int) int {
	p := 0
	for y := 0; y < size; y++ {
		runX, runY := 1, 1
		for x := 1; x < size; x++ {
			if m[y][x] == m[y][x-1] {
				runX++
				if runX == 5 {
					p += 3
				} else if runX > 5 {
					p++
				}
			} else {
				runX = 1
			}
			if m[x][y] == m[x-1][y] {
				runY++
				if runY == 5 {
					p += 3
				} else if runY > 5 {
					p++
				}
			} else {
				runY = 1
			}
		}
	}
	for y := 0; y < size-1; y++ {
		for x := 0; x < size-1; x++ {
			c := m[y][x]
			if c == m[y][x+1] && c == m[y+1][x] && c == m[y+1][x+1] {
				p += 3
			}
		}
	}
	pat := []bool{true, false, true, true, true, false, true, false, false, false, false}
	rev := []bool{false, false, false, false, true, false, true, true, true, false, true}
	for y := 0; y < size; y++ {
		for x := 0; x+11 <= size; x++ {
			okA, okB, okC, okD := true, true, true, true
			for k := 0; k < 11; k++ {
				if m[y][x+k] != pat[k] {
					okA = false
				}
				if m[y][x+k] != rev[k] {
					okB = false
				}
				if m[x+k][y] != pat[k] {
					okC = false
				}
				if m[x+k][y] != rev[k] {
					okD = false
				}
			}
			for _, ok := range []bool{okA, okB, okC, okD} {
				if ok {
					p += 40
				}
			}
		}
	}
	dark := 0
	for y := range m {
		for x := range m[y] {
			if m[y][x] {
				dark++
			}
		}
	}
	k := abs(dark*20-size*size*10) / (size * size)
	return p + k*10
}

// SVG renders the code with a quiet zone of four modules.
func (c *Code) SVG(pixel int) string {
	const quiet = 4
	n := c.Size + 2*quiet
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ` + itoa(n) + " " + itoa(n) + `" width="` + itoa(n*pixel) + `" height="` + itoa(n*pixel) +
		`" shape-rendering="crispEdges"><rect width="100%" height="100%" fill="#fff"/><path fill="#000" d="`)
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.Modules[y][x] {
				b.WriteString("M" + itoa(x+quiet) + " " + itoa(y+quiet) + "h1v1h-1z")
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var d []byte
	for n > 0 {
		d = append([]byte{byte('0' + n%10)}, d...)
		n /= 10
	}
	return string(d)
}
