package qr

import (
	"bytes"
	"math/rand"
	"testing"
)

// Byte capacity at level M for versions 1, 5 and 10 (ISO/IEC 18004 table 7).
func TestByteCapacityVectors(t *testing.T) {
	for v, want := range map[int]int{1: 14, 5: 84, 10: 213} {
		if got := byteCapacity(v); got != want {
			t.Fatalf("version %d capacity = %d, want %d", v, got, want)
		}
	}
}

// The total codewords of version 1, 5 and 15 match the module counts of the standard.
func TestRawCodewordsVectors(t *testing.T) {
	for v, want := range map[int]int{1: 26, 5: 134, 15: 655} {
		if got := rawCodewords(v); got != want {
			t.Fatalf("version %d codewords = %d, want %d", v, got, want)
		}
	}
}

// Each version picks the smallest size that holds the text, and both edges of the boundary are right.
func TestVersionBoundaries(t *testing.T) {
	for v := 1; v <= maxVersion; v++ {
		c, err := Encode(make([]byte, byteCapacity(v)))
		if err != nil {
			t.Fatalf("version %d: %v", v, err)
		}
		if c.Version != v || c.Size() != 17+4*v {
			t.Fatalf("%d bytes: version %d size %d, want version %d", byteCapacity(v), c.Version, c.Size(), v)
		}
		if v < maxVersion {
			c, err = Encode(make([]byte, byteCapacity(v)+1))
			if err != nil || c.Version != v+1 {
				t.Fatalf("%d bytes: version %v err %v, want %d", byteCapacity(v)+1, c, err, v+1)
			}
		}
	}
	if _, err := Encode(make([]byte, byteCapacity(maxVersion)+1)); err != ErrTooLong {
		t.Fatalf("too long: err %v, want ErrTooLong", err)
	}
}

// Finder patterns, separators, the timing lines and the dark module are where the standard puts them.
func TestFunctionPatternStructure(t *testing.T) {
	c, err := Encode([]byte("HELLO"))
	if err != nil {
		t.Fatal(err)
	}
	n := c.Size()
	for _, corner := range [][2]int{{0, 0}, {n - 7, 0}, {0, n - 7}} {
		for dy := 0; dy < 7; dy++ {
			for dx := 0; dx < 7; dx++ {
				want := dx == 0 || dx == 6 || dy == 0 || dy == 6 || (dx >= 2 && dx <= 4 && dy >= 2 && dy <= 4)
				if got := c.Dark(corner[0]+dx, corner[1]+dy); got != want {
					t.Fatalf("finder at %v, module (%d,%d) = %v, want %v", corner, dx, dy, got, want)
				}
			}
		}
	}
	// The separators beside the top left finder are light.
	for i := 0; i <= 7; i++ {
		if c.Dark(7, i) || c.Dark(i, 7) {
			t.Fatalf("separator at %d is dark", i)
		}
	}
	for i := 8; i < n-8; i++ {
		if c.Dark(6, i) != (i%2 == 0) || c.Dark(i, 6) != (i%2 == 0) {
			t.Fatalf("timing module %d is wrong", i)
		}
	}
	if !c.Dark(8, n-8) {
		t.Fatal("dark module is light")
	}
}

// Round trip: the test decoder reads every version's code back to the same bytes, with the syndromes
// of every block zero.
func TestRoundTrip(t *testing.T) {
	rnd := rand.New(rand.NewSource(7))
	for v := 1; v <= maxVersion; v++ {
		for _, n := range []int{1, byteCapacity(v) / 2, byteCapacity(v)} {
			data := make([]byte, n)
			rnd.Read(data)
			c, err := Encode(data)
			if err != nil {
				t.Fatalf("version %d, %d bytes: %v", v, n, err)
			}
			got := decodeCode(t, c)
			if !bytes.Equal(got, data) {
				t.Fatalf("version %d, %d bytes: decoded text differs", v, n)
			}
		}
	}
}

// Text with the length of a pairing code, once per size class, round trips.
func TestRoundTripPairingLengths(t *testing.T) {
	for _, n := range []int{60, 150, 300} {
		data := bytes.Repeat([]byte("a"), n)
		c, err := Encode(data)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(decodeCode(t, c), data) {
			t.Fatalf("%d bytes: decoded text differs", n)
		}
	}
}
