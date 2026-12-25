package store

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

func TestDeviceKeyEnrolRevokeAndRejoin(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	spki := []byte("spki-one")

	if _, err := s.ActiveDeviceKey(ctx, "phone"); !errors.Is(err, ErrNoDeviceKey) {
		t.Fatalf("before enrol: %v, want ErrNoDeviceKey", err)
	}
	if err := s.EnrolDeviceKey(ctx, "phone", spki, "2026-12-24T00:00:00.000Z"); err != nil {
		t.Fatal(err)
	}
	k, err := s.ActiveDeviceKey(ctx, "phone")
	if err != nil || !bytes.Equal(k.SPKI, spki) || k.Revoked != "" {
		t.Fatalf("after enrol: %+v, %v", k, err)
	}
	if err := s.EnrolDeviceKey(ctx, "phone", []byte("spki-two"), "x"); !errors.Is(err, ErrDeviceKeyExists) {
		t.Fatalf("second enrol: %v, want ErrDeviceKeyExists", err)
	}
	if k, _ := s.ActiveDeviceKey(ctx, "phone"); !bytes.Equal(k.SPKI, spki) {
		t.Fatal("a refused enrol replaced the key")
	}

	changed, err := s.RevokeDeviceKey(ctx, "phone", "2026-12-24T01:00:00.000Z")
	if err != nil || !changed {
		t.Fatalf("revoke: %v %v", changed, err)
	}
	if _, err := s.ActiveDeviceKey(ctx, "phone"); !errors.Is(err, ErrDeviceKeyRevoked) {
		t.Fatalf("after revoke: %v, want ErrDeviceKeyRevoked", err)
	}
	if changed, err := s.RevokeDeviceKey(ctx, "phone", "later"); err != nil || changed {
		t.Fatalf("second revoke: %v %v, want no change and no error", changed, err)
	}
	if _, err := s.RevokeDeviceKey(ctx, "nobody", "later"); !errors.Is(err, ErrNoDeviceKey) {
		t.Fatalf("revoke unknown: %v, want ErrNoDeviceKey", err)
	}

	// A revoked device may enrol a new key; the list keeps the old row too.
	if err := s.EnrolDeviceKey(ctx, "phone", []byte("spki-two"), "2026-12-25T00:00:00.000Z"); err != nil {
		t.Fatalf("re-enrol after revoke: %v", err)
	}
	if k, err := s.ActiveDeviceKey(ctx, "phone"); err != nil || !bytes.Equal(k.SPKI, []byte("spki-two")) {
		t.Fatalf("after re-enrol: %+v %v", k, err)
	}
	keys, err := s.DeviceKeys(ctx)
	if err != nil || len(keys) != 2 || keys[0].Revoked == "" || keys[1].Revoked != "" {
		t.Fatalf("list: %+v %v", keys, err)
	}
}

func TestDeviceNonceUsedOnceAndPruned(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	for _, d := range []string{"phone", "tablet"} {
		if err := s.EnrolDeviceKey(ctx, d, []byte(d), "t"); err != nil {
			t.Fatal(err)
		}
	}
	nonce := "00112233445566778899aabbccddeeff"
	use := func(device, nonce string, expires, now int64) error {
		return s.ConsumeDeviceNonce(ctx, device, []byte(device), nonce, expires, now)
	}
	if err := use("phone", nonce, 1000, 500); err != nil {
		t.Fatal(err)
	}
	if err := use("phone", nonce, 1000, 500); !errors.Is(err, ErrNonceReused) {
		t.Fatalf("replay: %v, want ErrNonceReused", err)
	}
	if err := use("tablet", nonce, 1000, 500); err != nil {
		t.Fatalf("same nonce on another device: %v", err)
	}
	// Just past its expiry the row is kept: the clock may be set back, or a request may have read
	// it a moment earlier.
	if err := use("phone", strings.Repeat("e", 32), 2000, 1500); err != nil {
		t.Fatal(err)
	}
	if err := use("phone", nonce, 1000, 999); !errors.Is(err, ErrNonceReused) {
		t.Fatalf("replay after a later use: %v, want ErrNonceReused", err)
	}
	// Long past its expiry the row is pruned, so the table does not grow without bound.
	later := int64(1000 + nonceRetention)
	if err := use("phone", strings.Repeat("f", 32), later+100, later); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM device_key_nonces WHERE device = 'phone' AND nonce = ?`, nonce).Scan(&n); err != nil || n != 0 {
		t.Fatalf("expired nonce still stored: %d %v", n, err)
	}
}

// Of many concurrent uses of one nonce, exactly one succeeds, also across two open databases
// (the gateway and a command on the Mac).
func TestDeviceNonceConcurrentUseSucceedsOnce(t *testing.T) {
	ctx := context.Background()
	s, path := open(t)
	other, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := s.EnrolDeviceKey(ctx, "phone", []byte("k"), "t"); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 16)
	for i := range 16 {
		db := []*Store{s, other}[i%2]
		go func() {
			results <- db.ConsumeDeviceNonce(ctx, "phone", []byte("k"), "00112233445566778899aabbccddeeff", 1000, 500)
		}()
	}
	ok := 0
	for range 16 {
		switch err := <-results; {
		case err == nil:
			ok++
		case !errors.Is(err, ErrNonceReused):
			t.Errorf("unexpected error: %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d uses succeeded, want 1", ok)
	}
}

// A key revoked (or replaced) after it was read for verification cannot use a nonce.
func TestDeviceNonceRefusedForAKeyNoLongerActive(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	nonce := "00112233445566778899aabbccddeeff"
	if err := s.EnrolDeviceKey(ctx, "phone", []byte("one"), "t"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RevokeDeviceKey(ctx, "phone", "t1"); err != nil {
		t.Fatal(err)
	}
	if err := s.ConsumeDeviceNonce(ctx, "phone", []byte("one"), nonce, 1000, 500); !errors.Is(err, ErrDeviceKeyRevoked) {
		t.Fatalf("revoked: %v", err)
	}
	if err := s.EnrolDeviceKey(ctx, "phone", []byte("two"), "t2"); err != nil {
		t.Fatal(err)
	}
	if err := s.ConsumeDeviceNonce(ctx, "phone", []byte("one"), nonce, 1000, 500); !errors.Is(err, ErrDeviceKeyRevoked) {
		t.Fatalf("replaced: %v", err)
	}
}

// A key that was ever enrolled is not enrolled again: its unused signatures would work again.
func TestRevokedKeyCannotBeEnrolledAgain(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	if err := s.EnrolDeviceKey(ctx, "phone", []byte("one"), "t"); err != nil {
		t.Fatal(err)
	}
	if err := s.EnrolDeviceKey(ctx, "tablet", []byte("one"), "t"); !errors.Is(err, ErrDeviceKeyUsed) {
		t.Fatalf("one key on two devices: %v", err)
	}
	if _, err := s.RevokeDeviceKey(ctx, "phone", "t1"); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"phone", "tablet"} {
		if err := s.EnrolDeviceKey(ctx, d, []byte("one"), "t2"); !errors.Is(err, ErrDeviceKeyUsed) {
			t.Fatalf("revoked key on %s: %v", d, err)
		}
	}
}

// The id is random per database and stays the same across restarts.
func TestGatewayID(t *testing.T) {
	ctx := context.Background()
	s, path := open(t)
	id, err := s.GatewayID(ctx)
	if err != nil || len(id) != 32 {
		t.Fatalf("id %q, %v", id, err)
	}
	other, _ := open(t)
	if o, _ := other.GatewayID(ctx); o == id {
		t.Fatal("two databases share an id")
	}
	s.Close()
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if a, _ := again.GatewayID(ctx); a != id {
		t.Fatalf("id changed on reopen: %q, %q", id, a)
	}
}

// A database at schema 18 gets the device key tables and keeps its data.
func TestMigrateV19KeepsData(t *testing.T) {
	ctx := context.Background()
	s, path := open(t)
	if err := s.EnrolDeviceKey(ctx, "phone", []byte("k"), "t"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE device_key_nonces`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE device_keys`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE gateway_identity`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`ALTER TABLE run_notes DROP COLUMN flag`); err != nil {
		t.Fatal(err)
	}
	dropOwnerOff(t, s.db)
	if _, err := s.db.Exec(`PRAGMA user_version = 18`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	var version int
	if err := again.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 24 {
		t.Fatalf("version %d, %v", version, err)
	}
	if err := again.EnrolDeviceKey(ctx, "phone", []byte("k"), "t"); err != nil {
		t.Fatalf("table missing after migrating from 18: %v", err)
	}
}
