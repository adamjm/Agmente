package devicekeys

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"strings"
	"testing"
	"time"

	"acpcode/gateway/internal/store"
)

// fakeKeys is an in-memory Keys with the store's rules: a revoked or missing key is refused, and a
// nonce is used once.
type fakeKeys struct {
	keys   map[string]store.DeviceKey
	nonces map[string]bool
}

func (f *fakeKeys) ActiveDeviceKey(_ context.Context, device string) (store.DeviceKey, error) {
	k, ok := f.keys[device]
	if !ok {
		return store.DeviceKey{}, store.ErrNoDeviceKey
	}
	if k.Revoked != "" {
		return store.DeviceKey{}, store.ErrDeviceKeyRevoked
	}
	return k, nil
}

func (f *fakeKeys) GatewayID(context.Context) (string, error) { return testGateway, nil }

func (f *fakeKeys) ConsumeDeviceNonce(_ context.Context, device string, _ []byte, nonce string, _, _ int64) error {
	id := device + "/" + nonce
	if f.nonces[id] {
		return store.ErrNonceReused
	}
	f.nonces[id] = true
	return nil
}

type phoneKey struct {
	priv *ecdsa.PrivateKey
	spki []byte
}

func newPhoneKey(t *testing.T) phoneKey {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	spki, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return phoneKey{priv: priv, spki: spki}
}

// sign is what the app does: ECDSA P-256 over SHA-256 of the message, DER encoded.
func sign(t *testing.T, k phoneKey, msg []byte) []byte {
	t.Helper()
	d := sha256.Sum256(msg)
	sig, err := ecdsa.SignASN1(rand.Reader, k.priv, d[:])
	if err != nil {
		t.Fatal(err)
	}
	return sig
}

const (
	testAction  = "step_install"
	testContent = "0000000000000000000000000000000000000000000000000000000000000001"
	testNonce   = "00112233445566778899aabbccddeeff"
	testDevice  = "phone"
	testGateway = "0123456789abcdef0123456789abcdef"
)

// expect is what a caller that agrees with the request would ask for.
func expect(r Request) Expect {
	return Expect{Action: r.Action, ContentSHA256: r.ContentSHA256, Device: r.Device}
}

var testNow = time.Unix(1_800_000_000, 0)

func request(t *testing.T, k phoneKey, device, action, content, nonce string, expires int64) Request {
	t.Helper()
	msg, err := Message(testGateway, action, content, device, nonce, expires)
	if err != nil {
		t.Fatal(err)
	}
	return Request{Action: action, ContentSHA256: content, Device: device, Nonce: nonce, Expires: expires, Signature: sign(t, k, msg)}
}

func newFake(t *testing.T, device string, k phoneKey) *fakeKeys {
	t.Helper()
	return &fakeKeys{
		keys:   map[string]store.DeviceKey{device: {Device: device, SPKI: k.spki, Created: "2026-12-24T00:00:00.000Z"}},
		nonces: map[string]bool{},
	}
}

// TestStepSignature: a valid signature passes once; replay, another device, a revoked key, another
// action, another content hash, an expired or too-far expiry, a different key and malformed input
// are all refused.
func TestStepSignature(t *testing.T) {
	ctx := context.Background()
	k := newPhoneKey(t)
	other := newPhoneKey(t)
	expires := testNow.Unix() + 120
	valid := request(t, k, testDevice, testAction, testContent, testNonce, expires)

	t.Run("valid passes", func(t *testing.T) {
		f := newFake(t, testDevice, k)
		if err := Verify(ctx, f, expect(valid), testNow, valid); err != nil {
			t.Fatalf("valid signature refused: %v", err)
		}
	})
	t.Run("replay refused", func(t *testing.T) {
		f := newFake(t, testDevice, k)
		if err := Verify(ctx, f, expect(valid), testNow, valid); err != nil {
			t.Fatal(err)
		}
		if err := Verify(ctx, f, expect(valid), testNow, valid); !errors.Is(err, store.ErrNonceReused) {
			t.Fatalf("replay: %v, want ErrNonceReused", err)
		}
	})
	t.Run("a refused attempt does not use the nonce", func(t *testing.T) {
		f := newFake(t, testDevice, k)
		bad := valid
		bad.Signature = sign(t, other, mustMessage(t, bad))
		if err := Verify(ctx, f, expect(bad), testNow, bad); !errors.Is(err, ErrSignature) {
			t.Fatalf("other key: %v, want ErrSignature", err)
		}
		if err := Verify(ctx, f, expect(valid), testNow, valid); err != nil {
			t.Fatalf("valid after a refusal: %v", err)
		}
	})
	t.Run("wrong device refused", func(t *testing.T) {
		f := newFake(t, testDevice, k)
		f.keys["tablet"] = store.DeviceKey{Device: "tablet", SPKI: other.spki}
		moved := valid
		moved.Device = "tablet"
		if err := Verify(ctx, f, expect(moved), testNow, moved); !errors.Is(err, ErrSignature) {
			t.Fatalf("signature of phone sent as tablet: %v, want ErrSignature", err)
		}
	})
	t.Run("device with no key refused", func(t *testing.T) {
		f := newFake(t, testDevice, k)
		req := request(t, k, "ghost", testAction, testContent, testNonce, expires)
		if err := Verify(ctx, f, expect(req), testNow, req); !errors.Is(err, store.ErrNoDeviceKey) {
			t.Fatalf("no key: %v, want ErrNoDeviceKey", err)
		}
	})
	t.Run("revoked key refused", func(t *testing.T) {
		f := newFake(t, testDevice, k)
		key := f.keys[testDevice]
		key.Revoked = "2026-12-24T01:00:00.000Z"
		f.keys[testDevice] = key
		if err := Verify(ctx, f, expect(valid), testNow, valid); !errors.Is(err, store.ErrDeviceKeyRevoked) {
			t.Fatalf("revoked: %v, want ErrDeviceKeyRevoked", err)
		}
	})
	t.Run("wrong action refused", func(t *testing.T) {
		f := newFake(t, testDevice, k)
		if err := Verify(ctx, f, Expect{Action: "tool_rule_loosen", ContentSHA256: testContent, Device: testDevice}, testNow, valid); !errors.Is(err, ErrAction) {
			t.Fatalf("expected other action: %v, want ErrAction", err)
		}
		// The same signature with the action field rewritten does not verify either.
		relabel := valid
		relabel.Action = "tool_rule_loosen"
		if err := Verify(ctx, f, expect(relabel), testNow, relabel); !errors.Is(err, ErrSignature) {
			t.Fatalf("relabelled action: %v, want ErrSignature", err)
		}
	})
	t.Run("changed content hash refused", func(t *testing.T) {
		f := newFake(t, testDevice, k)
		req := valid
		req.ContentSHA256 = strings.Repeat("ab", 32)
		if err := Verify(ctx, f, expect(req), testNow, req); !errors.Is(err, ErrSignature) {
			t.Fatalf("changed content: %v, want ErrSignature", err)
		}
	})
	t.Run("changed nonce or expiry refused", func(t *testing.T) {
		f := newFake(t, testDevice, k)
		req := valid
		req.Nonce = "ffeeddccbbaa99887766554433221100"
		if err := Verify(ctx, f, expect(req), testNow, req); !errors.Is(err, ErrSignature) {
			t.Fatalf("changed nonce: %v, want ErrSignature", err)
		}
		req = valid
		req.Expires++
		if err := Verify(ctx, f, expect(req), testNow, req); !errors.Is(err, ErrSignature) {
			t.Fatalf("changed expiry: %v, want ErrSignature", err)
		}
	})
	t.Run("expired refused", func(t *testing.T) {
		f := newFake(t, testDevice, k)
		req := request(t, k, testDevice, testAction, testContent, testNonce, testNow.Unix())
		if err := Verify(ctx, f, expect(req), testNow, req); !errors.Is(err, ErrExpired) {
			t.Fatalf("expiry equal to now: %v, want ErrExpired", err)
		}
	})
	t.Run("expiry too far ahead refused", func(t *testing.T) {
		f := newFake(t, testDevice, k)
		req := request(t, k, testDevice, testAction, testContent, testNonce, testNow.Unix()+601)
		if err := Verify(ctx, f, expect(req), testNow, req); !errors.Is(err, ErrLifetime) {
			t.Fatalf("601 s ahead: %v, want ErrLifetime", err)
		}
	})
	t.Run("signature from another key refused", func(t *testing.T) {
		f := newFake(t, testDevice, k)
		req := valid
		req.Signature = sign(t, other, mustMessage(t, valid))
		if err := Verify(ctx, f, expect(req), testNow, req); !errors.Is(err, ErrSignature) {
			t.Fatalf("other key: %v, want ErrSignature", err)
		}
	})
	t.Run("raw r||s signature refused", func(t *testing.T) {
		f := newFake(t, testDevice, k)
		req := valid
		req.Signature = rawFromDER(t, valid.Signature)
		if err := Verify(ctx, f, expect(req), testNow, req); err == nil {
			t.Fatal("raw r||s signature was accepted; only DER is allowed")
		}
	})
	t.Run("trailing bytes after the DER signature refused", func(t *testing.T) {
		f := newFake(t, testDevice, k)
		req := valid
		req.Signature = append(append([]byte{}, valid.Signature...), 0)
		if err := Verify(ctx, f, expect(req), testNow, req); err == nil {
			t.Fatal("signature with trailing bytes was accepted")
		}
	})
	t.Run("other content than the caller's refused", func(t *testing.T) {
		f := newFake(t, testDevice, k)
		want := expect(valid)
		want.ContentSHA256 = strings.Repeat("cd", 32)
		if err := Verify(ctx, f, want, testNow, valid); !errors.Is(err, ErrContent) {
			t.Fatalf("other content: %v, want ErrContent", err)
		}
	})
	t.Run("another device than the sender refused", func(t *testing.T) {
		f := newFake(t, testDevice, k)
		want := expect(valid)
		want.Device = "tablet"
		if err := Verify(ctx, f, want, testNow, valid); !errors.Is(err, ErrDevice) {
			t.Fatalf("other sender: %v, want ErrDevice", err)
		}
	})
	t.Run("a signature for another gateway refused", func(t *testing.T) {
		f := newFake(t, testDevice, k)
		msg, err := Message(strings.Repeat("9", 32), testAction, testContent, testDevice, testNonce, expires)
		if err != nil {
			t.Fatal(err)
		}
		req := valid
		req.Signature = sign(t, k, msg)
		if err := Verify(ctx, f, expect(req), testNow, req); !errors.Is(err, ErrSignature) {
			t.Fatalf("other gateway: %v, want ErrSignature", err)
		}
	})
	t.Run("malformed fields refused", func(t *testing.T) {
		f := newFake(t, testDevice, k)
		for name, req := range map[string]Request{
			"uppercase content":   withContent(valid, strings.Repeat("AB", 32)),
			"short nonce":         withNonce(valid, "abcd"),
			"device with newline": func() Request { r := valid; r.Device = "pho\nne"; return r }(),
			"empty signature":     func() Request { r := valid; r.Signature = nil; return r }(),
			"huge signature":      func() Request { r := valid; r.Signature = make([]byte, 500); return r }(),
		} {
			if err := Verify(ctx, f, expect(req), testNow, req); !errors.Is(err, ErrFormat) {
				t.Errorf("%s: %v, want ErrFormat", name, err)
			}
		}
	})
}

func mustMessage(t *testing.T, r Request) []byte {
	t.Helper()
	msg, err := Message(testGateway, r.Action, r.ContentSHA256, r.Device, r.Nonce, r.Expires)
	if err != nil {
		t.Fatal(err)
	}
	return msg
}

func withContent(r Request, c string) Request { r.ContentSHA256 = c; return r }
func withNonce(r Request, n string) Request   { r.Nonce = n; return r }

// rawFromDER converts a DER ECDSA signature to the 64-byte r||s form, to check that it is refused.
func rawFromDER(t *testing.T, der []byte) []byte {
	t.Helper()
	// The signature is SEQUENCE { INTEGER r, INTEGER s }; for P-256 both fit in 32 bytes.
	var r, s []byte
	rest := der[2:]
	for i := 0; i < 2; i++ {
		n := int(rest[1])
		v := rest[2 : 2+n]
		rest = rest[2+n:]
		for len(v) > 32 && v[0] == 0 {
			v = v[1:]
		}
		padded := make([]byte, 32)
		copy(padded[32-len(v):], v)
		if i == 0 {
			r = padded
		} else {
			s = padded
		}
	}
	return append(r, s...)
}

// TestMessageFormat pins the bytes the app signs. A change here breaks every enrolled device.
func TestMessageFormat(t *testing.T) {
	msg, err := Message(testGateway, "step_install", testContent, "phone", testNonce, 1_800_000_120)
	if err != nil {
		t.Fatal(err)
	}
	want := "acpcode-step-sig-v1\n" + testGateway + "\nstep_install\n" + testContent + "\nphone\n" + testNonce + "\n1800000120"
	if string(msg) != want {
		t.Fatalf("message =\n%q\nwant\n%q", msg, want)
	}
	for _, bad := range []struct{ action, device, nonce string }{
		{"Step", "phone", testNonce},
		{"step install", "phone", testNonce},
		{"step_install", "", testNonce},
		{"step_install", "phone\n", testNonce},
		{"step_install", "phone", strings.Repeat("g", 32)},
	} {
		if _, err := Message(testGateway, bad.action, testContent, bad.device, bad.nonce, 1); !errors.Is(err, ErrFormat) {
			t.Errorf("Message(%q, %q, %q) accepted", bad.action, bad.device, bad.nonce)
		}
	}
}

// TestParsePublicKeyPEM: a P-256 SPKI PEM is accepted; a private key, P-384 and trailing text are not.
func TestParsePublicKeyPEM(t *testing.T) {
	k := newPhoneKey(t)
	good := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: k.spki})
	spki, pub, err := ParsePublicKeyPEM(good)
	if err != nil {
		t.Fatalf("P-256 PEM refused: %v", err)
	}
	if !bytes.Equal(spki, k.spki) || pub.X.Cmp(k.priv.X) != 0 {
		t.Fatal("parsed key differs from the one encoded")
	}

	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	der384, _ := x509.MarshalPKIXPublicKey(&p384.PublicKey)
	if _, _, err := ParsePublicKeyPEM(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der384})); err == nil {
		t.Fatal("P-384 key accepted")
	}
	priv, _ := x509.MarshalPKCS8PrivateKey(k.priv)
	if _, _, err := ParsePublicKeyPEM(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: priv})); err == nil {
		t.Fatal("private key accepted")
	}
	if _, _, err := ParsePublicKeyPEM(append(good, []byte("junk")...)); err == nil {
		t.Fatal("trailing text accepted")
	}
	for name, in := range map[string][]byte{
		"text in front":          append([]byte("junk\n"), good...),
		"damaged block in front": append([]byte("-----BEGIN PUBLIC KEY-----\n!!\n-----END PUBLIC KEY-----\n"), good...),
		"two keys":               append(append([]byte{}, good...), good...),
		"block with PEM headers": pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Headers: map[string]string{"a": "b"}, Bytes: k.spki}),
	} {
		if _, _, err := ParsePublicKeyPEM(in); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	if _, _, err := ParsePublicKeyPEM(bytes.Repeat([]byte("a"), 5000)); err == nil {
		t.Fatal("oversize input accepted")
	}
	sum := sha256.Sum256(k.spki)
	if fp := Fingerprint(k.spki); fp != hex.EncodeToString(sum[:]) {
		t.Fatal("fingerprint is not the SHA-256 of the SPKI")
	}
}
