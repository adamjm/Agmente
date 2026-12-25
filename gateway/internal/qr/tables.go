package qr

// Error correction level M (ISO/IEC 18004 table 9), indexed by version. Index 0 is unused.
var (
	eccPerBlockM = [maxVersion + 1]int{0, 10, 16, 26, 18, 24, 16, 18, 22, 22, 26, 30, 22, 22, 24, 24}
	blocksM      = [maxVersion + 1]int{0, 1, 1, 1, 2, 2, 4, 4, 4, 5, 5, 5, 8, 9, 9, 10}
)

const (
	levelL = 1 // format bits of error correction level L
	levelM = 0 // format bits of error correction level M
)

// rawCodewords is the number of codewords (data and error correction) a version holds: the data
// modules, not counting function patterns, divided by eight.
func rawCodewords(version int) int {
	modules := (16*version+128)*version + 64
	if version >= 2 {
		align := version/7 + 2
		modules -= (25*align-10)*align - 55
		if version >= 7 {
			modules -= 36
		}
	}
	return modules / 8
}

// dataCodewords is the number of data codewords at level M.
func dataCodewords(version int) int {
	return rawCodewords(version) - blocksM[version]*eccPerBlockM[version]
}

// countBits is the width of the byte-mode character count.
func countBits(version int) int {
	if version <= 9 {
		return 8
	}
	return 16
}

// byteCapacity is how many bytes of byte mode fit a version at level M.
func byteCapacity(version int) int {
	return (dataCodewords(version)*8 - 4 - countBits(version)) / 8
}

// formatValue is the 15-bit format string for an error correction level and mask, with its BCH
// remainder and the XOR mask 0x5412 (ISO/IEC 18004 section 7.9.1).
func formatValue(level, mask int) int {
	data := level<<3 | mask
	rem := data
	for i := 0; i < 10; i++ {
		rem = (rem << 1) ^ (((rem >> 9) & 1) * 0x537)
	}
	return (data<<10 | rem) ^ 0x5412
}

// versionValue is the 18-bit version information for versions 7 and up.
func versionValue(version int) int {
	rem := version
	for i := 0; i < 12; i++ {
		rem = (rem << 1) ^ (((rem >> 11) & 1) * 0x1F25)
	}
	return version<<12 | rem
}

// alignmentPositions are the centres of the alignment patterns along one side (ISO/IEC 18004 annex E).
func alignmentPositions(version int) []int {
	if version == 1 {
		return nil
	}
	size := version*4 + 17
	count := version/7 + 2
	step := 26
	if version != 32 {
		step = (version*4 + count*2 + 1) / (count*2 - 2) * 2
	}
	pos := make([]int, count)
	pos[0] = 6
	for i, p := count-1, size-7; i >= 1; i, p = i-1, p-step {
		pos[i] = p
	}
	return pos
}
