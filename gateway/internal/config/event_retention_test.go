package config

import (
	"strings"
	"testing"
)

// limits.eventRetentionDays: 0 is off (the default); otherwise 7 to 3650 (phase 23, FR-93).
func TestEventRetentionDaysRange(t *testing.T) {
	f := newProdFixture(t)
	for _, tc := range []struct {
		val any
		ok  bool
		got int64
	}{
		{nil, true, 0},
		{0, true, 0},
		{7, true, 7},
		{3650, true, 3650},
		{6, false, 0},
		{3651, false, 0},
		{-1, false, 0},
		{"30", false, 0},
	} {
		m := f.base()
		if tc.val != nil {
			m["limits"] = map[string]any{"eventRetentionDays": tc.val}
		}
		cfg, err := load(t, m)
		if !tc.ok {
			if err == nil || !strings.Contains(err.Error(), "eventRetentionDays") {
				t.Fatalf("%v: want a refusal naming the key, got %v", tc.val, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%v: refused: %v", tc.val, err)
		}
		if cfg.Limits.EventRetentionDays != tc.got {
			t.Fatalf("%v: EventRetentionDays = %d, want %d", tc.val, cfg.Limits.EventRetentionDays, tc.got)
		}
	}
}
