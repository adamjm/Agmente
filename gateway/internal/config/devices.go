package config

// The paired devices as tokens (simplify-build-plan 2.2). The config file's own tokens (version 1)
// and the devices of the state folder make one list. Every device must have a token hash of its own
// and an id that no config token uses; a clash stops the start, so one token can never be read two
// ways.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

	"acpcode/gateway/internal/devices"
)

// checkDevicesWritable refuses a device list that an agent could write: a state folder inside a
// project folder (K1). A version 2 file is refused for the folder alone (checkAgentWritable); a
// version 1 file keeps working until it has a device list.
func checkDevicesWritable(cfg *Config) error {
	if _, err := os.Lstat(devices.Path(cfg.StateDir)); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	for _, r := range cfg.Roots {
		if holds(r, cfg.StateDir) {
			return fmt.Errorf("%s is in a state folder inside the project root %s: an agent could add a device to it. Move stateDir", devices.FileName, r)
		}
	}
	return nil
}

// TokensWithDevices returns the config file's tokens followed by the paired devices of the state
// folder.
func TokensWithDevices(stateDir string, fileTokens []Token) ([]Token, error) {
	if stateDir == "" {
		return append([]Token(nil), fileTokens...), nil
	}
	devs, err := devices.Read(stateDir)
	if err != nil {
		return nil, err
	}
	return AddDevices(fileTokens, devs)
}

// AddDevices returns tokens followed by devs. A device with no scope is full. A device that
// repeats an id or a hash of another entry, or has an unknown scope, is an error.
func AddDevices(tokens []Token, devs []devices.Device) ([]Token, error) {
	out := append([]Token(nil), tokens...)
	for _, d := range devs {
		scope := d.Scope
		if scope == "" {
			scope = ScopeFull
		}
		if !slices.Contains(TokenScopes, scope) {
			return nil, fmt.Errorf("device %q has an unknown scope: \"full\", \"intent\" or \"connector\"", d.ID)
		}
		// An entry identical to one already listed is the same phone: setup writes the devices of a
		// converted file before its config, so a crash between the two leaves exactly this.
		listed := false
		for _, t := range out {
			if t.ID == d.ID && t.SHA256 == d.SHA256 {
				listed = true
				break
			}
			if t.ID == d.ID {
				return nil, fmt.Errorf("device id %q is also a token id in the config file", d.ID)
			}
			if t.SHA256 == d.SHA256 {
				return nil, fmt.Errorf("device %q has the same token as an entry in the config file", d.ID)
			}
		}
		if !listed {
			out = append(out, Token{ID: d.ID, Identity: d.Identity, SHA256: d.SHA256, Scope: scope})
		}
	}
	return out, nil
}
