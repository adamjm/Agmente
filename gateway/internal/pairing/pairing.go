// Package pairing holds the pure parts of pairing a phone (simplify-build-plan stage 3, D-177): the
// one-time secret, the six digits both screens show, the device id, the phone's name, and the
// window the secret opens. It does no I/O and starts no timers; the server runs the window's clock.
//
// The phone opens /pair with the secret as its bearer token. The Mac keeps only the SHA-256 of the
// secret. The digits join the gateway id, a fresh nonce, the phone's key and that hash, so both
// screens show the same number only for the key the Mac holds. They guard against a second phone with
// a copied code. They do not guard against someone who can read and change the TLS connection: that one
// chooses the nonce the phone gets, and can try nonces until the numbers match. TLS is what stops it.
package pairing

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Domain is the first line of the digits' input. A change here changes the digits on both sides.
const Domain = "acpcode-pair-v2"

// WindowLength is how long a window stays open: five minutes, as the contract says.
const WindowLength = 5 * time.Minute

// MaxNameBytes is the longest phone name the Mac shows (64 bytes).
const MaxNameBytes = 64

var (
	// ErrNoWindow is a secret for a window that is not open.
	ErrNoWindow = errors.New("no pairing window is open")
	// ErrWrongSecret is a secret that is not the open window's.
	ErrWrongSecret = errors.New("the pairing secret is wrong")
	// ErrUsed is an offer for a window that already has one.
	ErrUsed = errors.New("the pairing window was already used")
	// ErrExpired is a window whose time has run out.
	ErrExpired = errors.New("the pairing window expired")
)

// NewSecret returns the one-time secret: 32 random bytes as base64url without padding, 43 characters.
func NewSecret() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// SecretHash is the SHA-256 of the secret's text as lowercase hex. It is what the Mac keeps.
func SecretHash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// Nonce returns a fresh 16-byte nonce as 32 lowercase hex digits.
func Nonce() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

// Digits are the six digits both sides show. spki is the phone's key as SubjectPublicKeyInfo DER;
// secretHash is SecretHash of the secret. The phone computes the same value from the secret's text.
//
// SHA-256 of Domain, gatewayID, nonce, the SHA-256 hex of spki and secretHash, joined by newlines with
// no newline at the end. The first four bytes, read as a big-endian number, modulo 1,000,000, with
// leading zeros.
func Digits(gatewayID, nonce string, spki []byte, secretHash string) string {
	keyHash := sha256.Sum256(spki)
	line := strings.Join([]string{Domain, gatewayID, nonce, hex.EncodeToString(keyHash[:]), secretHash}, "\n")
	sum := sha256.Sum256([]byte(line))
	value := binary.BigEndian.Uint32(sum[:4])
	return fmt.Sprintf("%06d", value%1_000_000)
}

// Window is the one window a secret opens. It keeps the secret's hash, the expiry, and whether an
// offer holds it. It is not safe for concurrent use: the server holds its lock around each call.
type Window struct {
	secretHash string
	expires    time.Time
	phase      Phase
}

// Phase is where a window stands.
type Phase int

const (
	// Open: no offer yet. The next valid offer takes it.
	Open Phase = iota
	// Claimed: an offer holds it and waits for the Mac's answer.
	Claimed
	// Used: the offer ended, answered, refused or left. Later sockets with the secret are told so.
	Used
)

// NewWindow opens a window for secret that lasts length from now.
func NewWindow(secret string, now time.Time, length time.Duration) *Window {
	return &Window{secretHash: SecretHash(secret), expires: now.Add(length)}
}

// SecretHashHex is the stored hash of the window's secret, for the digits.
func (w *Window) SecretHashHex() string { return w.secretHash }

// Phase reports where the window stands.
func (w *Window) Phase() Phase { return w.phase }

// Expired reports whether the window's time has run out at now.
func (w *Window) Expired(now time.Time) bool { return !now.Before(w.expires) }

// Accept checks a presented secret at upgrade time. Expiry and the secret are both checked; a
// window that is Claimed or Used still accepts the right secret, so the socket can be told so.
func (w *Window) Accept(secret string, now time.Time) error {
	if w.Expired(now) {
		return ErrExpired
	}
	presented := sha256.Sum256([]byte(secret))
	stored, err := hex.DecodeString(w.secretHash)
	if err != nil || subtle.ConstantTimeCompare(presented[:], stored) != 1 {
		return ErrWrongSecret
	}
	return nil
}

// Claim gives the window to the offer that came first. Only an Open window can be claimed.
func (w *Window) Claim(now time.Time) error {
	if w.Expired(now) {
		return ErrExpired
	}
	if w.phase != Open {
		return ErrUsed
	}
	w.phase = Claimed
	return nil
}

// Finish marks the window Used: its offer was answered, refused, or its phone left. Later sockets
// that hold the secret are told so, until the command that opened the window goes away.
func (w *Window) Finish() { w.phase = Used }

// Name cleans the phone's name for the Mac. Only characters that show are kept (no control, format,
// direction or unassigned ones, which could rewrite what the terminal shows), every run of spaces is
// one space, and it is cut to MaxNameBytes on a character boundary. Nothing left is "iPhone".
func Name(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if unicode.IsGraphic(r) && r != utf8.RuneError {
			b.WriteRune(r)
		}
	}
	text := strings.Join(strings.Fields(b.String()), " ")
	for len(text) > MaxNameBytes {
		_, size := utf8.DecodeLastRuneInString(text)
		text = text[:len(text)-size]
	}
	if text = strings.TrimSpace(text); text == "" {
		return "iPhone"
	}
	return text
}

var notIDChar = regexp.MustCompile(`[^a-z0-9]+`)

// DeviceIDBase turns a phone's name into the start of a device id: lowercase letters and digits,
// runs of anything else as one hyphen, at most 40 characters, "phone" when nothing is left.
func DeviceIDBase(name string) string {
	s := notIDChar.ReplaceAllString(strings.ToLower(name), "-")
	s = strings.Trim(s, "-")
	if len(s) > 40 {
		s = strings.TrimRight(s[:40], "-")
	}
	if s == "" {
		return "phone"
	}
	return s
}

// DeviceID is DeviceIDBase, a hyphen, and four random lowercase hex digits. suffix returns them.
func DeviceID(name string, suffix string) string {
	return DeviceIDBase(name) + "-" + suffix
}

// NewSuffix returns four random lowercase hex digits for a device id.
func NewSuffix() (string, error) {
	raw := make([]byte, 2)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}
