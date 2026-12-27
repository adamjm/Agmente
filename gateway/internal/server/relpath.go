package server

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// relPathMaxLen is the longest project-relative path the files2 methods accept, in bytes.
const relPathMaxLen = 1024

// validRelPath is true for a clean path relative to the project root: no leading "/", no empty,
// "." or ".." component, no control character, no backslash, at most 1024 bytes.
func validRelPath(rel string) bool {
	if rel == "" || len(rel) > relPathMaxLen || !utf8.ValidString(rel) || strings.HasPrefix(rel, "/") {
		return false
	}
	for _, r := range rel {
		if unicode.IsControl(r) || r == '\\' {
			return false
		}
	}
	for _, part := range strings.Split(rel, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}
