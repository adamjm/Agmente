package server

// The phone's side of pairing (simplify-build-plan stage 3, D-177). A phone opens /pair with the
// one-time secret of an open window as its bearer token. The secret opens nothing else, and /pair
// accepts nothing but the secret. Such a socket never reaches handleMessage. The Mac says hello with a
// commitment to a fresh nonce first; the phone sends one offer; the Mac sends a check that reveals the
// nonce, and then gets the answer the person gave on the Mac. Only the first valid offer takes the
// window; every later socket that holds the secret is told "used".
//
// The window and its offer are held under pair.mu. The Mac's answer and the phone's socket meet there,
// so an answer, a timeout and a dropped phone each decide the offer once. From then on the offer's own
// socket is the one that tells the `pair` command what happened, so it hears exactly one result.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/devicekeys"
	"acpcode/gateway/internal/devices"
	"acpcode/gateway/internal/pairing"
	"acpcode/gateway/internal/store"
)

const (
	pairPath = "/pair"
	// maxPairSockets caps the /pair sockets open at once. A pairing needs one.
	maxPairSockets = 4
	// maxPairMessages is how many messages a /pair socket may send: the offer, and a few spare.
	maxPairMessages = 4
	// maxPairMessageBytes bounds one message on /pair (8 KiB; an offer with a key is about 500 bytes).
	maxPairMessageBytes = 8 * 1024
	// pairStamp is the time format of the created column of a device.
	pairStamp = "2006-01-02T15:04:05.000Z"
)

// Outcomes the Mac reports to the `pair` command. The command prints one sentence for each.
const (
	outcomePaired    = "paired"
	outcomeDeclined  = "declined"
	outcomeExpired   = "expired"
	outcomePhoneLeft = "phone_left"
	outcomeReplaced  = "replaced"
	outcomeFailed    = "failed"
)

// pairDecision is how an offer is decided, by the answer or by the window ending.
type pairDecision int

const (
	decideYes pairDecision = iota
	decideNo
	decideExpired
	decideCLIGone
	decideReplaced
	decidePhoneLeft
)

// pairManager holds the one open window and the number of /pair sockets. Its lock covers every field.
type pairManager struct {
	mu      sync.Mutex
	cur     *pairWindow    // the open window, nil when none
	socks   int            // /pair sockets open
	closed  bool           // the gateway is stopping: no new window, no new socket
	serving sync.WaitGroup // /pair sockets being served, so a stop does not cut a pairing in half
}

// pairWindow is one window: its secret's state (pairing.Window), the `pair` command that opened it, and
// the offer that holds it, if any.
type pairWindow struct {
	win   *pairing.Window
	owner *ctlConn // the `pair` command that opened the window
	timer *time.Timer
	ended chan struct{} // closed when the window leaves the manager
	done  bool          // ended has been closed
	offer *pairOffer    // the offer that holds the window, nil until one is valid
}

// pairOffer is a valid offer that holds the window until the Mac answers it.
type pairOffer struct {
	name   string
	spki   []byte
	decide chan pairDecision // room for one decision, so a sender never waits
}

// pairPhone is one /pair socket.
type pairPhone struct {
	client string
	gone   chan struct{} // closed when the socket's reader ends
}

// left reports whether the phone's socket has ended.
func (ph *pairPhone) left() bool {
	select {
	case <-ph.gone:
		return true
	default:
		return false
	}
}

// pairAccept reports whether secret opens the current window. It is the upgrade's check.
func (s *Server) pairAccept(secret string) (*pairWindow, error) {
	s.pair.mu.Lock()
	defer s.pair.mu.Unlock()
	pw := s.pair.cur
	if pw == nil {
		return nil, pairing.ErrNoWindow
	}
	if err := pw.win.Accept(secret, time.Now()); err != nil {
		return nil, err
	}
	return pw, nil
}

// handlePairUpgrade serves /pair. The origin and lock-out checks have run. A wrong secret or no window
// is 401 and counts as a failed login; a full set of /pair sockets is 429.
func (s *Server) handlePairUpgrade(w http.ResponseWriter, r *http.Request, client string) {
	secret, ok := parseBearer(r.Header.Get("Authorization"))
	var pw *pairWindow
	var err error
	if ok {
		pw, err = s.pairAccept(secret)
	} else {
		err = pairing.ErrNoWindow
	}
	if err != nil {
		s.limiter.recordFailure(client)
		s.audit.Log("reject", audit.Fields{Client: client, Status: 401, Reason: "pair_secret"})
		reject(w, http.StatusUnauthorized, map[string]string{"WWW-Authenticate": "Bearer"})
		return
	}
	s.pair.mu.Lock()
	if s.pair.closed || s.pair.socks >= maxPairSockets {
		s.pair.mu.Unlock()
		s.audit.Log("reject", audit.Fields{Client: client, Status: 429, Reason: "pair_busy"})
		reject(w, http.StatusTooManyRequests, map[string]string{"Retry-After": "5"})
		return
	}
	s.pair.socks++
	s.pair.serving.Add(1)
	s.pair.mu.Unlock()
	defer func() {
		s.pair.mu.Lock()
		s.pair.socks--
		s.pair.mu.Unlock()
		s.pair.serving.Done()
	}()

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return // Accept has written the error response
	}
	s.servePair(ws, &pairPhone{client: client, gone: make(chan struct{})}, pw)
}

// servePair runs one /pair socket from its hello to its end. pw is the window the secret opened.
func (s *Server) servePair(ws *websocket.Conn, ph *pairPhone, pw *pairWindow) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer ws.CloseNow()
	ws.SetReadLimit(maxPairMessageBytes)

	// One reader takes every message, so a close is seen while the main goroutine waits for the Mac.
	msgs := make(chan []byte, maxPairMessages)
	go func() {
		defer close(ph.gone)
		for n := 0; ; n++ {
			typ, data, err := ws.Read(ctx)
			if err != nil {
				return
			}
			if n == maxPairMessages {
				// This goroutine is the reader, so the close handshake can be read here.
				_ = ws.Close(websocket.StatusPolicyViolation, "too many messages")
				return
			}
			if typ != websocket.MessageText {
				data = nil
			}
			select {
			case msgs <- data:
			case <-ctx.Done():
				return
			}
		}
	}()

	// The commitment is the first message. The nonce in it is new for this socket, depends on nothing the
	// phone sends, and goes out again only in check, after an offer has taken the window. So the phone can
	// tell that the nonce was fixed before its key left (D-177, simplify-build-plan 3). A phone that sends
	// its offer without waiting for hello gains nothing by it.
	gatewayID, err := s.store.GatewayID(ctx)
	if err != nil {
		s.pairFail(ws, ph, "gateway id")
		return
	}
	nonce, err := pairing.Nonce()
	if err != nil {
		s.pairFail(ws, ph, "nonce")
		return
	}
	hello, _ := json.Marshal(map[string]string{"type": "hello", "commit": pairing.Commit(gatewayID, nonce)})
	if err := s.pairWrite(ctx, ws, hello); err != nil {
		return
	}

	// The first message from the phone must be the offer. The window's end is answered without one.
	var first []byte
	select {
	case first = <-msgs:
	case <-pw.ended:
		s.pairRefuseEnded(ws, ph, pw)
		return
	case <-ph.gone:
		return
	}
	offer, reason := parsePairOffer(first)
	if reason != "" {
		s.pairRefuse(ws, ph, reason)
		return
	}
	spki, _, err := devicekeys.ParsePublicKeyPEM([]byte(offer.publicKey))
	if err != nil {
		s.pairRefuse(ws, ph, "bad_key")
		return
	}
	// Claim the window. A window that is not the current one, or is claimed, is "used"; an ended one,
	// expired.
	name := pairing.Name(offer.name)
	s.pair.mu.Lock()
	if s.pair.cur != pw {
		s.pair.mu.Unlock()
		s.pairRefuseEnded(ws, ph, pw)
		return
	}
	if err := pw.win.Claim(time.Now()); err != nil {
		s.pair.mu.Unlock()
		if errors.Is(err, pairing.ErrUsed) {
			s.pairRefuse(ws, ph, "used")
		} else {
			s.pairRefuse(ws, ph, "expired")
		}
		return
	}
	off := &pairOffer{name: name, spki: spki, decide: make(chan pairDecision, 1)}
	pw.offer = off
	owner := pw.owner
	digits := pairing.Digits(gatewayID, nonce, spki, pw.win.SecretHashHex())
	s.pair.mu.Unlock()
	s.audit.Log("pair_offered", audit.Fields{Client: ph.client})

	check, _ := json.Marshal(map[string]string{"type": "check", "nonce": nonce, "gatewayId": gatewayID})
	if err := s.pairWrite(ctx, ws, check); err != nil {
		s.pairPhoneLeft(pw, off, ph)
		return
	}
	owner.send(map[string]any{"event": "offer", "name": name, "digits": digits})

	var decision pairDecision
	select {
	case decision = <-off.decide:
	case <-ph.gone:
		s.pairPhoneLeft(pw, off, ph)
		return
	}
	result := func(outcome string) { owner.send(map[string]any{"event": "result", "outcome": outcome}) }
	// The command hears the result before the phone is told: closing the socket waits for the phone.
	switch decision {
	case decideYes:
		s.pairFinish(ctx, ws, ph, off, owner, gatewayID)
	case decideNo:
		result(outcomeDeclined)
		s.pairRefuse(ws, ph, "declined")
	case decideExpired:
		result(outcomeExpired)
		s.pairRefuse(ws, ph, "expired")
	case decideReplaced:
		result(outcomeReplaced)
		s.pairRefuse(ws, ph, "declined")
	case decideCLIGone:
		// The command went away, or the gateway is stopping. Nobody is left to tell.
		s.pairRefuse(ws, ph, "declined")
	}
}

// pairFinish pays out a yes: the device and its key are stored together or not at all, and the token
// goes over this socket only. If the phone is gone, or the token does not reach it, nothing is kept.
func (s *Server) pairFinish(ctx context.Context, ws *websocket.Conn, ph *pairPhone, off *pairOffer, owner *ctlConn, gatewayID string) {
	result := func(outcome string) { owner.send(map[string]any{"event": "result", "outcome": outcome}) }
	phoneLeft := func() {
		s.audit.Log("pair_refused", audit.Fields{Client: ph.client, Reason: "phone_left"})
		result(outcomePhoneLeft)
	}
	if ph.left() {
		phoneLeft()
		return
	}
	id, err := s.newDeviceID(off.name)
	if err != nil {
		result(outcomeFailed)
		s.pairFail(ws, ph, "device id")
		return
	}
	token, err := newDeviceToken()
	if err != nil {
		result(outcomeFailed)
		s.pairFail(ws, ph, "token")
		return
	}
	device := devices.Device{
		ID: id, Identity: s.pairIdentity(), SHA256: HashToken(token),
		Scope: config.ScopeFull, Name: off.name, Created: time.Now().UTC().Format(pairStamp),
	}
	switch err := s.AddDevice(device, off.spki); {
	case errors.Is(err, store.ErrDeviceKeyUsed):
		// The key was paired before: the phone has to make a new one.
		result(outcomeFailed)
		s.pairRefuse(ws, ph, "bad_key")
		return
	case err != nil:
		result(outcomeFailed)
		s.pairFail(ws, ph, "store device")
		return
	}
	paired, _ := json.Marshal(map[string]string{
		"type": "paired", "token": token, "device": id, "identity": device.Identity, "gatewayId": gatewayID,
	})
	if ph.left() || s.pairWrite(ctx, ws, paired) != nil {
		s.undoPair(id)
		phoneLeft()
		return
	}
	// The command hears it first: closing the socket waits for the phone's close frame.
	s.audit.Log("pair_done", audit.Fields{Identity: device.Identity, Device: id})
	owner.send(map[string]any{"event": "result", "outcome": outcomePaired, "name": off.name, "device": id})
	_ = ws.Close(websocket.StatusNormalClosure, "paired")
}

// undoPair removes a device that was stored for a pairing that did not reach the phone.
func (s *Server) undoPair(id string) {
	if _, err := s.RemoveDevice(id); err != nil {
		s.audit.Log("store_error", audit.Fields{Device: id, Reason: "pair_undo"})
	}
}

// pairPhoneLeft ends an offer whose phone went away. If the offer was decided in the same moment the
// decision is dropped: there is no phone to give a token to, so nothing is stored either way.
func (s *Server) pairPhoneLeft(pw *pairWindow, off *pairOffer, ph *pairPhone) {
	s.pair.mu.Lock()
	if pw.offer == off {
		pw.offer = nil
		pw.win.Finish()
	}
	owner := pw.owner
	s.pair.mu.Unlock()
	s.audit.Log("pair_refused", audit.Fields{Client: ph.client, Reason: "phone_left"})
	owner.send(map[string]any{"event": "result", "outcome": outcomePhoneLeft})
}

// pairOfferFields are the offer's values once they have been checked.
type pairOfferFields struct{ name, publicKey string }

// parsePairOffer reads the offer: one object of exactly these four keys, each once, spelled so, and
// nothing after it. encoding/json alone would take "NAME" for "name" and the last of two.
func parsePairOffer(data []byte) (pairOfferFields, string) {
	bad := func() (pairOfferFields, string) { return pairOfferFields{}, "bad_offer" }
	if len(data) > maxPairMessageBytes {
		return bad()
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return bad()
	}
	values := map[string]any{}
	for dec.More() {
		key, err := dec.Token()
		name, isName := key.(string)
		if _, again := values[name]; err != nil || !isName || again {
			return bad()
		}
		var value any
		if err := dec.Decode(&value); err != nil {
			return bad()
		}
		values[name] = value
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return bad()
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return bad()
	}
	name, hasName := values["name"].(string)
	publicKey, hasKey := values["publicKey"].(string)
	if len(values) != 4 || values["type"] != "offer" || values["version"] != float64(1) || !hasName || !hasKey {
		return bad()
	}
	return pairOfferFields{name: name, publicKey: publicKey}, ""
}

// pairWrite sends one message to the phone, with a bound on the wait.
func (s *Server) pairWrite(ctx context.Context, ws *websocket.Conn, data []byte) error {
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return ws.Write(wctx, websocket.MessageText, data)
}

// pairRefuse tells the phone why, closes its socket, and audits the refusal. The reason is a fixed word.
func (s *Server) pairRefuse(ws *websocket.Conn, ph *pairPhone, reason string) {
	msg, _ := json.Marshal(map[string]string{"type": "refused", "reason": reason})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = ws.Write(ctx, websocket.MessageText, msg)
	_ = ws.Close(websocket.StatusPolicyViolation, reason)
	s.audit.Log("pair_refused", audit.Fields{Client: ph.client, Reason: reason})
}

// pairRefuseEnded refuses a socket whose window ended before it offered: used if the window was used,
// else expired.
func (s *Server) pairRefuseEnded(ws *websocket.Conn, ph *pairPhone, pw *pairWindow) {
	s.pair.mu.Lock()
	reason := "expired"
	if pw.win.Phase() == pairing.Used {
		reason = "used"
	}
	s.pair.mu.Unlock()
	s.pairRefuse(ws, ph, reason)
}

// pairFail closes a socket after a failure of the gateway itself. The phone is told nothing it could
// read as a reason. The audit log names the step, never the error's text, which may hold a path.
func (s *Server) pairFail(ws *websocket.Conn, ph *pairPhone, step string) {
	_ = ws.Close(websocket.StatusInternalError, "pairing failed")
	s.audit.Log("pair_refused", audit.Fields{Client: ph.client, Reason: "failed"})
	s.audit.Log("store_error", audit.Fields{Client: ph.client, Reason: "pair_" + strings.ReplaceAll(step, " ", "_")})
}

// pairIdentity is the identity a new phone gets: the one all full devices share, else "owner" (D-177).
func (s *Server) pairIdentity() string {
	s.tokenMu.RLock()
	defer s.tokenMu.RUnlock()
	seen := map[string]bool{}
	for _, t := range s.tokens {
		if t.Scope == "" || t.Scope == config.ScopeFull {
			seen[t.Identity] = true
		}
	}
	if len(seen) == 1 {
		for id := range seen {
			return id
		}
	}
	return "owner"
}

// newDeviceID makes an id no paired device uses: the phone's name and four hex digits.
func (s *Server) newDeviceID(name string) (string, error) {
	for range 8 {
		suffix, err := pairing.NewSuffix()
		if err != nil {
			return "", err
		}
		id := pairing.DeviceID(name, suffix)
		used := s.isRevoked(id)
		s.tokenMu.RLock()
		for _, t := range s.tokens {
			used = used || t.ID == id
		}
		s.tokenMu.RUnlock()
		if !used {
			return id, nil
		}
	}
	return "", errors.New("no free device id")
}

// newDeviceToken is the phone's bearer token: 256 random bits, base64url without padding.
func newDeviceToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}
