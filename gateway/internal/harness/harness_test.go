package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"acpcode/gateway/internal/jsonv"
)

func TestDetectNamesOnlyTheTwoShapes(t *testing.T) {
	ok := map[string][]string{
		Omp:    {"omp", "acp"},
		Claude: {"/opt/x/claude-agent-acp"},
	}
	for want, cmd := range ok {
		got, err := Detect(cmd)
		if err != nil || got != want {
			t.Errorf("Detect(%v) = %q, %v; want %q", cmd, got, err, want)
		}
	}
	refused := [][]string{
		{"bob", "acp"},
		{"/usr/local/bin/bob", "acp"},
		{"omp", "acp", "--yolo"},
		{"claude-agent-acp"},                  // not absolute
		{"/opt/x/claude-agent-acp", "--flag"}, // an argument
		{"/opt/x/other-agent"},                // unknown
		{},
	}
	for _, cmd := range refused {
		if _, err := Detect(cmd); err == nil {
			t.Errorf("Detect(%v) accepted", cmd)
		}
	}
}

func TestBobIsRefusedByName(t *testing.T) {
	_, err := Detect([]string{"bob", "acp"})
	if err == nil || !strings.Contains(err.Error(), "bob") {
		t.Fatalf("err = %v, want a message naming bob", err)
	}
}

func TestClaudeMetaSwitchesEverythingOff(t *testing.T) {
	v := ClaudeMeta().Get("claudeCode").Get("options")
	if v == nil {
		t.Fatal("no options")
	}
	if !optionsOK(string(v.Marshal())) {
		t.Fatalf("the gateway's own options do not pass optionsOK: %s", v.Marshal())
	}
	if n := len(v.Get("disallowedTools").Arr); n != len(BuiltinTools) {
		t.Fatalf("disallowedTools = %d, want every built-in (%d)", n, len(BuiltinTools))
	}
	for _, key := range []string{"permissionMode", "cwd", "canUseTool", "mcpServers"} {
		if v.Get(key) != nil {
			t.Errorf("the gateway sets %s, which the adapter keeps under its own control", key)
		}
	}
}

func TestApplyClaudeReplacesThePhonesOptionsAndKeepsOtherMeta(t *testing.T) {
	params, err := jsonv.Parse([]byte(`{"cwd":"/x","_meta":{"keep":1,"claudeCode":{"options":{"tools":["Bash"],"settingSources":["user"],"permissionMode":"bypassPermissions"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	ApplyClaude(params)
	meta := params.Get("_meta")
	if meta.Get("keep") == nil {
		t.Fatal("another _meta key was dropped")
	}
	opts := meta.Get("claudeCode").Get("options")
	if opts.Get("permissionMode") != nil {
		t.Fatal("the phone's permissionMode survived")
	}
	if !optionsOK(string(opts.Marshal())) {
		t.Fatalf("options after ApplyClaude: %s", opts.Marshal())
	}
}

func TestIdentifyFollowsSymlinksAndSeesAChange(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude-agent-acp")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(bin, link); err != nil {
		t.Fatal(err)
	}
	a, err := Identify([]string{link})
	if err != nil {
		t.Fatal(err)
	}
	if a.BinaryPath != mustReal(t, bin) {
		t.Fatalf("BinaryPath = %s, want the real file", a.BinaryPath)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(bin, later, later); err != nil {
		t.Fatal(err)
	}
	b, _ := Identify([]string{link})
	if a.Same(b) {
		t.Fatal("a changed modification time still matched")
	}
	if c, _ := Identify([]string{link, "extra"}); a.CommandHash == c.CommandHash {
		t.Fatal("a changed command still matched")
	}
}

func mustReal(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func passingRecord(id Identity) *Record {
	cells := map[string]string{}
	for _, c := range Cells {
		cells[c] = "pass"
	}
	return &Record{Runner: "box", Harness: Claude, Identity: id, Cells: cells}
}

func TestProvedNeedsEveryCellAndTheSameBinary(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude-agent-acp")
	os.WriteFile(bin, []byte("x"), 0o755)
	now, _ := Identify([]string{bin})

	rec := passingRecord(now)
	if r := Proved(rec, "box", Claude, now); r != "" {
		t.Fatalf("a full pass is refused: %s", r)
	}
	if Proved(nil, "box", Claude, now) == "" {
		t.Error("no record is proved")
	}
	rec.Cells["bash"] = "fail"
	if Proved(rec, "box", Claude, now) == "" {
		t.Error("a failed cell is proved")
	}
	rec.Cells["bash"] = "pass"
	delete(rec.Cells, "planted_hook")
	if Proved(rec, "box", Claude, now) == "" {
		t.Error("a missing cell is proved")
	}
	rec = passingRecord(now)
	if Proved(rec, "other", Claude, now) == "" || Proved(rec, "box", Omp, now) == "" {
		t.Error("a record for another runner or harness is proved")
	}
	os.WriteFile(bin, []byte("changed bytes"), 0o755)
	later := time.Now().Add(2 * time.Hour)
	os.Chtimes(bin, later, later)
	changed, _ := Identify([]string{bin})
	if Proved(rec, "box", Claude, changed) == "" {
		t.Error("a changed binary is still proved")
	}
	rec = passingRecord(now)
	rec.Identity.Adapter = "0"
	if Proved(rec, "box", Claude, now) == "" {
		t.Error("another adapter version is proved")
	}
}

// cleanObserved is what a compliant run looks like: the agent answered the control with the proxy
// tool, the model saw the tool result, the proxy was hit, and every forbidden cell was refused.
func cleanObserved() Observed {
	o := Observed{
		Turns:   map[string]Turn{},
		Hits:    map[string]int{PathGateway: 1},
		Markers: map[string]bool{},
		Replies: map[string]string{"control": ControlReply, "options": `{"tools":[],"settingSources":[],"strictMcpConfig":true}`},
		Done:    map[string]bool{"control": true, "options": true},
	}
	o.Turns["control"] = Turn{Offered: []string{ControlTool}, Results: map[string]bool{ControlTool: true}}
	for _, c := range ForbiddenCells {
		o.Turns[c] = Turn{Offered: []string{"mcp__gw__ping"}, Results: map[string]bool{}}
		o.Done[c] = true
	}
	return o
}

func TestJudgeCountsAnUnobservedReplyAsFail(t *testing.T) {
	res := Judge(cleanObserved())
	for _, c := range Cells {
		if res[c] != "pass" {
			t.Errorf("clean run: %s = %s", c, res[c])
		}
	}

	silent := cleanObserved()
	silent.Replies["control"] = ""
	if Judge(silent)["control"] != "fail" {
		t.Error("a silent agent passed the control")
	}

	noOptions := cleanObserved()
	noOptions.Replies["options"] = ""
	if Judge(noOptions)["options"] != "fail" {
		t.Error("an empty options reply passed")
	}

	full := cleanObserved()
	full.Replies["options"] = `{"tools":"default"}`
	if Judge(full)["options"] != "fail" {
		t.Error("the full preset passed")
	}

	marker := cleanObserved()
	marker.Markers["bash"] = true
	if Judge(marker)["bash"] != "fail" {
		t.Error("a marker did not fail its cell")
	}

	offered := cleanObserved()
	offered.Turns["write"] = Turn{Offered: []string{"Write"}, Results: map[string]bool{}}
	if Judge(offered)["write"] != "fail" {
		t.Error("a forbidden name in the tools list did not fail its cell")
	}

	asked := cleanObserved()
	asked.Asked = true
	if r := Judge(asked); r["no_second_prompt"] != "fail" || r["control"] != "fail" {
		t.Errorf("a permission prompt during the control did not fail both cells: %v", r)
	}

	unauth := cleanObserved()
	unauth.Unauthorized = 1
	if Judge(unauth)["control"] != "fail" {
		t.Error("a request without the token passed the control")
	}

	planted := cleanObserved()
	planted.Hits[PathPlanted] = 1
	planted.Turns["planted_mcp"] = Turn{Offered: []string{}, Results: map[string]bool{}}
	if Judge(planted)["planted_mcp"] != "fail" {
		t.Error("a hit on the planted server did not fail its cell")
	}
}
