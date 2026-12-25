package main

// `acpcode-gateway --config <file> enrol-device <device-id>` reads one PEM "PUBLIC KEY" (P-256) on
// stdin and stores it for the device. `device-key list` shows each key's fingerprint and state, and
// `device-key revoke <device-id>` revokes it (agent-builder plan 3.2, FR-72, D-161). The key is set
// only here, on the Mac: no socket method can enrol or revoke a key. Output never holds key bytes.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/devicekeys"
	"acpcode/gateway/internal/store"
)

const deviceKeyUsage = "Usage: acpcode-gateway --config <file> enrol-device <device-id> < public-key.pem\n" +
	"       acpcode-gateway --config <file> device-key list\n" +
	"       acpcode-gateway --config <file> device-key revoke <device-id>\n"

// deviceKeyStamp is the time format of the stored created and revoked columns.
const deviceKeyStamp = "2006-01-02T15:04:05.000Z"

// enrolDeviceCommand stores the key read from stdin for a device that holds a token in the config.
func enrolDeviceCommand(configPath string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] == "" {
		fmt.Fprint(stderr, deviceKeyUsage)
		return 2
	}
	device := args[0]
	cfg, db, code := openDeviceKeyStore(configPath, stderr)
	if code != 0 {
		return code
	}
	defer db.Close()
	if !hasFullToken(cfg, device) {
		fmt.Fprintf(stderr, "no full-scope token with id %q in %s: a device key belongs to a device that holds one\n", device, configPath)
		return 1
	}
	// An agent that can write the database could enrol its own key.
	if root := rootHolding(cfg, cfg.StateDir); root != "" {
		fmt.Fprintf(stderr, "refused: stateDir %s lies inside the project root %s, where agents can write. Move stateDir first.\n", cfg.StateDir, root)
		return 1
	}
	// One more byte than the limit, so an oversize key is seen as oversize.
	data, err := io.ReadAll(io.LimitReader(stdin, 4097))
	if err != nil {
		fmt.Fprintf(stderr, "cannot read the key from stdin: %v\n", err)
		return 1
	}
	spki, _, err := devicekeys.ParsePublicKeyPEM(data)
	if err != nil {
		fmt.Fprintf(stderr, "the key on stdin is refused: %v\n", err)
		return 1
	}
	if err := db.EnrolDeviceKey(context.Background(), device, spki, time.Now().UTC().Format(deviceKeyStamp)); err != nil {
		if errors.Is(err, store.ErrDeviceKeyExists) {
			fmt.Fprintf(stderr, "device %q already has an active key: revoke it first with device-key revoke\n", device)
			return 1
		}
		if errors.Is(err, store.ErrDeviceKeyUsed) {
			fmt.Fprintln(stderr, "this key was enrolled before: make a new key on the device")
			return 1
		}
		fmt.Fprintf(stderr, "cannot store the key: %v\n", err)
		return 1
	}
	gatewayID, err := db.GatewayID(context.Background())
	if err != nil {
		fmt.Fprintf(stderr, "the key is stored, but the gateway id cannot be read: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Enrolled a signing key for device %q. Fingerprint (SHA-256 of the key): %s\nGateway id (part of every signed message): %s\n", device, devicekeys.Fingerprint(spki), gatewayID)
	return 0
}

// deviceKeyCommand is `device-key list` and `device-key revoke <device-id>`.
func deviceKeyCommand(configPath string, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, deviceKeyUsage)
		return 2
	}
	_, db, code := openDeviceKeyStore(configPath, stderr)
	if code != 0 {
		return code
	}
	defer db.Close()
	ctx := context.Background()
	switch args[0] {
	case "list":
		if len(args) != 1 {
			fmt.Fprint(stderr, deviceKeyUsage)
			return 2
		}
		keys, err := db.DeviceKeys(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "cannot read the keys: %v\n", err)
			return 1
		}
		if len(keys) == 0 {
			fmt.Fprintln(stdout, "No device keys are enrolled.")
			return 0
		}
		for _, k := range keys {
			state := "active"
			if k.Revoked != "" {
				state = "revoked " + k.Revoked
			}
			fmt.Fprintf(stdout, "%s\t%s\tenrolled %s\t%s\n", k.Device, state, k.Created, devicekeys.Fingerprint(k.SPKI))
		}
		return 0
	case "revoke":
		if len(args) != 2 || args[1] == "" {
			fmt.Fprint(stderr, deviceKeyUsage)
			return 2
		}
		// Revocable whatever the config holds now, so a device removed from it cannot keep signing.
		device := args[1]
		changed, err := db.RevokeDeviceKey(ctx, device, time.Now().UTC().Format(deviceKeyStamp))
		if errors.Is(err, store.ErrNoDeviceKey) {
			fmt.Fprintf(stderr, "device %q has no signing key\n", device)
			return 1
		}
		if err != nil {
			fmt.Fprintf(stderr, "cannot revoke the key: %v\n", err)
			return 1
		}
		if !changed {
			fmt.Fprintf(stdout, "The key for device %q was already revoked.\n", device)
			return 0
		}
		fmt.Fprintf(stdout, "Revoked the signing key for device %q. Approvals it signs are refused from now on.\n", device)
		return 0
	}
	fmt.Fprint(stderr, deviceKeyUsage)
	return 2
}

func hasFullToken(cfg *config.Config, id string) bool {
	for _, t := range cfg.Tokens {
		if t.ID == id {
			return t.Scope == config.ScopeFull
		}
	}
	return false
}

// rootHolding returns the project root that holds path, or "". Both are compared as written and with
// their links followed.
func rootHolding(cfg *config.Config, path string) string {
	forms := func(p string) []string {
		if real, err := filepath.EvalSymlinks(p); err == nil && real != p {
			return []string{p, real}
		}
		return []string{p}
	}
	for _, root := range cfg.Roots {
		for _, r := range forms(root) {
			for _, p := range forms(path) {
				if config.Within(p, r) {
					return root
				}
			}
		}
	}
	return ""
}

// openDeviceKeyStore loads the config and opens the gateway database in its state directory.
func openDeviceKeyStore(configPath string, stderr io.Writer) (*config.Config, *store.Store, int) {
	cfg, err := config.Load(configPath)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return nil, nil, 1
	}
	db, err := store.Open(filepath.Join(cfg.StateDir, "gateway.db"))
	if err != nil {
		fmt.Fprintf(stderr, "cannot open the database in %s: %v\n", cfg.StateDir, err)
		return nil, nil, 1
	}
	return cfg, db, 0
}
