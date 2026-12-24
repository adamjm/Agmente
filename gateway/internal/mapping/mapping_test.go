package mapping

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const sampleID = "0123456789abcdef0123456789abcdef"

const sampleMapping = `{
  "events": {"tool": "list_events", "args": {"day": "{day}"}, "list": "items",
    "fields": {"id": "eventId", "title": "summary", "start": "when.start", "end": "when.end",
      "location": "place", "people": "guests[].name", "video": "link"}},
  "tasks": {"tool": "list_tasks", "list": "tasks",
    "fields": {"id": "taskId", "title": "name", "due": "dueDate", "note": "notes", "done": "completed"}},
  "writes": {
    "task_add": {"tool": "add_task", "args": {"title": "{title}", "due": "{due}"}},
    "task_done": {"tool": "complete_task", "args": {"id": "{itemId}"}}
  }
}`

func TestMappingParseAcceptsSample(t *testing.T) {
	m, err := Parse([]byte(sampleMapping))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if m.Events == nil || m.Events.Tool != "list_events" || m.Events.Fields["start"] != "when.start" {
		t.Fatalf("events not read: %+v", m.Events)
	}
	if m.Tasks == nil || m.Tasks.List != "tasks" {
		t.Fatalf("tasks not read: %+v", m.Tasks)
	}
	if m.Writes["task_add"].Tool != "add_task" || m.Writes["task_done"].Tool != "complete_task" {
		t.Fatalf("writes not read: %+v", m.Writes)
	}
}

func TestMappingParseRefusals(t *testing.T) {
	cases := map[string]string{
		"unknown field":        `{"tasks": {"tool": "t", "fields": {"id": "a", "title": "b"}}, "extra": 1}`,
		"unknown read field":   `{"tasks": {"tool": "t", "fields": {"id": "a", "title": "b"}, "sort": "x"}}`,
		"read without tool":    `{"tasks": {"fields": {"id": "a", "title": "b"}}}`,
		"read without id":      `{"tasks": {"tool": "t", "fields": {"title": "b"}}}`,
		"read without title":   `{"tasks": {"tool": "t", "fields": {"id": "a"}}}`,
		"events without start": `{"events": {"tool": "t", "fields": {"id": "a", "title": "b"}}}`,
		"unknown write key":    `{"writes": {"task_delete": {"tool": "t"}}}`,
		"write without tool":   `{"writes": {"task_add": {"args": {}}}}`,
		"two JSON values":      `{"tasks": {"tool": "t", "fields": {"id": "a", "title": "b"}}} {}`,
		"not an object":        `["tasks"]`,
		"empty":                ``,
		"null":                 `null`,
		"invalid JSON":         `{"tasks": `,
		"fields wrong type":    `{"tasks": {"tool": "t", "fields": {"id": 3, "title": "b"}}}`,
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(src))
			if err == nil {
				t.Fatalf("Parse accepted %s", name)
			}
		})
	}
}

func TestMappingParseRefusesOversize(t *testing.T) {
	big := `{"tasks": {"tool": "t", "fields": {"id": "a", "title": "b"}}, "compose": {"x": {"y": "` +
		strings.Repeat("z", maxMappingBytes) + `"}}}`
	if _, err := Parse([]byte(big)); err == nil {
		t.Fatal("Parse accepted a mapping over 64 KiB")
	}
}

func TestMappingExpandWholeStringsOnly(t *testing.T) {
	args := map[string]any{
		"title":   "{title}",
		"partial": "Bring {title} home",
		"due":     "{due}",
		"nested":  map[string]any{"id": "{itemId}", "keep": "static"},
		"list":    []any{"{title}", "plain", "{missing}"},
	}
	got := Expand(args, map[string]string{"title": "Buy milk", "due": "", "itemId": "t-1"})
	want := map[string]any{
		"title":   "Buy milk",
		"partial": "Bring {title} home",
		"nested":  map[string]any{"id": "t-1", "keep": "static"},
		"list":    []any{"Buy milk", "plain"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Expand = %#v, want %#v", got, want)
	}
	if args["title"] != "{title}" {
		t.Fatal("Expand changed its input")
	}
}

func TestMappingExpandDropsMissingAndEmpty(t *testing.T) {
	got := Expand(map[string]any{"a": "{x}", "b": "{y}"}, map[string]string{"y": ""})
	if len(got) != 0 {
		t.Fatalf("Expand kept keys with no value: %#v", got)
	}
}

func TestMappingLoadSaveDelete(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "productivity", "mappings")
	if m, ok, err := Load(dir, sampleID); err != nil || ok {
		t.Fatalf("missing Load = %v, %v, %v; want false, nil", m, ok, err)
	}
	if err := Save(dir, sampleID, []byte(sampleMapping)); err != nil {
		t.Fatalf("Save: %v", err)
	}
	m, ok, err := Load(dir, sampleID)
	if err != nil || !ok || m.Tasks == nil {
		t.Fatalf("Load after Save = %v, %v, %v", m, ok, err)
	}
	info, err := os.Stat(filepath.Join(dir, sampleID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mapping mode = %v, want 0600", info.Mode().Perm())
	}
	dinfo, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if dinfo.Mode().Perm() != 0o700 {
		t.Fatalf("folder mode = %v, want 0700", dinfo.Mode().Perm())
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
	if err := Delete(dir, sampleID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, sampleID+".json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("file still there after Delete: %v", err)
	}
	if err := Delete(dir, sampleID); err != nil {
		t.Fatalf("Delete of a missing mapping: %v", err)
	}
}

func TestMappingSaveRefusesInvalid(t *testing.T) {
	dir := t.TempDir()
	if err := Save(dir, sampleID, []byte(`{"tasks": {"tool": "t"}}`)); err == nil {
		t.Fatal("Save accepted an invalid mapping")
	}
	if _, err := os.Stat(filepath.Join(dir, sampleID+".json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("an invalid mapping was written")
	}
}

func TestMappingRefusesBadIDs(t *testing.T) {
	dir := t.TempDir()
	bad := []string{"", "../x", "0123456789ABCDEF0123456789ABCDEF", "0123456789abcdef0123456789abcde",
		"0123456789abcdef0123456789abcdeg", "0123456789abcdef0123456789abcdef/../../x"}
	for _, id := range bad {
		if _, _, err := Load(dir, id); err == nil {
			t.Errorf("Load accepted id %q", id)
		}
		if err := Save(dir, id, []byte(sampleMapping)); err == nil {
			t.Errorf("Save accepted id %q", id)
		}
		if err := Delete(dir, id); err == nil {
			t.Errorf("Delete accepted id %q", id)
		}
	}
}

func TestMappingLoadRefusesHandEditedFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, sampleID+".json"), []byte(`{"bogus": true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(dir, sampleID); err == nil {
		t.Fatal("Load accepted a file Parse refuses")
	}
}

func TestMappingParseLimitMessageIsFixed(t *testing.T) {
	// A refusal names the problem, never the mapping's own text.
	_, err := Parse([]byte(`{"writes": {"task_delete": {"tool": "secret-tool-name"}}}`))
	if err == nil || strings.Contains(err.Error(), "secret-tool-name") {
		t.Fatalf("error = %v; must not echo the tool name", err)
	}
}
