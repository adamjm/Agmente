// Package devicekeys verifies the device signature that approves a host build step, a rule
// loosening or a promotion (agent-builder plan 3.2, FR-72, D-161). It does no I/O of its own: the
// caller passes the stored keys and nonces through the Keys interface.
//
// Signing format (what the app must produce):
//
//	message = "acpcode-step-sig-v1" "\n" gatewayIDhex "\n" action "\n" contentSHA256hex "\n" device "\n" nonceHex "\n" expiresUnix
//
// with no trailing newline, UTF-8, ASCII fields. gatewayIDhex is the gateway's own 32 hex digit id,
// made once per database (store.GatewayID), so a signature for one gateway is refused by another. The
// gateway takes it from its own store, never from the request. action is ^[a-z][a-z0-9_]{0,63}$, contentSHA256hex
// is 64 lowercase hex digits (SHA-256 of the exact content being approved), device is
// ^[A-Za-z0-9._-]{1,64}$ (the token's id), nonceHex is 32 lowercase hex digits (16 random bytes,
// chosen by the app and used once per device), expiresUnix is decimal Unix seconds, in the future
// and at most MaxLifetime ahead of the gateway's clock (the app should use about 2 to 5 minutes, to
// allow for clock skew).
//
// The signature is ECDSA P-256 with SHA-256 over the message bytes, DER encoded (ASN.1
// SEQUENCE of two INTEGERs, the form SecKeyCreateSignature gives for ecdsaSignatureMessageX962SHA256).
// The raw 64-byte r||s form is refused. The key is the device's P-256 public key, enrolled on the
// Mac as PEM "PUBLIC KEY" (SubjectPublicKeyInfo DER, the form a P-256 key exports to with the fixed
// 26-byte header 30 59 30 13 06 07 2a 86 48 ce 3d 02 01 06 08 2a 86 48 ce 3d 03 01 07 03 42 00 in
// front of its 65-byte uncompressed point).
package devicekeys

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"acpcode/gateway/internal/store"
)

// Domain separates these signatures from any other use of the device key.
const Domain = "acpcode-step-sig-v1"

// MaxLifetime is the longest a signed expiry may lie ahead of now.
const MaxLifetime = 10 * time.Minute

const (
	maxPEMBytes       = 4096
	maxSignatureBytes = 128 // a DER P-256 signature is at most 72 bytes
)

var (
	// ErrFormat is a request or key that is not in the form above.
	ErrFormat = errors.New("malformed device signature input")
	// ErrAction is a signature for an action other than the one the caller expects.
	ErrAction = errors.New("signature is for another action")
	// ErrExpired is an expiry at or before now.
	ErrExpired = errors.New("signature expired")
	// ErrLifetime is an expiry further ahead than MaxLifetime.
	ErrLifetime = errors.New("signature expiry too far ahead")
	// ErrSignature is a signature that does not verify with the device's key.
	ErrSignature = errors.New("signature does not verify")
	// ErrContent is a signature for content other than what the caller will carry out.
	ErrContent = errors.New("signature is for other content")
	// ErrDevice is a signature by a device other than the one that sent it.
	ErrDevice = errors.New("signature is from another device")
)

var (
	actionPattern  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	contentPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
	devicePattern  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	noncePattern   = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

// Expect is what the caller is about to carry out. Each value comes from the gateway: Action from
// the method, ContentSHA256 from the gateway's own hash of the stored content, and Device from the
// token that authenticated the request. A token that was removed or revoked cannot authenticate, so
// its device's key cannot be used either.
type Expect struct {
	Action        string
	ContentSHA256 string
	Device        string
}

// Keys is what Verify needs from the store. *store.Store implements it.
type Keys interface {
	// GatewayID is this gateway's id.
	GatewayID(ctx context.Context) (string, error)
	// ActiveDeviceKey returns the device's key; store.ErrNoDeviceKey or store.ErrDeviceKeyRevoked
	// when it cannot be used.
	ActiveDeviceKey(ctx context.Context, device string) (store.DeviceKey, error)
	// ConsumeDeviceNonce records the nonce, or returns store.ErrNonceReused. In the same
	// transaction it checks that spki is still the device's active key.
	ConsumeDeviceNonce(ctx context.Context, device string, spki []byte, nonce string, expires, now int64) error
}

// Request is one signed approval as the app sends it.
type Request struct {
	Action        string
	ContentSHA256 string
	Device        string
	Nonce         string
	Expires       int64
	Signature     []byte // DER
}

// Message builds the bytes that are signed. It refuses any field outside its pattern, so a field can
// never contain the newline that separates the others.
func Message(gatewayID, action, contentSHA256, device, nonce string, expires int64) ([]byte, error) {
	switch {
	case !noncePattern.MatchString(gatewayID):
		return nil, fmt.Errorf("%w: gateway id", ErrFormat)
	case !actionPattern.MatchString(action):
		return nil, fmt.Errorf("%w: action", ErrFormat)
	case !contentPattern.MatchString(contentSHA256):
		return nil, fmt.Errorf("%w: content hash", ErrFormat)
	case !devicePattern.MatchString(device):
		return nil, fmt.Errorf("%w: device", ErrFormat)
	case !noncePattern.MatchString(nonce):
		return nil, fmt.Errorf("%w: nonce", ErrFormat)
	}
	var b bytes.Buffer
	b.WriteString(Domain)
	for _, f := range []string{gatewayID, action, contentSHA256, device, nonce, strconv.FormatInt(expires, 10)} {
		b.WriteByte('\n')
		b.WriteString(f)
	}
	return b.Bytes(), nil
}

// ParsePublicKeyPEM reads one PEM "PUBLIC KEY" block holding a P-256 key. It returns the DER bytes
// (kept as the stored key) and the parsed key. Nothing but white space may follow the block.
func ParsePublicKeyPEM(data []byte) ([]byte, *ecdsa.PublicKey, error) {
	if len(data) > maxPEMBytes {
		return nil, nil, fmt.Errorf("%w: key is larger than %d bytes", ErrFormat, maxPEMBytes)
	}
	// pem.Decode skips text and damaged blocks in front of the first good one, so require that the
	// input starts with the block and holds no other.
	data = bytes.TrimSpace(data)
	if !bytes.HasPrefix(data, []byte("-----BEGIN PUBLIC KEY-----")) || bytes.Count(data, []byte("-----BEGIN")) != 1 {
		return nil, nil, fmt.Errorf("%w: expected one PEM PUBLIC KEY block", ErrFormat)
	}
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "PUBLIC KEY" || len(block.Headers) > 0 {
		return nil, nil, fmt.Errorf("%w: expected one PEM PUBLIC KEY block", ErrFormat)
	}
	if len(bytes.TrimSpace(rest)) > 0 {
		return nil, nil, fmt.Errorf("%w: text after the key block", ErrFormat)
	}
	pub, err := parseSPKI(block.Bytes)
	if err != nil {
		return nil, nil, err
	}
	// Store one encoding per key, so a revoked key cannot come back spelled differently.
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrFormat, err)
	}
	return der, pub, nil
}

// parseSPKI parses a P-256 SubjectPublicKeyInfo.
func parseSPKI(der []byte) (*ecdsa.PublicKey, error) {
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, fmt.Errorf("%w: not a public key: %v", ErrFormat, err)
	}
	pub, ok := key.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		return nil, fmt.Errorf("%w: the key is not ECDSA P-256", ErrFormat)
	}
	return pub, nil
}

// Fingerprint is the SHA-256 of the key's DER, in hex. It identifies a key in lists and the
// enrolment output; it is not secret.
func Fingerprint(spki []byte) string {
	sum := sha256.Sum256(spki)
	return hex.EncodeToString(sum[:])
}

// Verify checks one signed approval for want at time now. It returns nil only when the request is
// for exactly that action, content and device, the signature verifies with the device's active key, the expiry is in the future and within
// MaxLifetime, and the nonce is new for that device. The nonce is recorded only after the signature
// verifies, so a refused attempt does not use up the nonce of a valid one.
func Verify(ctx context.Context, keys Keys, want Expect, now time.Time, r Request) error {
	switch {
	case r.Action != want.Action:
		return ErrAction
	case r.ContentSHA256 != want.ContentSHA256:
		return ErrContent
	case r.Device != want.Device:
		return ErrDevice
	}
	gatewayID, err := keys.GatewayID(ctx)
	if err != nil {
		return err
	}
	msg, err := Message(gatewayID, r.Action, r.ContentSHA256, r.Device, r.Nonce, r.Expires)
	if err != nil {
		return err
	}
	if len(r.Signature) == 0 || len(r.Signature) > maxSignatureBytes {
		return fmt.Errorf("%w: signature size", ErrFormat)
	}
	n := now.Unix()
	if r.Expires <= n {
		return ErrExpired
	}
	if r.Expires-n > int64(MaxLifetime/time.Second) {
		return ErrLifetime
	}
	key, err := keys.ActiveDeviceKey(ctx, r.Device)
	if err != nil {
		return err
	}
	pub, err := parseSPKI(key.SPKI)
	if err != nil {
		return fmt.Errorf("stored key for %q: %w", r.Device, err)
	}
	digest := sha256.Sum256(msg)
	if !ecdsa.VerifyASN1(pub, digest[:], r.Signature) {
		return ErrSignature
	}
	return keys.ConsumeDeviceNonce(ctx, r.Device, key.SPKI, r.Nonce, r.Expires, n)
}
