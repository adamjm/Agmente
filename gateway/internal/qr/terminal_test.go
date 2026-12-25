package qr

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
)

var ansi = regexp.MustCompile("\x1b\\[[0-9;]*m")

// The terminal text, read back with the half-block glyphs, gives the same matrix and decodes.
func TestTerminalRoundTrip(t *testing.T) {
	data := []byte("acpcode-pair:1?u=wss%3A%2F%2Fgateway.example%3A8443&t=abc")
	c, err := Encode(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, color := range []bool{false, true} {
		text := Terminal(c, color)
		if color != strings.Contains(text, "\x1b[30;47m") {
			t.Fatalf("color %v: escape codes present = %v", color, !color)
		}
		plain := ansi.ReplaceAllString(text, "")
		back := readHalfBlocks(t, plain, c.Size())
		if !bytes.Equal(decodeCode(t, back), data) {
			t.Fatalf("color %v: the terminal text does not decode to the same data", color)
		}
	}
}

// readHalfBlocks rebuilds the code from terminal lines, checking the quiet zone of four modules.
func readHalfBlocks(t *testing.T, text string, size int) *Code {
	t.Helper()
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	n := size + 8
	if len(lines) != (n+1)/2 {
		t.Fatalf("%d lines, want %d", len(lines), (n+1)/2)
	}
	dark := make([][]bool, size)
	for i := range dark {
		dark[i] = make([]bool, size)
	}
	for row, line := range lines {
		cells := []rune(line)
		if len(cells) != n {
			t.Fatalf("line %d has %d cells, want %d", row, len(cells), n)
		}
		for col, r := range cells {
			top := r == '█' || r == '▀'
			bottom := r == '█' || r == '▄'
			for k, on := range []bool{top, bottom} {
				y := row*2 + k - 4
				x := col - 4
				inside := x >= 0 && y >= 0 && x < size && y < size
				if !inside {
					if on {
						t.Fatalf("dark cell outside the code at %d,%d", x, y)
					}
					continue
				}
				dark[y][x] = on
			}
		}
	}
	return &Code{Version: (size - 17) / 4, size: size, dark: dark}
}
