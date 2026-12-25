// Package qr encodes text as a QR code (ISO/IEC 18004): byte mode, error correction level M and
// versions 1 to 15. It uses only the standard library. It is used for the pairing code, which carries
// a gateway token, so the output is never sent anywhere except the terminal that asked for it.
package qr

import "errors"

const maxVersion = 15

// ErrTooLong is returned when the text does not fit a version 15 code at level M.
var ErrTooLong = errors.New("qr: the text is too long for a version 15 code at level M")

// Code is an encoded QR code. Modules are addressed by column x and row y from the top left. The
// quiet zone is not part of the code.
type Code struct {
	Version int
	Mask    int
	size    int
	dark    [][]bool
}

// Size is the width and height of the code in modules.
func (c *Code) Size() int { return c.size }

// Dark reports whether the module at column x, row y is dark.
func (c *Code) Dark(x, y int) bool { return c.dark[y][x] }

// Encode returns the code for data in byte mode, with the smallest version that holds it and the mask
// with the lowest penalty.
func Encode(data []byte) (*Code, error) {
	version := 0
	for v := 1; v <= maxVersion; v++ {
		if len(data) <= byteCapacity(v) {
			version = v
			break
		}
	}
	if version == 0 {
		return nil, ErrTooLong
	}
	stream := codewords(segmentBits(data, version), version)
	var best *matrix
	bestMask, bestPenalty := 0, 0
	for mask := 0; mask < 8; mask++ {
		m := newMatrix(version)
		m.drawFunctionPatterns()
		m.placeData(stream)
		m.applyMask(mask)
		m.drawFormat(formatValue(levelM, mask))
		if p := m.penalty(); best == nil || p < bestPenalty {
			best, bestMask, bestPenalty = m, mask, p
		}
	}
	return &Code{Version: version, Mask: bestMask, size: best.size, dark: best.dark}, nil
}

// segmentBits is the bit stream of one byte-mode segment, with the terminator, padding and pad bytes.
func segmentBits(data []byte, version int) []byte {
	var bits []byte
	bits = appendBits(bits, 0b0100, 4) // byte mode
	bits = appendBits(bits, len(data), countBits(version))
	for _, b := range data {
		bits = appendBits(bits, int(b), 8)
	}
	capacity := dataCodewords(version) * 8
	bits = appendBits(bits, 0, min(4, capacity-len(bits))) // terminator
	for len(bits)%8 != 0 {
		bits = append(bits, 0)
	}
	for pad := 0; len(bits) < capacity; pad++ {
		if pad%2 == 0 {
			bits = appendBits(bits, 0xEC, 8)
		} else {
			bits = appendBits(bits, 0x11, 8)
		}
	}
	return bits
}

func appendBits(bits []byte, val, n int) []byte {
	for i := n - 1; i >= 0; i-- {
		bits = append(bits, byte(val>>i)&1)
	}
	return bits
}

// codewords splits the data into blocks, adds the error correction codewords and interleaves them.
func codewords(bits []byte, version int) []byte {
	data := make([]byte, len(bits)/8)
	for i := range data {
		for k := 0; k < 8; k++ {
			data[i] = data[i]<<1 | bits[i*8+k]
		}
	}
	raw := rawCodewords(version)
	ecc := eccPerBlockM[version]
	numBlocks := blocksM[version]
	shortLen := raw / numBlocks
	numShort := numBlocks - raw%numBlocks
	gen := rsGenerator(ecc)
	blocks := make([][]byte, numBlocks)
	eccs := make([][]byte, numBlocks)
	maxData, k := 0, 0
	for i := range blocks {
		n := shortLen - ecc
		if i >= numShort {
			n++
		}
		blocks[i] = data[k : k+n]
		k += n
		eccs[i] = rsRemainder(blocks[i], gen)
		maxData = max(maxData, n)
	}
	out := make([]byte, 0, raw)
	for i := 0; i < maxData; i++ {
		for _, b := range blocks {
			if i < len(b) {
				out = append(out, b[i])
			}
		}
	}
	for i := 0; i < ecc; i++ {
		for _, e := range eccs {
			out = append(out, e[i])
		}
	}
	return out
}

// matrix is a code under construction. fn marks function modules, which hold no data.
type matrix struct {
	size    int
	version int
	dark    [][]bool
	fn      [][]bool
}

func newMatrix(version int) *matrix {
	size := version*4 + 17
	return &matrix{size: size, version: version, dark: grid(size), fn: grid(size)}
}

func grid(size int) [][]bool {
	g := make([][]bool, size)
	for i := range g {
		g[i] = make([]bool, size)
	}
	return g
}

func (m *matrix) set(x, y int, dark bool) {
	m.dark[y][x] = dark
	m.fn[y][x] = true
}

func (m *matrix) drawFunctionPatterns() {
	for i := 0; i < m.size; i++ {
		m.set(6, i, i%2 == 0)
		m.set(i, 6, i%2 == 0)
	}
	m.drawFinder(3, 3)
	m.drawFinder(m.size-4, 3)
	m.drawFinder(3, m.size-4)
	pos := alignmentPositions(m.version)
	n := len(pos)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if (i == 0 && j == 0) || (i == 0 && j == n-1) || (i == n-1 && j == 0) {
				continue // these would overlap a finder pattern
			}
			m.drawAlignment(pos[i], pos[j])
		}
	}
	m.drawFormat(0) // reserves the format modules; the real value is drawn after masking
	if m.version >= 7 {
		m.drawVersion()
	}
}

// drawFinder draws a 7x7 finder pattern centred on (cx, cy), with its light separator.
func (m *matrix) drawFinder(cx, cy int) {
	for dy := -4; dy <= 4; dy++ {
		for dx := -4; dx <= 4; dx++ {
			x, y := cx+dx, cy+dy
			if x < 0 || y < 0 || x >= m.size || y >= m.size {
				continue
			}
			dist := max(abs(dx), abs(dy))
			m.set(x, y, dist <= 1 || dist == 3)
		}
	}
}

func (m *matrix) drawAlignment(cx, cy int) {
	for dy := -2; dy <= 2; dy++ {
		for dx := -2; dx <= 2; dx++ {
			m.set(cx+dx, cy+dy, max(abs(dx), abs(dy)) != 1)
		}
	}
}

// formatCell is the module of format bit i in the first copy (near the top left finder) and in the
// second copy (split between the top right and bottom left finders).
func formatCell(i, size int) (first, second [2]int) {
	switch {
	case i <= 5:
		first = [2]int{8, i}
	case i == 6:
		first = [2]int{8, 7}
	case i == 7:
		first = [2]int{8, 8}
	case i == 8:
		first = [2]int{7, 8}
	default:
		first = [2]int{14 - i, 8}
	}
	if i <= 7 {
		second = [2]int{size - 1 - i, 8}
	} else {
		second = [2]int{8, size - 15 + i}
	}
	return first, second
}

func (m *matrix) drawFormat(bits int) {
	for i := 0; i < 15; i++ {
		dark := (bits>>i)&1 != 0
		first, second := formatCell(i, m.size)
		m.set(first[0], first[1], dark)
		m.set(second[0], second[1], dark)
	}
	m.set(8, m.size-8, true) // the dark module
}

func (m *matrix) drawVersion() {
	bits := versionValue(m.version)
	for i := 0; i < 18; i++ {
		dark := (bits>>i)&1 != 0
		a := m.size - 11 + i%3
		b := i / 3
		m.set(a, b, dark)
		m.set(b, a, dark)
	}
}

// placementOrder lists the data module positions (x, y) in the order the bits fill them: two columns
// at a time from the bottom right, alternating up and down, and skipping the timing column.
func placementOrder(size int, fn [][]bool) [][2]int {
	var order [][2]int
	for right := size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < size; vert++ {
			for j := 0; j < 2; j++ {
				x := right - j
				y := vert
				if ((right + 1) & 2) == 0 {
					y = size - 1 - vert
				}
				if !fn[y][x] {
					order = append(order, [2]int{x, y})
				}
			}
		}
	}
	return order
}

func (m *matrix) placeData(stream []byte) {
	order := placementOrder(m.size, m.fn)
	for i, p := range order {
		dark := false
		if i < len(stream)*8 {
			dark = (stream[i/8]>>(7-i%8))&1 != 0
		}
		m.dark[p[1]][p[0]] = dark
	}
}

// maskBit reports whether the mask inverts the module at column x, row y (ISO/IEC 18004 section 8.8.1).
func maskBit(mask, x, y int) bool {
	i, j := y, x
	switch mask {
	case 0:
		return (i+j)%2 == 0
	case 1:
		return i%2 == 0
	case 2:
		return j%3 == 0
	case 3:
		return (i+j)%3 == 0
	case 4:
		return (i/2+j/3)%2 == 0
	case 5:
		return i*j%2+i*j%3 == 0
	case 6:
		return (i*j%2+i*j%3)%2 == 0
	default:
		return ((i+j)%2+i*j%3)%2 == 0
	}
}

func (m *matrix) applyMask(mask int) {
	for y := 0; y < m.size; y++ {
		for x := 0; x < m.size; x++ {
			if !m.fn[y][x] && maskBit(mask, x, y) {
				m.dark[y][x] = !m.dark[y][x]
			}
		}
	}
}

var (
	finderLike1 = []bool{true, false, true, true, true, false, true, false, false, false, false}
	finderLike2 = []bool{false, false, false, false, true, false, true, true, true, false, true}
)

// penalty scores the matrix by the four rules of ISO/IEC 18004 section 8.8.2. The lowest score wins.
func (m *matrix) penalty() int {
	n := m.size
	score := 0
	line := func(a, i int, row bool) bool {
		if row {
			return m.dark[a][i]
		}
		return m.dark[i][a]
	}
	bits := make([]bool, n)
	for a := 0; a < n; a++ {
		for _, row := range []bool{true, false} {
			for i := range bits {
				bits[i] = line(a, i, row)
			}
			score += runPenalty(bits) + patternPenalty(bits)
		}
	}
	for y := 0; y < n-1; y++ {
		for x := 0; x < n-1; x++ {
			c := m.dark[y][x]
			if c == m.dark[y][x+1] && c == m.dark[y+1][x] && c == m.dark[y+1][x+1] {
				score += 3
			}
		}
	}
	dark := 0
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if m.dark[y][x] {
				dark++
			}
		}
	}
	total := n * n
	score += 10 * (abs(dark*20-total*10) / total)
	return score
}

// runPenalty scores runs of five or more modules of one colour: 3, and 1 for each module more.
func runPenalty(line []bool) int {
	score, run := 0, 1
	for i := 1; i <= len(line); i++ {
		if i < len(line) && line[i] == line[i-1] {
			run++
			continue
		}
		if run >= 5 {
			score += 3 + run - 5
		}
		run = 1
	}
	return score
}

// patternPenalty scores each finder-like pattern (1011101 with four light modules on one side): 40.
func patternPenalty(line []bool) int {
	score := 0
	for i := 0; i+11 <= len(line); i++ {
		match1, match2 := true, true
		for k := 0; k < 11; k++ {
			match1 = match1 && line[i+k] == finderLike1[k]
			match2 = match2 && line[i+k] == finderLike2[k]
		}
		if match1 || match2 {
			score += 40
		}
	}
	return score
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
