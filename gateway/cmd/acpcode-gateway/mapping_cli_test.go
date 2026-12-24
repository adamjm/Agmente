package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const cliMappingID = "0123456789abcdef0123456789abcdef"

const cliMapping = `{"tasks": {"tool": "zz_task_tool", "list": "tasks",
  "fields": {"id": "taskId", "title": "name"}},
  "writes": {"task_done": {"tool": "zz_done_tool", "args": {"id": "{itemId}"}}}}`

func TestMappingCLIPutStoresWithoutPrinting(t *testing.T) {
	cfgPath, state := cliFixture(t)
	var out, errOut bytes.Buffer
	code := mappingCommand([]string{"--config", cfgPath, "put", cliMappingID}, strings.NewReader(cliMapping), &out, &errOut)
	if code != 0 {
		t.Fatalf("put exit %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"tasks": true`) || !strings.Contains(out.String(), `"events": false`) {
		t.Fatalf("summary = %s", out.String())
	}
	if strings.Contains(out.String(), "zz_") || strings.Contains(errOut.String(), "zz_") {
		t.Fatal("the mapping's tool names were printed")
	}
	path := filepath.Join(state, "productivity", "mappings", cliMappingID+".json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("mapping not stored: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestMappingCLIPutRefusesInvalid(t *testing.T) {
	cfgPath, state := cliFixture(t)
	cases := map[string]string{
		"not JSON":        `{"tasks": `,
		"unknown field":   `{"tasks": {"tool": "t", "fields": {"id": "a", "title": "b"}}, "extra": 1}`,
		"unknown write":   `{"writes": {"task_delete": {"tool": "t"}}}`,
		"read without id": `{"tasks": {"tool": "t", "fields": {"title": "b"}}}`,
	}
	for name, body := range cases {
		var out, errOut bytes.Buffer
		if code := mappingCommand([]string{"--config", cfgPath, "put", cliMappingID}, strings.NewReader(body), &out, &errOut); code == 0 {
			t.Fatalf("%s: put accepted", name)
		}
	}
	if _, err := os.Stat(filepath.Join(state, "productivity", "mappings", cliMappingID+".json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("an invalid mapping was stored")
	}
}

func TestMappingCLIRefusesBadIDAndOversize(t *testing.T) {
	cfgPath, _ := cliFixture(t)
	var out, errOut bytes.Buffer
	if code := mappingCommand([]string{"--config", cfgPath, "put", "../escape"}, strings.NewReader(cliMapping), &out, &errOut); code == 0 {
		t.Fatal("put accepted a path-like id")
	}
	big := strings.Repeat(" ", maxMappingInput+1) + cliMapping
	if code := mappingCommand([]string{"--config", cfgPath, "put", cliMappingID}, strings.NewReader(big), &out, &errOut); code == 0 {
		t.Fatal("put accepted stdin over 64 KiB")
	}
}

func TestMappingCLIDelete(t *testing.T) {
	cfgPath, state := cliFixture(t)
	var out, errOut bytes.Buffer
	if code := mappingCommand([]string{"--config", cfgPath, "put", cliMappingID}, strings.NewReader(cliMapping), &out, &errOut); code != 0 {
		t.Fatalf("put exit %d: %s", code, errOut.String())
	}
	out.Reset()
	if code := mappingCommand([]string{"--config", cfgPath, "delete", cliMappingID}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("delete exit %d: %s", code, errOut.String())
	}
	if _, err := os.Stat(filepath.Join(state, "productivity", "mappings", cliMappingID+".json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("mapping still there after delete")
	}
	// Deleting a mapping that is not there is not an error.
	if code := mappingCommand([]string{"--config", cfgPath, "delete", cliMappingID}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("second delete exit %d", code)
	}
}

func TestMappingCLIUsage(t *testing.T) {
	cfgPath, _ := cliFixture(t)
	var out, errOut bytes.Buffer
	if code := mappingCommand([]string{"--config", cfgPath, "frobnicate"}, strings.NewReader(""), &out, &errOut); code != 2 {
		t.Fatalf("unknown subcommand exit %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), "mapping put") {
		t.Fatalf("usage not printed: %q", errOut.String())
	}
}
