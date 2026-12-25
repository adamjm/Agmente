package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"acpcode/gateway/internal/store"
)

// deviceKeyFixture writes a config with one token, "phone", and returns its path and state directory.
func deviceKeyFixture(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	cfgPath := filepath.Join(dir, "config.json")
	cfg := `{
		"listen": {"host": "127.0.0.1", "port": 8787},
		"tokens": [{"id": "phone", "identity": "owner", "sha256": "` + strings.Repeat("a", 64) + `"},
			{"id": "siri", "identity": "owner", "scope": "intent", "sha256": "` + strings.Repeat("b", 64) + `"}],
		"agent": {"command": ["/bin/false"]},
		"projects": {"roots": ["` + filepath.Join(dir, "root") + `"]},
		"stateDir": "` + state + `",
		"runner": {"kind": "host", "allowHost": true}
	}`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfgPath, state
}

func p256PEM(t *testing.T) []byte {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
}

func storeKeys(t *testing.T, state string) []store.DeviceKey {
	t.Helper()
	db, err := store.Open(filepath.Join(state, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	keys, err := db.DeviceKeys(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

// enrol-device stores a P-256 key read from stdin for a configured device, prints only the fingerprint,
// and refuses a second key, an unknown device, a bad key and oversize input without writing anything.
func TestEnrolDeviceFromStdin(t *testing.T) {
	cfgPath, state := deviceKeyFixture(t)
	var out, errOut bytes.Buffer

	key := p256PEM(t)
	if code := enrolDeviceCommand(cfgPath, []string{"phone"}, bytes.NewReader(key), &out, &errOut); code != 0 {
		t.Fatalf("enrol exit %d: %s", code, errOut.String())
	}
	if strings.Contains(out.String(), "BEGIN") || !strings.Contains(out.String(), "Fingerprint") {
		t.Fatalf("output %q: want the fingerprint and no key bytes", out.String())
	}
	if keys := storeKeys(t, state); len(keys) != 1 || keys[0].Device != "phone" {
		t.Fatalf("stored keys %+v", keys)
	}

	out.Reset()
	if code := enrolDeviceCommand(cfgPath, []string{"phone"}, bytes.NewReader(p256PEM(t)), &out, &errOut); code == 0 {
		t.Fatal("a second active key for the device was enrolled")
	}

	before := storeKeys(t, state)
	for name, tc := range map[string]struct {
		device string
		input  []byte
	}{
		"unknown device": {"nobody", p256PEM(t)},
		"intent token":   {"siri", p256PEM(t)},
		"P-384 key": {"phone", func() []byte {
			p, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
			der, _ := x509.MarshalPKIXPublicKey(&p.PublicKey)
			return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
		}()},
		"private key": {"phone", func() []byte {
			p, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			der, _ := x509.MarshalPKCS8PrivateKey(p)
			return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
		}()},
		"oversize": {"phone", bytes.Repeat([]byte("A"), 5000)},
	} {
		if code := enrolDeviceCommand(cfgPath, []string{tc.device}, bytes.NewReader(tc.input), &out, &errOut); code == 0 {
			t.Fatalf("%s: enrolled", name)
		}
	}
	if after := storeKeys(t, state); len(after) != len(before) || after[0].Device != before[0].Device || string(after[0].SPKI) != string(before[0].SPKI) {
		t.Fatal("a refused enrol changed the stored keys")
	}
	if code := enrolDeviceCommand(cfgPath, nil, bytes.NewReader(key), &out, &errOut); code != 2 {
		t.Fatalf("no device id: exit %d, want 2", code)
	}
}

// device-key list and revoke: a revoked key stays listed, and revoking again is harmless.
func TestDeviceKeyListAndRevoke(t *testing.T) {
	cfgPath, state := deviceKeyFixture(t)
	var out, errOut bytes.Buffer
	if code := deviceKeyCommand(cfgPath, []string{"list"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "No device keys") {
		t.Fatalf("empty list: exit %d, %q", code, out.String())
	}
	if code := enrolDeviceCommand(cfgPath, []string{"phone"}, bytes.NewReader(p256PEM(t)), &out, &errOut); code != 0 {
		t.Fatal(errOut.String())
	}
	out.Reset()
	if code := deviceKeyCommand(cfgPath, []string{"list"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "phone\tactive") || strings.Contains(out.String(), "BEGIN") {
		t.Fatalf("list after enrol: exit %d, %q", code, out.String())
	}
	out.Reset()
	if code := deviceKeyCommand(cfgPath, []string{"revoke", "phone"}, &out, &errOut); code != 0 {
		t.Fatalf("revoke: exit %d: %s", code, errOut.String())
	}
	if keys := storeKeys(t, state); len(keys) != 1 || keys[0].Revoked == "" {
		t.Fatalf("after revoke: %+v", keys)
	}
	out.Reset()
	if code := deviceKeyCommand(cfgPath, []string{"revoke", "phone"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "already revoked") {
		t.Fatalf("second revoke: exit %d, %q", code, out.String())
	}
	if code := deviceKeyCommand(cfgPath, []string{"revoke", "nobody"}, &out, &errOut); code == 0 {
		t.Fatal("revoke of a device with no key succeeded")
	}
	if code := deviceKeyCommand(cfgPath, []string{"nope"}, &out, &errOut); code != 2 {
		t.Fatalf("unknown subcommand: exit %d, want 2", code)
	}
}

// A revoked key is not enrolled again, and no key is enrolled while agents can write the state folder.
func TestEnrolDeviceRefusals(t *testing.T) {
	cfgPath, _ := deviceKeyFixture(t)
	var out, errOut bytes.Buffer
	key := p256PEM(t)
	if code := enrolDeviceCommand(cfgPath, []string{"phone"}, bytes.NewReader(key), &out, &errOut); code != 0 {
		t.Fatal(errOut.String())
	}
	if !strings.Contains(out.String(), "Gateway id") {
		t.Fatalf("output %q: want the gateway id", out.String())
	}
	if code := deviceKeyCommand(cfgPath, []string{"revoke", "phone"}, &out, &errOut); code != 0 {
		t.Fatal(errOut.String())
	}
	errOut.Reset()
	if code := enrolDeviceCommand(cfgPath, []string{"phone"}, bytes.NewReader(key), &out, &errOut); code == 0 || !strings.Contains(errOut.String(), "enrolled before") {
		t.Fatalf("revoked key: exit %d, %q", code, errOut.String())
	}

	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(cfgPath)
	inside := strings.Replace(string(data), `"roots": ["`+filepath.Join(dir, "root")+`"]`, `"roots": ["`+dir+`"]`, 1)
	if inside == string(data) {
		t.Fatal("fixture changed: roots not replaced")
	}
	if err := os.WriteFile(cfgPath, []byte(inside), 0o600); err != nil {
		t.Fatal(err)
	}
	errOut.Reset()
	if code := enrolDeviceCommand(cfgPath, []string{"phone"}, bytes.NewReader(p256PEM(t)), &out, &errOut); code == 0 || !strings.Contains(errOut.String(), "inside the project root") {
		t.Fatalf("state inside a root: exit %d, %q", code, errOut.String())
	}
}
