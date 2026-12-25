package qr

import "testing"

// decodeCode is a small decoder for the tests. It reads the format string, unmasks the data modules
// in placement order, de-interleaves the blocks and checks that every block's Reed-Solomon syndromes
// are zero. It returns the bytes of the single byte-mode segment.
func decodeCode(t *testing.T, c *Code) []byte {
	t.Helper()
	size := c.Size()
	version := (size - 17) / 4
	if size != 17+4*version || version < 1 || version > maxVersion {
		t.Fatalf("size %d is not a QR size", size)
	}
	layout := newMatrix(version)
	layout.drawFunctionPatterns()

	// Format: the first copy must be a valid format string, and the second copy must match it.
	read := func(i int, second bool) bool {
		f, s := formatCell(i, size)
		if second {
			return c.Dark(s[0], s[1])
		}
		return c.Dark(f[0], f[1])
	}
	format, copy2 := 0, 0
	for i := 0; i < 15; i++ {
		if read(i, false) {
			format |= 1 << i
		}
		if read(i, true) {
			copy2 |= 1 << i
		}
	}
	if format != copy2 {
		t.Fatalf("format copies differ: %#x and %#x", format, copy2)
	}
	mask := -1
	for m := 0; m < 8; m++ {
		if formatValue(levelM, m) == format {
			mask = m
		}
	}
	if mask < 0 {
		t.Fatalf("format %#x is not a level M format", format)
	}

	// Data: unmask in placement order.
	order := placementOrder(size, layout.fn)
	stream := make([]byte, rawCodewords(version))
	for i, p := range order {
		if i >= len(stream)*8 {
			break
		}
		dark := c.Dark(p[0], p[1]) != maskBit(mask, p[0], p[1])
		if dark {
			stream[i/8] |= 1 << (7 - i%8)
		}
	}

	// Blocks: de-interleave, then check every block's syndromes.
	raw := rawCodewords(version)
	ecc := eccPerBlockM[version]
	numBlocks := blocksM[version]
	numShort := numBlocks - raw%numBlocks
	shortLen := raw / numBlocks
	blocks := make([][]byte, numBlocks)
	dataLen := make([]int, numBlocks)
	maxData := 0
	for i := range blocks {
		dataLen[i] = shortLen - ecc
		if i >= numShort {
			dataLen[i]++
		}
		blocks[i] = make([]byte, dataLen[i]+ecc)
		maxData = max(maxData, dataLen[i])
	}
	idx := 0
	for i := 0; i < maxData; i++ {
		for j := range blocks {
			if i < dataLen[j] {
				blocks[j][i] = stream[idx]
				idx++
			}
		}
	}
	for i := 0; i < ecc; i++ {
		for j := range blocks {
			blocks[j][dataLen[j]+i] = stream[idx]
			idx++
		}
	}
	var data []byte
	for j, b := range blocks {
		for k := 0; k < ecc; k++ {
			s := byte(0)
			for _, cw := range b {
				s = gfMul(s, gfExp[k]) ^ cw
			}
			if s != 0 {
				t.Fatalf("block %d: syndrome %d is %d, want 0", j, k, s)
			}
		}
		data = append(data, b[:dataLen[j]]...)
	}

	// Segment: mode, count, bytes.
	bitAt := func(i int) int { return int(data[i/8]>>(7-i%8)) & 1 }
	pos := 0
	take := func(n int) int {
		v := 0
		for k := 0; k < n; k++ {
			v = v<<1 | bitAt(pos)
			pos++
		}
		return v
	}
	if mode := take(4); mode != 0b0100 {
		t.Fatalf("mode %04b, want byte mode", mode)
	}
	count := take(countBits(version))
	out := make([]byte, count)
	for i := range out {
		out[i] = byte(take(8))
	}
	return out
}
