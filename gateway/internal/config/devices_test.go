package config

// The paired devices join the config file's own tokens into one list (K1): no token can be read two
// ways, and a scope the gateway does not know never becomes "full".

import (
	"strings"
	"testing"

	"acpcode/gateway/internal/devices"
)

func TestAddDevices(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	have := []Token{{ID: "mac", Identity: "owner", SHA256: a, Scope: ScopeFull}}

	got, err := AddDevices(have, []devices.Device{{ID: "phone", Identity: "owner", SHA256: b}})
	must(t, err)
	if len(got) != 2 || got[1].Scope != ScopeFull {
		t.Fatalf("a device with no scope is full: %+v", got)
	}
	got, err = AddDevices(have, []devices.Device{{ID: "siri", Identity: "owner", SHA256: b, Scope: "intent"}})
	must(t, err)
	if got[1].Scope != "intent" {
		t.Fatalf("the scope is kept: %+v", got)
	}
	for name, devs := range map[string][]devices.Device{
		"unknown scope": {{ID: "x", Identity: "owner", SHA256: b, Scope: "Full"}},
		"config id":     {{ID: "mac", Identity: "other", SHA256: b}},
		"config token":  {{ID: "x", Identity: "owner", SHA256: a}},
		"device id twice": {{ID: "x", Identity: "owner", SHA256: b},
			{ID: "x", Identity: "owner", SHA256: strings.Repeat("c", 64)}},
		"device token twice": {{ID: "x", Identity: "owner", SHA256: b}, {ID: "y", Identity: "owner", SHA256: b}},
	} {
		if _, err := AddDevices(have, devs); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if len(have) != 1 {
		t.Fatal("the config's own list changed")
	}
}
