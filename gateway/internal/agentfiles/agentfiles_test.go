package agentfiles

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// mkFolder writes the given files (relative path to text) under a new temporary folder.
func mkFolder(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const goodAgent = `{
  "name": "Morning mail",
  "description": "Summarise the last 8 hours",
  "schedule": {"days": [1, 2, 3, 4, 5], "times": ["07:00"]},
  "timezone": "Europe/London",
  "servers": ["mail"],
  "tools": [{"name": "mail-reader", "command": "node", "entry": "server.mjs", "allowedDomains": ["mail.example.com"]}]
}`

func goodFolder(t *testing.T) string {
	return mkFolder(t, map[string]string{
		"agent.json":                   goodAgent,
		"agent.md":                     "Read the mail and summarise it.",
		"skills/summary/SKILL.md":      "How to summarise.",
		"tools/mail-reader/server.mjs": "// reads mail\n",
	})
}

func problemReasons(p Parsed) map[string]bool {
	out := map[string]bool{}
	for _, pr := range p.Problems {
		out[pr.Reason] = true
	}
	return out
}

func TestGoodFolderPasses(t *testing.T) {
	p, err := Check(goodFolder(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Problems) != 0 {
		t.Fatalf("problems: %+v", p.Problems)
	}
	if p.Agent.Name != "Morning mail" || p.Schedule.Times[0] != "07:00" || len(p.Skills) != 1 || p.Skills[0].Name != "summary" {
		t.Fatalf("parsed: %+v", p.Agent)
	}
	if len(p.Folder.Hash) != 64 {
		t.Fatalf("hash: %q", p.Folder.Hash)
	}
}

func TestHashChangesWithAnyByte(t *testing.T) {
	dir := goodFolder(t)
	a, _ := ReadFolder(dir)
	if err := os.WriteFile(filepath.Join(dir, "agent.md"), []byte("Read the mail and summarise it!"), 0o644); err != nil {
		t.Fatal(err)
	}
	b, _ := ReadFolder(dir)
	if a.Hash == b.Hash {
		t.Fatal("a changed byte must change the hash")
	}
}

func TestLinkIsRefused(t *testing.T) {
	dir := goodFolder(t)
	if err := os.Symlink("/etc/hosts", filepath.Join(dir, "leak.md")); err != nil {
		t.Fatal(err)
	}
	p, err := Check(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !problemReasons(p)["link"] {
		t.Fatalf("want a link problem, got %+v", p.Problems)
	}
	for _, f := range p.Folder.Files {
		if f.Path == "leak.md" {
			t.Fatal("a link's target must not be read")
		}
	}
}

func TestLinkedFolderIsRefused(t *testing.T) {
	real := goodFolder(t)
	base := t.TempDir()
	link := filepath.Join(base, "agent")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFolder(link); err == nil {
		t.Fatal("a folder that is itself a link must be refused")
	}
}

func TestFIFOIsRefusedAndDoesNotHang(t *testing.T) {
	dir := goodFolder(t)
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe.md"), 0o600); err != nil {
		t.Skip("mkfifo: ", err)
	}
	p, err := Check(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !problemReasons(p)["not_regular"] {
		t.Fatalf("want not_regular, got %+v", p.Problems)
	}
}

func TestHiddenAndNodeModulesRefused(t *testing.T) {
	dir := goodFolder(t)
	os.WriteFile(filepath.Join(dir, ".env"), []byte("X=1"), 0o644)
	os.MkdirAll(filepath.Join(dir, "node_modules", "x"), 0o755)
	os.WriteFile(filepath.Join(dir, "node_modules", "x", "i.js"), []byte("1"), 0o644)
	p, _ := Check(dir)
	r := problemReasons(p)
	if !r["hidden"] || !r["node_modules"] {
		t.Fatalf("want hidden and node_modules, got %+v", p.Problems)
	}
}

func TestNamesDifferingOnlyInCaseRefused(t *testing.T) {
	dir := mkFolder(t, map[string]string{"agent.json": goodAgent, "agent.md": "x", "Notes.md": "a"})
	if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) < 4 {
		t.Skip("this file system does not keep two names that differ only in case")
	}
	p, _ := Check(dir)
	if !problemReasons(p)["duplicate_name"] {
		t.Fatalf("want duplicate_name, got %+v", p.Problems)
	}
}

func TestBadNamesRefused(t *testing.T) {
	long := strings.Repeat("a", 101) + ".md"
	dir := mkFolder(t, map[string]string{"agent.json": goodAgent, "agent.md": "x", "sp ace.md": "a", long: "b"})
	p, _ := Check(dir)
	if !problemReasons(p)["name"] {
		t.Fatalf("want name problems, got %+v", p.Problems)
	}
}

func TestTooLargeFileRefusedWhileReading(t *testing.T) {
	big := strings.Repeat("a", MaxFileBytes+1)
	dir := mkFolder(t, map[string]string{"agent.json": goodAgent, "agent.md": "x", "big.md": big})
	p, _ := Check(dir)
	if !problemReasons(p)["too_large"] {
		t.Fatalf("want too_large, got %+v", p.Problems)
	}
	for _, f := range p.Folder.Files {
		if f.Path == "big.md" {
			t.Fatal("an oversized file must not be kept")
		}
	}
}

func TestTooManyFilesRefused(t *testing.T) {
	files := map[string]string{"agent.json": goodAgent, "agent.md": "x"}
	for i := 0; i < MaxFiles+5; i++ {
		files[filepathName(i)] = "a"
	}
	dir := mkFolder(t, files)
	p, _ := Check(dir)
	if !problemReasons(p)["too_many_files"] {
		t.Fatalf("want too_many_files, got %d problems", len(p.Problems))
	}
}

func filepathName(i int) string {
	return "n" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + itoa(i) + ".txt"
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

func TestHiddenCharacterIsAProblem(t *testing.T) {
	cases := map[string]string{
		"bidi":    "safe \u202e txt",
		"zero":    "a\u200bb",
		"control": "a\x07b",
	}
	for name, text := range cases {
		t.Run(name, func(t *testing.T) {
			dir := mkFolder(t, map[string]string{"agent.json": goodAgent, "agent.md": text})
			p, _ := Check(dir)
			if !problemReasons(p)["hidden_character"] {
				t.Fatalf("want hidden_character, got %+v", p.Problems)
			}
		})
	}
}

func TestBinaryFileIsFlaggedNotRefusedOutsideAgentFiles(t *testing.T) {
	dir := mkFolder(t, map[string]string{"agent.json": goodAgent, "agent.md": "x", "tools/mail-reader/server.mjs": "y"})
	os.WriteFile(filepath.Join(dir, "tools", "mail-reader", "blob.bin"), []byte{0xff, 0xfe, 0x00}, 0o644)
	f, _ := ReadFolder(dir)
	found := false
	for _, x := range f.Files {
		if strings.HasSuffix(x.Path, "blob.bin") {
			found = x.Binary
		}
	}
	if !found {
		t.Fatal("a file that is not UTF-8 must be marked binary")
	}
}

func TestAgentJSONIsStrict(t *testing.T) {
	cases := map[string]string{
		"unknown key":   strings.Replace(goodAgent, `"servers"`, `"extra": 1, "servers"`, 1),
		"duplicate key": strings.Replace(goodAgent, `"servers"`, `"name": "again", "servers"`, 1),
		"bad tool name": strings.Replace(goodAgent, `"mail-reader"`, `"Mail_Reader"`, 1),
		"bad command":   strings.Replace(goodAgent, `"node"`, `"sh"`, 1),
		"bad zone":      strings.Replace(goodAgent, `"Europe/London"`, `"Nowhere/City"`, 1),
		"bad domain":    strings.Replace(goodAgent, `"mail.example.com"`, `"*.example.com"`, 1),
		"trailing":      goodAgent + " {}",
	}
	for name, text := range cases {
		t.Run(name, func(t *testing.T) {
			dir := mkFolder(t, map[string]string{"agent.json": text, "agent.md": "x"})
			p, _ := Check(dir)
			if len(p.Problems) == 0 {
				t.Fatal("want a problem")
			}
		})
	}
}

func TestToolFolderAndEntryMustExist(t *testing.T) {
	dir := mkFolder(t, map[string]string{"agent.json": goodAgent, "agent.md": "x"})
	p, _ := Check(dir)
	r := problemReasons(p)
	if !r["tool_missing"] {
		t.Fatalf("want tool_missing, got %+v", p.Problems)
	}
	dir = mkFolder(t, map[string]string{"agent.json": goodAgent, "agent.md": "x", "tools/mail-reader/other.mjs": "x"})
	p, _ = Check(dir)
	if !problemReasons(p)["tool_entry"] {
		t.Fatalf("want tool_entry, got %+v", p.Problems)
	}
}

func TestUnexpectedTopLevelFileRefused(t *testing.T) {
	dir := goodFolder(t)
	os.WriteFile(filepath.Join(dir, "run.sh"), []byte("x"), 0o644)
	p, _ := Check(dir)
	if !problemReasons(p)["unexpected"] {
		t.Fatalf("want unexpected, got %+v", p.Problems)
	}
}

func TestVerifyTreeDetectsChangeAndWrite(t *testing.T) {
	dir := goodFolder(t)
	f, err := ReadFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	stored := t.TempDir()
	tool := filepath.Join(stored, "tool")
	t.Cleanup(func() {
		filepath.Walk(tool, func(p string, _ os.FileInfo, _ error) error { return os.Chmod(p, 0o700) })
	})
	os.MkdirAll(filepath.Join(tool, "x"), 0o700)
	os.WriteFile(filepath.Join(tool, "server.mjs"), []byte("// reads mail\n"), 0o400)
	os.WriteFile(filepath.Join(tool, "x", "y.txt"), []byte("y"), 0o400)
	os.Chmod(filepath.Join(tool, "x"), 0o500)
	os.Chmod(tool, 0o500)
	got, _ := ReadFolder(tool)
	if err := VerifyTree(tool, got.Hash); err != nil {
		t.Fatalf("a stored folder that matches must verify: %v", err)
	}
	// A writable file is refused even when the bytes match.
	os.Chmod(filepath.Join(tool, "server.mjs"), 0o600)
	if err := VerifyTree(tool, got.Hash); err == nil {
		t.Fatal("a writable file must be refused")
	}
	os.Chmod(filepath.Join(tool, "server.mjs"), 0o400)
	if err := VerifyTree(tool, f.Hash); err == nil {
		t.Fatal("a different hash must be refused")
	}
}
