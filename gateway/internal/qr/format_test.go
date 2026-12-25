package qr

import "testing"

// Known format strings for level M, mask 0, and level L, mask 0 (ISO/IEC 18004 table C.1).
func TestFormatBitsVectors(t *testing.T) {
	if got := formatValue(levelM, 0); got != 0x5412 {
		t.Fatalf("M mask 0 = %#x, want 0x5412", got)
	}
	if got := formatValue(levelL, 0); got != 0x77C4 {
		t.Fatalf("L mask 0 = %#x, want 0x77c4", got)
	}
}

// Version information for version 7 (ISO/IEC 18004 table D.1).
func TestVersionBitsVector(t *testing.T) {
	if got := versionValue(7); got != 0x07C94 {
		t.Fatalf("version 7 = %#x, want 0x07c94", got)
	}
}

// Every format value differs from every other in at least 3 bits, so a decoder can pick the mask.
func TestFormatValuesAreDistinct(t *testing.T) {
	for a := 0; a < 32; a++ {
		for b := a + 1; b < 32; b++ {
			va := formatValue(a>>3, a&7)
			vb := formatValue(b>>3, b&7)
			if d := popcount(va ^ vb); d < 3 {
				t.Fatalf("formats %d and %d differ in %d bits", a, b, d)
			}
		}
	}
}

func popcount(x int) int {
	n := 0
	for ; x != 0; x &= x - 1 {
		n++
	}
	return n
}
