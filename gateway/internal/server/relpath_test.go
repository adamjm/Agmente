package server

import (
	"strings"
	"testing"
)

func TestValidRelPath(t *testing.T) {
	good := []string{"a.txt", "dir/a.txt", "dir/.hidden", "naïve/café.md", "a..b", "...x"}
	bad := []string{
		"", "/etc/passwd", "../x", "a/../b", "a/..", "./a", "a/./b", "a//b", "a/", "a\\b",
		"a\x00b", "a\nb", "a\x7fb", "\u0085x", strings.Repeat("a", relPathMaxLen+1),
	}
	for _, p := range good {
		if !validRelPath(p) {
			t.Errorf("%q refused", p)
		}
	}
	for _, p := range bad {
		if validRelPath(p) {
			t.Errorf("%q accepted", p)
		}
	}
}
