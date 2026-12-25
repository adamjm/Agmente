package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
)

// A folder reached through a link is listed by its real place too: an anchored deny entry hides the
// same files there.
func TestListThroughALinkHidesAnchoredSecrets(t *testing.T) {
	s, _, root, _ := folderTestServer(t)
	dir := filepath.Join(root, "p")
	if err := os.MkdirAll(filepath.Join(dir, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config", "prod.yml"), []byte("made up"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("config", filepath.Join(dir, "c")); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	p, rerr := s.registerProject(context.Background(), "p", real, "", []string{"config/prod.yml"}, nil, "")
	if rerr != nil {
		t.Fatalf("register: %+v", rerr)
	}
	params, _ := jsonv.Parse([]byte(`{"projectId":"` + p.ID + `","path":"c"}`))
	res, rerr := s.listFolder(context.Background(), audit.Who{Scope: config.ScopeFull}, params)
	if rerr != nil {
		t.Fatalf("list: %+v", rerr)
	}
	out, _ := json.Marshal(res)
	if !strings.Contains(string(out), `"hidden":true`) || strings.Contains(string(out), `"size":7`) {
		t.Errorf("the denied file is shown through the link: %s", out)
	}
}

// The file system reads "ſ" (long s) as "s", so the deny-list must too.
func TestSecretNamesFoldAsTheFileSystemDoes(t *testing.T) {
	if !isSecretPath("ſecrets/x") || !isSecretPath("id_rſa") || !isSecretFor([]string{"notes/*"}, "noteſ/a") {
		t.Error("a name the file system folds to a denied one is not denied")
	}
}
