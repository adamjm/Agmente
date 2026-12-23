package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A stand-in omp that prints the given version for --version.
func fakeOmp(t *testing.T, version string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "omp")
	body := "#!/bin/sh\necho " + version + "\n"
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// D-146: the workspace starts only an omp 19.x. Any other answer, including a missing program, is
// refused and the refusal never shows the program's output.
func TestCheckOmpVersion(t *testing.T) {
	for _, v := range []string{"omp/19.8.11", "19.8.11", "omp 19.0.0", "v19.2.1"} {
		if err := checkOmpVersion(fakeOmp(t, v)); err != nil {
			t.Fatalf("%q must be accepted: %v", v, err)
		}
	}
	for _, v := range []string{"18.2.3", "omp/18.2.3", "20.0.0", "119.1.0", "19.0.0-beta", "not a version"} {
		err := checkOmpVersion(fakeOmp(t, v))
		if err == nil {
			t.Fatalf("%q must be refused", v)
		}
		if strings.Contains(err.Error(), v) {
			t.Fatalf("the refusal shows the program's output: %v", err)
		}
	}
	if err := checkOmpVersion(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("a missing omp must be refused")
	}
}

// FR-53: the workspace's one entry is the proxy, named gw, with the token in the Authorization header.
func TestGatewayEntryIsOneProxyServer(t *testing.T) {
	list := gatewayEntry("http://127.0.0.1:8790/mcp", "tok")
	if len(list.Arr) != 1 {
		t.Fatalf("want one entry, got %d", len(list.Arr))
	}
	raw := string(list.Marshal())
	for _, want := range []string{`"name":"gw"`, `"type":"http"`, `"url":"http://127.0.0.1:8790/mcp"`, `"value":"Bearer tok"`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("entry lacks %s: %s", want, raw)
		}
	}
}
