package server

// The device signature on an admin change (FR-72, D-161, D-163). A change to a host-side list is
// accepted only with a signature from the enrolled key of the device that holds the token. The check
// runs before any write and before any stored detail is read. The device is the token's own id
// (who.Device), never a field of the request. The content hash is the gateway's own hash of the exact
// text the change carries. The builder's import (D-165) uses the same check.

import (
	"context"
	"encoding/base64"
	"errors"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/devicekeys"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/store"
)

// Signed-action names (the devicekeys action pattern). A signature is for one of these only.
const (
	actionMCPServerPut    = "mcp_server_put"
	actionMCPServerDelete = "mcp_server_delete"
)

// Refusal reasons of the signature check, in data.reason. They are fixed words, never a value.
const (
	reasonSignatureRequired = "signature_required"
	reasonNotEnrolled       = "not_enrolled"
	reasonSignatureExpired  = "signature_expired"
	reasonSignatureInvalid  = "signature_invalid"
	reasonNonceReused       = "nonce_reused"
)

// signatureRefusal is the -32001 refusal for a signature reason.
func signatureRefusal(reason string) *rpcError {
	msg := map[string]string{
		reasonSignatureRequired: "this change must be signed by an enrolled device",
		reasonNotEnrolled:       "this device has no enrolled signing key",
		reasonSignatureExpired:  "the signature has expired",
		reasonSignatureInvalid:  "the signature does not match this change",
		reasonNonceReused:       "this signature was already used",
	}[reason]
	return &rpcError{Code: rpcRefused, Message: msg, Data: map[string]any{"reason": reason}}
}

// verifySignature checks params.signature for one action on content whose SHA-256 is contentSHA256.
// On success the nonce is used and nil is returned. On a refusal it returns the -32001 error, and the
// audit line carries the reason and the method, never the content.
func (s *Server) verifySignature(ctx context.Context, who audit.Who, action, contentSHA256 string, params *jsonv.Value) *rpcError {
	reason := s.checkSignature(ctx, who, action, contentSHA256, params)
	if reason != "" {
		s.audit.Log("mcp_refused", with(who, audit.Fields{Method: action, Reason: reason}))
		return signatureRefusal(reason)
	}
	return nil
}

// checkSignature returns "" when the signature is good, else the reason.
func (s *Server) checkSignature(ctx context.Context, who audit.Who, action, contentSHA256 string, params *jsonv.Value) string {
	sig := params.Get("signature")
	if sig.IsNull() {
		return reasonSignatureRequired
	}
	if sig.Kind != jsonv.Object {
		return reasonSignatureInvalid
	}
	nonce, okNonce := sig.Get("nonce").StringValue()
	text, okSig := sig.Get("sig").StringValue()
	expires, okExpires := sig.Get("expires").Int()
	raw, err := base64.StdEncoding.DecodeString(text)
	if !okNonce || !okSig || !okExpires || err != nil || who.Device == "" {
		return reasonSignatureInvalid
	}
	err = devicekeys.Verify(ctx, s.store, devicekeys.Expect{Action: action, ContentSHA256: contentSHA256, Device: who.Device}, time.Now(),
		devicekeys.Request{Action: action, ContentSHA256: contentSHA256, Device: who.Device, Nonce: nonce, Expires: expires, Signature: raw})
	switch {
	case err == nil:
		return ""
	case errors.Is(err, devicekeys.ErrExpired), errors.Is(err, devicekeys.ErrLifetime):
		return reasonSignatureExpired
	case errors.Is(err, store.ErrNonceReused):
		return reasonNonceReused
	case errors.Is(err, store.ErrNoDeviceKey), errors.Is(err, store.ErrDeviceKeyRevoked):
		return reasonNotEnrolled
	}
	return reasonSignatureInvalid
}
