package server

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/store"
)

// D-124 amended: a session's own auto-approve setting overrides its project's switch.

// autoApproveFixture is a server with a store, one project with the given switch, and one recorded
// session "s1" in it.
func autoApproveFixture(t *testing.T, projectOn bool) (*Server, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	db, err := store.Open(filepath.Join(t.TempDir(), "state", "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx := context.Background()
	now := time.Now().UTC().Format(time.RFC3339)
	if err := db.CreateProject(ctx, store.Project{ID: "aaaaaaaaaaaa", Name: "p", Path: "/r/p", Created: now, Runner: "bob"}); err != nil {
		t.Fatal(err)
	}
	if projectOn {
		if _, err := db.SetAutoApprove(ctx, "aaaaaaaaaaaa", true); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.RecordSession(ctx, "s1", "aaaaaaaaaaaa"); err != nil {
		t.Fatal(err)
	}
	return &Server{cfg: &config.Config{StateDir: t.TempDir()}, store: db, audit: audit.New(&buf)}, &buf
}

func boolp(v bool) *bool { return &v }

// The effective value for one session, as autoApproves decides it.
func effective(t *testing.T, s *Server, sid string) bool {
	t.Helper()
	return s.autoApproves(context.Background(), "aaaaaaaaaaaa", sid)
}

func TestSessionOnOverridesProjectOff(t *testing.T) {
	s, _ := autoApproveFixture(t, false)
	if err := s.store.SetSessionAutoApprove(context.Background(), "s1", boolp(true)); err != nil {
		t.Fatal(err)
	}
	if !effective(t, s, "s1") {
		t.Fatal("session on over project off: want auto-approve")
	}
}

func TestSessionOffOverridesProjectOn(t *testing.T) {
	s, _ := autoApproveFixture(t, true)
	if err := s.store.SetSessionAutoApprove(context.Background(), "s1", boolp(false)); err != nil {
		t.Fatal(err)
	}
	if effective(t, s, "s1") {
		t.Fatal("session off over project on: want the phone to be asked")
	}
}

func TestInheritFollowsTheProject(t *testing.T) {
	on, _ := autoApproveFixture(t, true)
	if !effective(t, on, "s1") {
		t.Fatal("inherit with project on: want auto-approve")
	}
	off, _ := autoApproveFixture(t, false)
	if effective(t, off, "s1") {
		t.Fatal("inherit with project off: want the phone to be asked")
	}
}

// An empty session id uses the project's switch.
func TestEmptySessionIDUsesTheProject(t *testing.T) {
	on, _ := autoApproveFixture(t, true)
	if !on.autoApproves(context.Background(), "aaaaaaaaaaaa", "") {
		t.Fatal("empty session id, project on: want auto-approve")
	}
	off, _ := autoApproveFixture(t, false)
	if off.autoApproves(context.Background(), "aaaaaaaaaaaa", "") {
		t.Fatal("empty session id, project off: want the phone to be asked")
	}
}

// A store error on either read means the phone is asked, never an automatic answer.
func TestStoreErrorAsksThePhone(t *testing.T) {
	s, _ := autoApproveFixture(t, true)
	if err := s.store.Close(); err != nil {
		t.Fatal(err)
	}
	if s.autoApproves(context.Background(), "aaaaaaaaaaaa", "s1") {
		t.Fatal("a closed store must ask the phone, not auto-approve")
	}
}

// The set method: stored and effective values come back, the result is per session, and the
// stored value changes what the next request does.
func TestSetSessionAutoApproveReturnsStoredAndEffective(t *testing.T) {
	s, buf := autoApproveFixture(t, false)
	ctx := context.Background()
	who := audit.Who{Identity: "owner"}

	res, rerr := s.setSessionAutoApprove(ctx, who, parseJSON(t, `{"sessionId":"s1","enabled":true}`))
	if rerr != nil {
		t.Fatalf("set on: %v", rerr.Message)
	}
	m := res.(map[string]any)
	if m["enabled"] != true || m["effective"] != true {
		t.Fatalf("set on result = %+v; want enabled and effective true", m)
	}
	if !effective(t, s, "s1") {
		t.Fatal("after set on, the next request must auto-approve")
	}

	res, _ = s.setSessionAutoApprove(ctx, who, parseJSON(t, `{"sessionId":"s1","enabled":null}`))
	m = res.(map[string]any)
	if m["enabled"] != nil || m["effective"] != false {
		t.Fatalf("set inherit result = %+v; want enabled nil and effective false (project off)", m)
	}
	if effective(t, s, "s1") {
		t.Fatal("after inherit with project off, the phone must be asked")
	}
	if !bytes.Contains(buf.Bytes(), []byte(`"session_updated"`)) {
		t.Fatalf("set must be audited; audit = %s", buf.String())
	}
}

func TestSetSessionAutoApproveRefusesBadInput(t *testing.T) {
	s, _ := autoApproveFixture(t, false)
	ctx := context.Background()
	who := audit.Who{Identity: "owner"}
	cases := []struct {
		name, params string
		code         int
	}{
		{"bad enabled type", `{"sessionId":"s1","enabled":"yes"}`, rpcInvalidParams},
		{"enabled number", `{"sessionId":"s1","enabled":1}`, rpcInvalidParams},
		{"missing session", `{"enabled":true}`, rpcInvalidParams},
		{"unknown session", `{"sessionId":"nope","enabled":true}`, rpcInvalidParams},
	}
	for _, c := range cases {
		_, rerr := s.setSessionAutoApprove(ctx, who, parseJSON(t, c.params))
		if rerr == nil || rerr.Code != c.code {
			t.Fatalf("%s: got %+v, want code %d", c.name, rerr, c.code)
		}
	}
	// An unknown session says why, as sessions/delete does.
	_, rerr := s.setSessionAutoApprove(ctx, who, parseJSON(t, `{"sessionId":"nope","enabled":true}`))
	data, ok := rerr.Data.(map[string]string)
	if !ok || data["reason"] != "unknown_session" {
		t.Fatalf("unknown session data = %+v; want reason unknown_session", rerr.Data)
	}
	// Nothing was stored for the unknown session.
	if v, _ := s.store.SessionAutoApprove(ctx, "nope"); v != nil {
		t.Fatal("an unknown session must not be given a value")
	}
}

// An absent `enabled` is refused, so a dropped key cannot reset a session's setting to inherit. An
// explicit null still means inherit.
func TestSetSessionAutoApproveNeedsTheKeyNotJustNull(t *testing.T) {
	s, _ := autoApproveFixture(t, false)
	ctx := context.Background()
	if err := s.store.SetSessionAutoApprove(ctx, "s1", boolp(true)); err != nil {
		t.Fatal(err)
	}
	if _, rerr := s.setSessionAutoApprove(ctx, audit.Who{}, parseJSON(t, `{"sessionId":"s1"}`)); rerr == nil || rerr.Code != rpcInvalidParams {
		t.Fatalf("absent enabled: got %+v, want -32602", rerr)
	}
	if v, _ := s.store.SessionAutoApprove(ctx, "s1"); v == nil || !*v {
		t.Fatal("a refused request must not change the stored setting")
	}
	if _, rerr := s.setSessionAutoApprove(ctx, audit.Who{}, parseJSON(t, `{"sessionId":"s1","enabled":null}`)); rerr != nil {
		t.Fatalf("explicit null must still mean inherit: %+v", rerr)
	}
}

// Bad input is refused before the store is touched.
func TestSetSessionAutoApproveEnabledMustBeBoolOrNull(t *testing.T) {
	s, _ := autoApproveFixture(t, false)
	for _, p := range []string{`{"sessionId":"s1","enabled":[]}`, `{"sessionId":"s1","enabled":{}}`, `{"sessionId":"s1","enabled":"true"}`} {
		if _, rerr := s.setSessionAutoApprove(context.Background(), audit.Who{}, parseJSON(t, p)); rerr == nil {
			t.Fatalf("%s: want -32602", p)
		}
	}
}

// The _meta reader: absent and null are inherit, a boolean is on or off, anything else is -32602.
func TestRequestAutoApprove(t *testing.T) {
	cases := []struct {
		name, params string
		want         *bool
		bad          bool
	}{
		{"no meta", `{"cwd":"/x"}`, nil, false},
		{"meta without key", `{"_meta":{"bob/mode":"plan"}}`, nil, false},
		{"null", `{"_meta":{"acpcode/autoApprove":null}}`, nil, false},
		{"true", `{"_meta":{"acpcode/autoApprove":true}}`, boolp(true), false},
		{"false", `{"_meta":{"acpcode/autoApprove":false}}`, boolp(false), false},
		{"string", `{"_meta":{"acpcode/autoApprove":"yes"}}`, nil, true},
		{"number", `{"_meta":{"acpcode/autoApprove":1}}`, nil, true},
	}
	for _, c := range cases {
		got, rerr := requestAutoApprove(parseJSON(t, c.params))
		if c.bad {
			if rerr == nil || rerr.Code != rpcInvalidParams {
				t.Errorf("%s: want -32602, got %+v", c.name, rerr)
			}
			continue
		}
		if rerr != nil || (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
			t.Errorf("%s: got %v %+v, want %v", c.name, got, rerr, c.want)
		}
	}
}

// The create input: absent or null is inherit, a boolean is on or off, anything else is -32602.
func TestAutoApproveValue(t *testing.T) {
	p := parseJSON(t, `{"a":true,"b":false,"c":null,"d":"x","e":0}`)
	if v, rerr := autoApproveValue(p.Get("missing")); v != nil || rerr != nil {
		t.Errorf("absent: %v %+v", v, rerr)
	}
	if v, rerr := autoApproveValue(p.Get("c")); v != nil || rerr != nil {
		t.Errorf("null: %v %+v", v, rerr)
	}
	if v, rerr := autoApproveValue(p.Get("a")); rerr != nil || v == nil || !*v {
		t.Errorf("true: %v %+v", v, rerr)
	}
	if v, rerr := autoApproveValue(p.Get("b")); rerr != nil || v == nil || *v {
		t.Errorf("false: %v %+v", v, rerr)
	}
	for _, k := range []string{"d", "e"} {
		if _, rerr := autoApproveValue(p.Get(k)); rerr == nil || rerr.Code != rpcInvalidParams {
			t.Errorf("%s: want -32602, got %+v", k, rerr)
		}
	}
}

// The gateway's key is removed before the agent sees it; other keys stay and an emptied _meta goes.
func TestDropAutoApproveKey(t *testing.T) {
	p := parseJSON(t, `{"cwd":"/x","_meta":{"acpcode/autoApprove":true,"bob/mode":"plan"}}`)
	dropAutoApproveKey(p)
	if got := string(p.Marshal()); got != `{"cwd":"/x","_meta":{"bob/mode":"plan"}}` {
		t.Fatalf("params = %s", got)
	}
	only := parseJSON(t, `{"cwd":"/x","_meta":{"acpcode/autoApprove":false}}`)
	dropAutoApproveKey(only)
	if got := string(only.Marshal()); got != `{"cwd":"/x"}` {
		t.Fatalf("params = %s", got)
	}
	none := parseJSON(t, `{"cwd":"/x"}`)
	dropAutoApproveKey(none)
	if got := string(none.Marshal()); got != `{"cwd":"/x"}` {
		t.Fatalf("params = %s", got)
	}
}

// A token that is not full scope may not pass a non-null auto-approve at creation, by either path.
func TestScopeRefusesAutoApproveAtCreation(t *testing.T) {
	for _, scope := range []string{config.ScopeIntent, config.ScopeConnector} {
		for _, c := range []struct{ method, params string }{
			{"_acpcode/sessions/create", `{"projectId":"p","autoApprove":true}`},
			{"_acpcode/sessions/create", `{"projectId":"p","autoApprove":false}`},
			{"session/new", `{"cwd":"/x","_meta":{"acpcode/autoApprove":true}}`},
		} {
			if rerr := scopeDenial(scope, c.method, parseJSON(t, c.params)); rerr == nil || rerr.Code != rpcForbidden {
				t.Errorf("%s %s %s: not refused: %+v", scope, c.method, c.params, rerr)
			}
		}
		if rerr := scopeDenial(scope, "_acpcode/sessions/create", parseJSON(t, `{"projectId":"p","autoApprove":null}`)); rerr != nil && scope == config.ScopeIntent {
			t.Errorf("a null autoApprove must not be refused on intent scope: %+v", rerr)
		}
	}
}
