package qr

import (
	"bytes"
	"testing"
)

// Known vectors: the field is GF(256) with the QR polynomial x^8+x^4+x^3+x^2+1 (0x11D).
func TestGaloisFieldVectors(t *testing.T) {
	if gfExp[8] != 0x1D {
		t.Fatalf("alpha^8 = %#x, want 0x1d", gfExp[8])
	}
	if got := gfMul(2, 128); got != 0x1D {
		t.Fatalf("2 * 128 = %#x, want 0x1d", got)
	}
	if got := gfMul(0, 77); got != 0 {
		t.Fatalf("0 * 77 = %#x, want 0", got)
	}
}

// Reed-Solomon vector: the data codewords of "HELLO WORLD" at version 1 level M (ISO/IEC 18004 worked
// example as used in common tutorials) give these ten error correction codewords.
func TestReedSolomonVector(t *testing.T) {
	data := []byte{32, 91, 11, 120, 209, 114, 220, 77, 67, 64, 236, 17, 236, 17, 236, 17}
	want := []byte{196, 35, 39, 119, 235, 215, 231, 226, 93, 23}
	got := rsRemainder(data, rsGenerator(10))
	if !bytes.Equal(got, want) {
		t.Fatalf("ecc = %v, want %v", got, want)
	}
}

// The generator of degree n has n+1 coefficients with a leading 1.
func TestGeneratorShape(t *testing.T) {
	g := rsGenerator(7)
	if len(g) != 8 || g[0] != 1 {
		t.Fatalf("generator %v", g)
	}
}
