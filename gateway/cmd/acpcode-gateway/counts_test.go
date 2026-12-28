package main

import (
	"bytes"
	"strings"
	"testing"
)

// docs/design/simplify-plan.md 5.4 promises four commands. The help a person sees is counted, so a
// command added to the list fails here until the number is changed on purpose (D-181). The other
// counts are in internal/config.
func TestShortFormatCounts(t *testing.T) {
	var help bytes.Buffer
	printHelp(&help)
	_, list, found := strings.Cut(help.String(), "\nCommands:\n")
	list, _, ended := strings.Cut(list, "\n\n")
	if !found || !ended {
		t.Fatalf("the help has no command list: %q", help.String())
	}
	var listed []string
	for _, line := range strings.Split(list, "\n") {
		if name, _, _ := strings.Cut(strings.TrimSpace(line), " "); name != "help" {
			listed = append(listed, name)
		}
	}
	if len(listed) != 4 {
		t.Errorf("commands the help lists = %d, want 4 (plus help): %v", len(listed), listed)
	}
}
