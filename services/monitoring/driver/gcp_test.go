package driver

import (
	"testing"
	"time"
)

func TestParseGCPDuration(t *testing.T) {
	tests := []struct {
		in   string
		want time.Duration
		ok   bool
	}{
		{"60s", time.Minute, true},
		{"+60s", time.Minute, true},
		{"+1.5s", 1500 * time.Millisecond, true},
		{"-60s", -time.Minute, true},
		{"0s", 0, true},
		{"1m", 0, false},
		{"60", 0, false},
		{"+s", 0, false},
		{"++60s", 0, false},
		{"+-60s", 0, false},
		{"6+0s", 0, false},
		{"60-s", 0, false},
	}

	for _, tc := range tests {
		got, ok := ParseGCPDuration(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("ParseGCPDuration(%q) = (%v, %v), want (%v, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}
