package pairing

import (
	"encoding/hex"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// vectorSPKI is the contract's key: the P-256 SubjectPublicKeyInfo header, then the bytes 00 to 3f.
func vectorSPKI(t *testing.T) []byte {
	t.Helper()
	header, err := hex.DecodeString("3059301306072a8648ce3d020106082a8648ce3d03010703420004")
	if err != nil {
		t.Fatal(err)
	}
	body := make([]byte, 64)
	for i := range body {
		body[i] = byte(i)
	}
	return append(header, body...)
}

// TestDigitsVector is the contract's vector (simplify-build-plan 3). The app's test has the same
// vector, so a change on either side fails here.
func TestDigitsVector(t *testing.T) {
	secret := "Ab3_-" + strings.Repeat("x", 38)
	if len(secret) != 43 {
		t.Fatalf("the vector secret has %d characters, want 43", len(secret))
	}
	got := Digits("0123456789abcdef0123456789abcdef", "00112233445566778899aabbccddeeff", vectorSPKI(t), SecretHash(secret))
	if got != "451904" {
		t.Fatalf("digits = %s, want 451904", got)
	}
}

func TestDigitsChangeWithEachInput(t *testing.T) {
	spki := vectorSPKI(t)
	base := Digits("0123456789abcdef0123456789abcdef", "00112233445566778899aabbccddeeff", spki, SecretHash("s"))
	other := append([]byte(nil), spki...)
	other[len(other)-1] ^= 1
	changed := []string{
		Digits("fedcba9876543210fedcba9876543210", "00112233445566778899aabbccddeeff", spki, SecretHash("s")),
		Digits("0123456789abcdef0123456789abcdef", "ffeeddccbbaa99887766554433221100", spki, SecretHash("s")),
		Digits("0123456789abcdef0123456789abcdef", "00112233445566778899aabbccddeeff", other, SecretHash("s")),
		Digits("0123456789abcdef0123456789abcdef", "00112233445566778899aabbccddeeff", spki, SecretHash("t")),
	}
	for i, c := range changed {
		if c == base {
			t.Errorf("input %d did not change the digits", i)
		}
		if len(c) != 6 {
			t.Errorf("digits %q are not six characters", c)
		}
	}
}

func TestNewSecretShape(t *testing.T) {
	a, err := NewSecret()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewSecret()
	if len(a) != 43 || a == b || strings.ContainsAny(a, "+/=") {
		t.Fatalf("secret %q: want 43 url-safe characters, different each time", a)
	}
}

func TestNameCleaning(t *testing.T) {
	cases := map[string]string{
		"Adam's iPhone":      "Adam's iPhone",
		"  \u200bPhone\n":    "Phone",
		"\x00\x07":           "iPhone",
		"":                   "iPhone",
		"a\u202eb":           "ab",
		"a \u3000\u2003   b": "a b", // wide runs of spaces would push text off the name's line
		"a\U000e0041b":       "ab",  // invisible tag characters
		"a\u0378b":           "ab",  // not assigned to any character
	}
	for in, want := range cases {
		if got := Name(in); got != want {
			t.Errorf("Name(%q) = %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("é", 60) // 120 bytes
	if got := Name(long); len(got) > MaxNameBytes || len(got)%2 != 0 {
		t.Errorf("long name: %d bytes, want at most %d on a character boundary", len(got), MaxNameBytes)
	}
}

func TestDeviceIDShape(t *testing.T) {
	cases := map[string]string{
		"Adam's iPhone": "adam-s-iphone",
		"---":           "phone",
		"iPad (Air)":    "ipad-air",
	}
	for in, want := range cases {
		if got := DeviceIDBase(in); got != want {
			t.Errorf("DeviceIDBase(%q) = %q, want %q", in, got, want)
		}
	}
	if got := DeviceIDBase(strings.Repeat("a", 60)); len(got) != 40 {
		t.Errorf("long base has %d characters, want 40", len(got))
	}
	id := DeviceID("Adam's iPhone", "1a2b")
	if id != "adam-s-iphone-1a2b" {
		t.Errorf("id = %q", id)
	}
}

func TestWindowAcceptClaimRelease(t *testing.T) {
	secret := "secret-for-the-window-1234567890abc"
	w := NewWindow(secret, time.Unix(1000, 0), WindowLength)
	now := time.Unix(1000, 0)
	if err := w.Accept("wrong", now); err != ErrWrongSecret {
		t.Fatalf("wrong secret: %v", err)
	}
	if err := w.Accept(secret, now); err != nil {
		t.Fatalf("right secret: %v", err)
	}
	if err := w.Claim(now); err != nil {
		t.Fatalf("first claim: %v", err)
	}
	if err := w.Claim(now); err != ErrUsed {
		t.Fatalf("second claim: %v", err)
	}
	// The secret is still accepted while claimed, so a later socket can be told "used".
	if err := w.Accept(secret, now); err != nil {
		t.Fatalf("accept while claimed: %v", err)
	}
	w.Finish()
	if w.Phase() != Used {
		t.Fatalf("phase = %v, want Used", w.Phase())
	}
	if err := w.Claim(now); err != ErrUsed {
		t.Fatalf("claim after use: %v", err)
	}
}

func TestWindowExpiry(t *testing.T) {
	secret := "secret-for-the-window-1234567890abc"
	start := time.Unix(1000, 0)
	w := NewWindow(secret, start, WindowLength)
	almost := start.Add(WindowLength - time.Second)
	if err := w.Accept(secret, almost); err != nil {
		t.Fatalf("just before expiry: %v", err)
	}
	end := start.Add(WindowLength)
	if err := w.Accept(secret, end); err != ErrExpired {
		t.Fatalf("at expiry: %v", err)
	}
	if err := w.Claim(end); err != ErrExpired {
		t.Fatalf("claim at expiry: %v", err)
	}
}

// TestWindowClockWithSynctest runs the window on a fake clock: the time the server gives the window is
// the time it checks, so a window opened at one time and used five minutes later is expired.
func TestWindowClockWithSynctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		secret := "secret-for-the-window-1234567890abc"
		w := NewWindow(secret, time.Now(), WindowLength)
		time.Sleep(WindowLength - time.Millisecond)
		if err := w.Claim(time.Now()); err != nil {
			t.Fatalf("claim just before the window ends: %v", err)
		}
		w2 := NewWindow(secret, time.Now(), WindowLength)
		time.Sleep(WindowLength)
		if err := w2.Accept(secret, time.Now()); err != ErrExpired {
			t.Fatalf("accept after five minutes: %v", err)
		}
	})
}

// TestCommitVector is the contract's commitment vector (simplify-build-plan 3). The app's test has the same
// vector, so a change on either side fails here.
func TestCommitVector(t *testing.T) {
	got := Commit("0123456789abcdef0123456789abcdef", "00112233445566778899aabbccddeeff")
	want := "293612cff56eb91c9ffd703618c797281b52858720265f27c116fba5fbcaae4b"
	if got != want {
		t.Fatalf("commit = %s, want %s", got, want)
	}
}

// TestCommitChangesWithItsInputs: a different gateway id or nonce gives a different commitment, so a
// phone that checks the commitment refuses a changed one.
func TestCommitChangesWithItsInputs(t *testing.T) {
	base := Commit("0123456789abcdef0123456789abcdef", "00112233445566778899aabbccddeeff")
	if Commit("fedcba9876543210fedcba9876543210", "00112233445566778899aabbccddeeff") == base {
		t.Error("a different gateway id gave the same commitment")
	}
	if Commit("0123456789abcdef0123456789abcdef", "ffeeddccbbaa99887766554433221100") == base {
		t.Error("a different nonce gave the same commitment")
	}
	if len(base) != 64 {
		t.Errorf("commitment has %d characters, want 64", len(base))
	}
}
