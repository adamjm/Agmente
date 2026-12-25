package qr

import "strings"

// Terminal draws the code as text, two module rows to a line, with Unicode half blocks. The quiet zone
// of four light modules is drawn on every side. With color, the text is black on white, set with
// explicit ANSI colours, so it scans the same in light and dark terminals.
func Terminal(c *Code, color bool) string {
	const quiet = 4
	n := c.size + 2*quiet
	dark := func(x, y int) bool {
		x, y = x-quiet, y-quiet
		return x >= 0 && y >= 0 && x < c.size && y < c.size && c.dark[y][x]
	}
	var b strings.Builder
	if color {
		b.WriteString("\x1b[30;47m")
	}
	for y := 0; y < n; y += 2 {
		for x := 0; x < n; x++ {
			switch top, bottom := dark(x, y), dark(x, y+1); {
			case top && bottom:
				b.WriteString("█")
			case top:
				b.WriteString("▀")
			case bottom:
				b.WriteString("▄")
			default:
				b.WriteString(" ")
			}
		}
		b.WriteString("\n")
	}
	if color {
		b.WriteString("\x1b[0m")
	}
	return b.String()
}
