package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/devicekeys"
	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/upstream"
)

// testPhone is the device whose enrolled key signs the builder's imports in these tests.
const testPhone = "phone"

var phoneWho = audit.Who{Identity: "owner", Scope: config.ScopeFull, Device: testPhone}

// builderKeys holds the key each test server enrolled. A server's key is enrolled once, as the host
// does with enrol-device, so the import is signed for real and checked by devicekeys.
var builderKeys = map[*Server]*ecdsa.PrivateKey{}

func enrolBuilderPhone(t *testing.T, s *Server) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	spki, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.EnrolDeviceKey(context.Background(), testPhone, spki, time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	builderKeys[s] = priv
	t.Cleanup(func() { delete(builderKeys, s) })
}

// importSignature is what the app sends: ECDSA P-256 over SHA-256 of the signed message, DER encoded.
func importSignature(t *testing.T, s *Server, priv *ecdsa.PrivateKey, device, hash string) map[string]any {
	t.Helper()
	gw, err := s.store.GatewayID(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatal(err)
	}
	nonce := hex.EncodeToString(raw[:])
	expires := time.Now().Add(5 * time.Minute).Unix()
	msg, err := devicekeys.Message(gw, actionAgentImport, hash, device, nonce, expires)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(msg)
	sig, err := ecdsa.SignASN1(rand.Reader, priv, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{"nonce": nonce, "sig": base64.StdEncoding.EncodeToString(sig), "expires": expires}
}

// signImportParams adds a signature from the server's enrolled key, unless the test set one itself.
func signImportParams(t *testing.T, s *Server, params string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(params), &m); err != nil {
		t.Fatal(err)
	}
	if _, has := m["signature"]; has {
		return params
	}
	priv := builderKeys[s]
	if priv == nil {
		t.Fatal("no device key is enrolled on this server")
	}
	hash, _ := m["hash"].(string)
	m["signature"] = importSignature(t, s, priv, testPhone, hash)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// importMail checks and imports the morning-mail agent with a valid signature.
func importMail(t *testing.T, s *Server) map[string]any {
	t.Helper()
	hash := checkHash(t, s, "morning-mail")
	res, rerr := callBuilder(t, s, "_acpcode/builder/import", `{"slug":"morning-mail","hash":"`+hash+`"}`)
	if rerr != nil {
		t.Fatalf("import: %+v", rerr)
	}
	return res.(map[string]any)
}

// mailTool is the catalogue entry of the mail-reader tool that morning-mail imported.
func mailTool(t *testing.T, s *Server) mcpservers.Entry {
	t.Helper()
	entries, err := s.library().Entries()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name == "mail-reader" && e.Source == "agent:morning-mail" {
			return e
		}
	}
	t.Fatal("the mail-reader tool is not in the MCP list")
	return mcpservers.Entry{}
}

func changeMailCode(t *testing.T, root, text string) {
	t.Helper()
	p := filepath.Join(root, agentsFolderName, "morning-mail", "tools", "mail-reader", "server.mjs")
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestImportRefusesAKeyThatIsNotEnrolled: a signature from another key stores nothing.
func TestImportRefusesAKeyThatIsNotEnrolled(t *testing.T) {
	s, _, root := builderFix(t)
	writeAgent(t, root, "", mailFiles())
	hash := checkHash(t, s, "morning-mail")
	other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"slug": "morning-mail", "hash": hash, "signature": importSignature(t, s, other, testPhone, hash)}
	b, _ := json.Marshal(params)
	if _, rerr := callBuilder(t, s, "_acpcode/builder/import", string(b)); rerr == nil {
		t.Fatal("a signature from a key that is not enrolled was accepted")
	}
	if _, err := os.Stat(filepath.Join(s.cfg.StateDir, "agent-tools")); !os.IsNotExist(err) {
		t.Fatal("a refused import stored a tool folder")
	}
}

// TestScheduleKindsAreChecked: the four kinds pass check; a key that does not belong to its kind and
// a once date already past are problems, and import refuses the past date as save does.
func TestScheduleKindsAreChecked(t *testing.T) {
	s, _, root := builderFix(t)
	agentJSON := func(sched string) map[string]string {
		return map[string]string{
			"morning-mail/agent.json": `{"name":"Morning mail","description":"Reads mail","schedule":` + sched + `,"servers":[],"tools":[]}`,
			"morning-mail/agent.md":   "Read the mail.",
		}
	}
	problemsOf := func(t *testing.T, sched string) []string {
		t.Helper()
		writeAgent(t, root, "", agentJSON(sched))
		res, rerr := callBuilder(t, s, "_acpcode/builder/check", `{"slug":"morning-mail"}`)
		if rerr != nil {
			t.Fatalf("check: %+v", rerr)
		}
		return res.(map[string]any)["problems"].([]string)
	}
	for name, sched := range map[string]string{
		"weekly":   `{"days":[1,2,3,4,5],"times":["07:00"]}`,
		"interval": `{"kind":"interval","days":[1,2,3,4,5],"everyMinutes":30,"from":"08:00","to":"18:00"}`,
		"monthly":  `{"kind":"monthly","monthDays":[1,15],"times":["09:00"]}`,
		"once":     `{"kind":"once","date":"2100-01-04","time":"09:00"}`,
	} {
		if p := problemsOf(t, sched); len(p) != 0 {
			t.Errorf("%s: want no problems, got %v", name, p)
		}
	}
	if p := problemsOf(t, `{"kind":"once","date":"2020-01-04","time":"09:00"}`); len(p) != 1 || !strings.Contains(p[0], "future") {
		t.Errorf("a past once date: want one problem about the future, got %v", p)
	}
	if p := problemsOf(t, `{"kind":"once","date":"2100-01-04","time":"09:00","days":[1]}`); len(p) == 0 {
		t.Error("a key that belongs to another kind was accepted")
	}
	writeAgent(t, root, "", agentJSON(`{"kind":"once","date":"2020-01-04","time":"09:00"}`))
	hash := checkHash(t, s, "morning-mail")
	_, rerr := callBuilder(t, s, "_acpcode/builder/import", `{"slug":"morning-mail","hash":"`+hash+`"}`)
	if rerr == nil || rerr.Data == nil {
		t.Fatalf("import of a past once date: want a refusal, got %+v", rerr)
	}
}

// TestChangedCodeResetsToolRules: a tool set to Runs and reversible is Off and not reversible once
// its code changes, and that happens during the import, before the new code can start.
func TestChangedCodeResetsToolRules(t *testing.T) {
	s, _, root := builderFix(t)
	writeAgent(t, root, "", mailFiles())
	importMail(t, s)
	ctx := context.Background()
	id := mailTool(t, s).ID
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.store.UpsertTools(ctx, id, []store.ToolInput{{Name: "mail-reader", Title: "Mail", InputSchema: "{}", SchemaHash: "h1"}}, now, "test"); err != nil {
		t.Fatal(err)
	}
	rev, err := s.store.SourceRevision(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err := s.store.SetToolRules(ctx, id, rev, []store.RuleChange{{Name: "mail-reader", Rule: store.RuleRuns, ReviewedHash: "h1", Reversible: &yes}}, now, "test"); err != nil {
		t.Fatalf("set Runs: %v", err)
	}
	changeMailCode(t, root, "// reads mail, changed\n")
	importMail(t, s)
	tools, err := s.store.ListTools(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools {
		if tl.Name == "mail-reader" && (tl.Rule != store.RuleOff || tl.Reversible) {
			t.Fatalf("after changed code: rule %q reversible %v, want off and not reversible", tl.Rule, tl.Reversible)
		}
	}
}

// TestNewCodeGetsANewHome: the tool's HOME is keyed by its entry and its code hash. Changed code
// gets a new, empty HOME, and the old one is removed on import.
func TestNewCodeGetsANewHome(t *testing.T) {
	s, _, root := builderFix(t)
	writeAgent(t, root, "", mailFiles())
	importMail(t, s)
	e := mailTool(t, s)
	oldHome := filepath.Join(s.cfg.StateDir, "mcp-home", upstream.HomeName(e.ID, e.ToolDir))
	if err := os.MkdirAll(oldHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldHome, "state"), []byte("kept by the old code"), 0o600); err != nil {
		t.Fatal(err)
	}
	changeMailCode(t, root, "// reads mail, changed\n")
	importMail(t, s)
	e2 := mailTool(t, s)
	if e2.ToolDir == e.ToolDir {
		t.Fatal("changed code kept the old tool folder")
	}
	if _, err := os.Stat(oldHome); !os.IsNotExist(err) {
		t.Fatal("the old HOME of changed code was not removed")
	}
	if upstream.HomeName(e2.ID, e2.ToolDir) == upstream.HomeName(e.ID, e.ToolDir) {
		t.Fatal("changed code has the same HOME key as the old code")
	}
}

// TestCheckTextIsWhatImportStores: each text file check returns is stored byte for byte: the
// instructions and skills in the routine version, and the tool's code in its stored folder.
func TestCheckTextIsWhatImportStores(t *testing.T) {
	s, _, root := builderFix(t)
	files := mailFiles()
	files["morning-mail/skills/triage/SKILL.md"] = "---\nname: triage\n---\nSort the mail by sender.\n"
	writeAgent(t, root, "", files)
	res, rerr := callBuilder(t, s, "_acpcode/builder/check", `{"slug":"morning-mail"}`)
	if rerr != nil {
		t.Fatalf("check: %+v", rerr)
	}
	checked := map[string]string{}
	for _, row := range res.(map[string]any)["files"].([]map[string]any) {
		if c, ok := row["content"].(string); ok {
			checked[row["path"].(string)] = c
		}
	}
	imported := importMail(t, s)
	rec, err := s.loadImports()
	if err != nil {
		t.Fatal(err)
	}
	routineID := imported["routineId"].(string)
	versions, err := s.store.RoutineVersions(context.Background(), routineID)
	if err != nil {
		t.Fatal(err)
	}
	digest := ""
	for _, v := range versions {
		if v.Version == rec.Agents["morning-mail"].Version {
			digest = v.SHA256
		}
	}
	agent, skill, extras, err := s.readRoutineVersion(routineID, rec.Agents["morning-mail"].Version, digest)
	if err != nil {
		t.Fatalf("read the routine version: %v", err)
	}
	if string(agent) != checked["agent.md"] {
		t.Errorf("agent.md: stored %q, checked %q", agent, checked["agent.md"])
	}
	_ = skill
	found := false
	for _, sk := range extras {
		if sk.Name == "triage" {
			found = true
			if string(sk.Content) != checked["skills/triage/SKILL.md"] {
				t.Errorf("skills/triage/SKILL.md: stored %q, checked %q", sk.Content, checked["skills/triage/SKILL.md"])
			}
		}
	}
	if !found {
		t.Error("the triage skill is not stored")
	}
	dir := mailTool(t, s).ToolDir
	for path, text := range checked {
		if !strings.HasPrefix(path, "tools/mail-reader/") {
			continue
		}
		stored, err := os.ReadFile(filepath.Join(dir, filepath.Base(path)))
		if err != nil {
			t.Fatal(err)
		}
		if string(stored) != text {
			t.Errorf("%s: stored %q, checked %q", path, stored, text)
		}
	}
}
