package server

// The token list the server checks each phone against (simplify-build-plan 2.2, K1). It is the
// config file's tokens plus the paired devices of devices.json. Every token check goes through
// lookupToken, so one place decides who may connect. The list is rebuilt on SIGHUP, and when a
// device is added or removed. A device that left loses its open sockets, its signing key and its
// push token at once.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/devices"
	"acpcode/gateway/internal/store"
)

// deviceClosedCode is the close code for a socket whose device was removed (policy violation).
const deviceClosedCode = 1008

// lookupToken is the token entry for an Authorization header, or nil when no device has it.
func (s *Server) lookupToken(header string) *config.Token {
	s.tokenMu.RLock()
	defer s.tokenMu.RUnlock()
	return findToken(s.tokens, header)
}

// stillPaired reports whether the entry a socket was admitted with is unchanged in the list.
func (s *Server) stillPaired(t config.Token) bool {
	s.tokenMu.RLock()
	defer s.tokenMu.RUnlock()
	return slices.Contains(s.tokens, t)
}

// deviceListed reports whether this identity's device may still connect.
func (s *Server) deviceListed(identity, device string) bool {
	s.tokenMu.RLock()
	defer s.tokenMu.RUnlock()
	return slices.ContainsFunc(s.tokens, func(t config.Token) bool { return t.ID == device && t.Identity == identity }) &&
		!s.isRevoked(device)
}

// setTokens replaces the list, closes the sockets it no longer admits, and returns the entries
// whose phone is gone: the id left the list, or has another token now.
func (s *Server) setTokens(tokens []config.Token) (gone []config.Token, closed int) {
	s.tokenMu.Lock()
	old := s.tokens
	s.tokens = tokens
	s.tokenMu.Unlock()
	for _, t := range old {
		if !slices.ContainsFunc(tokens, func(n config.Token) bool { return n.ID == t.ID && n.SHA256 == t.SHA256 }) {
			gone = append(gone, t)
		}
	}
	// A socket registered after this loop checks the new list itself (handleConnection).
	s.mu.Lock()
	var closing []*client
	for c := range s.clients {
		if c.token != nil && !s.stillPaired(*c.token) {
			closing = append(closing, c)
		}
	}
	s.mu.Unlock()
	for _, c := range closing {
		c.closeWith(deviceClosedCode, "device removed")
	}
	return gone, len(closing)
}

// revokeKey revokes the signing key of a device id, if it has one (D-161).
func (s *Server) revokeKey(device string) error {
	_, err := s.store.RevokeDeviceKey(context.Background(), device, time.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
	if errors.Is(err, store.ErrNoDeviceKey) {
		return nil
	}
	return err
}

// ForgetDevice drops what the gateway's store holds for a phone that left: its signing key (the key
// is revoked, not deleted) and its push token. The running gateway and `devices remove` both call it,
// so the two cannot disagree about what a removed phone keeps.
func ForgetDevice(ctx context.Context, st *store.Store, identity, device string) error {
	var keyErr error
	if _, err := st.RevokeDeviceKey(ctx, device, time.Now().UTC().Format("2006-01-02T15:04:05.000Z")); err != nil && !errors.Is(err, store.ErrNoDeviceKey) {
		keyErr = err
	}
	_, pushErr := st.DeletePushToken(ctx, identity, device)
	return errors.Join(keyErr, pushErr)
}

// forget drops what the gateway holds for a phone that left. A failure is audited: the phone is
// refused already, because it is off the list.
func (s *Server) forget(t config.Token) error {
	if err := ForgetDevice(context.Background(), s.store, t.Identity, t.ID); err != nil {
		s.audit.Log("store_error", audit.Fields{Identity: t.Identity, Device: t.ID, Reason: "device_cleanup"})
		return err
	}
	return nil
}

// reloadDevices rebuilds the token list from the config file and devices.json. A damaged devices
// file keeps the list in memory as it was, and is audited, so a bad edit never lets anyone in and
// never drops a working phone by accident.
func (s *Server) reloadDevices() error {
	s.devicesMu.Lock()
	defer s.devicesMu.Unlock()
	return s.reloadDevicesLocked()
}

// reloadDevicesLocked is reloadDevices for a caller that holds devicesMu. Reading the file and taking
// its list have to be one step: a reload that read before a phone was added, and took its list after,
// would drop that phone and revoke its key.
func (s *Server) reloadDevicesLocked() error {
	tokens, err := config.TokensWithDevices(s.cfg.StateDir, s.cfg.FileTokens)
	if err != nil {
		s.audit.Log("devices_reload_failed", audit.Fields{Reason: err.Error()})
		return err
	}
	gone, closed := s.setTokens(tokens)
	var errs []error
	for _, t := range gone {
		errs = append(errs, s.forget(t))
	}
	s.audit.Log("devices_reload", audit.Fields{Reason: fmt.Sprintf("%d tokens, %d sockets closed", len(tokens), closed)})
	return errors.Join(errs...)
}

// AddDevice pairs a device with its signing key: both are stored or neither, and it can connect at
// once. spki is nil for a device with no key. The caller has checked that its token was made by this
// gateway. An entry that would stop the next start (a clash with a config token, a bad value) is
// refused before anything is written.
//
// The key is stored first, because devices.json is what lets a phone in: a gateway that dies between
// the two leaves a key that nothing can use, not a phone that cannot approve anything.
func (s *Server) AddDevice(d devices.Device, spki []byte) error {
	s.devicesMu.Lock()
	defer s.devicesMu.Unlock()
	if _, err := config.AddDevices(s.cfg.FileTokens, []devices.Device{d}); err != nil {
		return err
	}
	if s.isRevoked(d.ID) {
		return fmt.Errorf("the id %q was revoked (revoke-token): pair the phone under another id", d.ID)
	}
	paired, err := devices.Read(s.cfg.StateDir)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(paired, func(p devices.Device) bool { return p.ID == d.ID }) {
		return fmt.Errorf("a device with id %q is already paired", d.ID) // its key stays
	}
	// A key left over from an earlier phone with this id must not sign for this one.
	if err := s.revokeKey(d.ID); err != nil {
		return err
	}
	if spki != nil {
		if err := s.store.EnrolDeviceKey(context.Background(), d.ID, spki, d.Created); err != nil {
			return err
		}
	}
	if err := devices.Add(s.cfg.StateDir, d); err != nil {
		return errors.Join(err, s.revokeKey(d.ID))
	}
	s.audit.Log("device_added", audit.Fields{Identity: d.Identity, Device: d.ID})
	err = s.reloadDevicesLocked()
	if s.deviceListed(d.Identity, d.ID) {
		return nil // what else the reload found is audited there, and is not this phone's failure
	}
	_, removeErr := devices.Remove(s.cfg.StateDir, d.ID)
	return errors.Join(err, removeErr, s.revokeKey(d.ID), errors.New("the device list was not taken"))
}

// RemoveDevice removes a paired device. Its open sockets close at once, its next upgrade is
// refused and its signing key is revoked. It reports whether a device with that id was there. It
// is refused even when the key cannot be revoked; that error is returned.
func (s *Server) RemoveDevice(id string) (bool, error) {
	s.devicesMu.Lock()
	defer s.devicesMu.Unlock()
	removed, err := devices.Remove(s.cfg.StateDir, id)
	if err != nil || !removed {
		return removed, err
	}
	s.audit.Log("device_removed", audit.Fields{Device: id})
	// Off the list in memory first, so nothing that fails after this leaves the phone connected.
	s.tokenMu.RLock()
	kept := slices.DeleteFunc(slices.Clone(s.tokens), func(t config.Token) bool { return t.ID == id })
	s.tokenMu.RUnlock()
	gone, _ := s.setTokens(kept)
	var errs []error
	for _, t := range gone {
		errs = append(errs, s.forget(t))
	}
	return true, errors.Join(append(errs, s.reloadDevicesLocked())...)
}
