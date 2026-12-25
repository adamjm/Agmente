package server

// `_acpcode/device/key` (D-163): whether the calling device has an active signing key (D-161). The
// answer holds a fingerprint of the key, never the key. The phone uses it to show the enrolment state
// before it asks for a signature.

import (
	"context"
	"errors"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/devicekeys"
	"acpcode/gateway/internal/store"
)

// serveDeviceKey answers _acpcode/device/key for the calling device. handled is false for any other
// method. device is the token's own id, so the app can fill in the enrol command; a wrong one only
// makes a signature fail, because the gateway always checks against the token.
func (s *Server) serveDeviceKey(ctx context.Context, who audit.Who, method string) (any, *rpcError, bool) {
	if method != "_acpcode/device/key" {
		return nil, nil, false
	}
	if who.Device == "" {
		return map[string]any{"enrolled": false}, nil, true
	}
	key, err := s.store.ActiveDeviceKey(ctx, who.Device)
	switch {
	case err == nil:
		return map[string]any{"enrolled": true, "device": who.Device, "fingerprint": devicekeys.Fingerprint(key.SPKI)}, nil, true
	case errors.Is(err, store.ErrNoDeviceKey), errors.Is(err, store.ErrDeviceKeyRevoked):
		return map[string]any{"enrolled": false, "device": who.Device}, nil, true
	}
	return nil, &rpcError{Code: rpcInternal, Message: "cannot read the device key"}, true
}
