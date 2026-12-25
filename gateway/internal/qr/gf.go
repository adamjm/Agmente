package qr

// GF(256) with the QR polynomial 0x11D, for Reed-Solomon error correction.
var (
	gfExp [512]byte
	gfLog [256]byte
)

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		gfExp[i] = byte(x)
		gfLog[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11D
		}
	}
	for i := 255; i < 512; i++ {
		gfExp[i] = gfExp[i-255]
	}
}

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExp[int(gfLog[a])+int(gfLog[b])]
}

// polyMul multiplies two polynomials, highest degree first.
func polyMul(a, b []byte) []byte {
	r := make([]byte, len(a)+len(b)-1)
	for i, x := range a {
		for j, y := range b {
			r[i+j] ^= gfMul(x, y)
		}
	}
	return r
}

// rsGenerator is the generator polynomial of the given degree: the product of (x - alpha^i).
// It has degree+1 coefficients, highest first, with a leading 1.
func rsGenerator(degree int) []byte {
	g := []byte{1}
	for i := 0; i < degree; i++ {
		g = polyMul(g, []byte{1, gfExp[i]})
	}
	return g
}

// rsRemainder returns the error correction codewords of data: the remainder of data * x^n divided by
// the generator, where n = len(gen) - 1.
func rsRemainder(data, gen []byte) []byte {
	n := len(gen) - 1
	rem := make([]byte, n)
	for _, d := range data {
		factor := d ^ rem[0]
		copy(rem, rem[1:])
		rem[n-1] = 0
		for i := 0; i < n; i++ {
			rem[i] ^= gfMul(gen[i+1], factor)
		}
	}
	return rem
}
