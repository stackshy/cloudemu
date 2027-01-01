package protoduration

import (
	"testing"
	"time"
)

func TestParse(t *testing.T) {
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
		{".5s", 500 * time.Millisecond, true},
		{"-.5s", -500 * time.Millisecond, true},
		{"1.s", time.Second, true},
		{"0.s", 0, true},
		{"1.000000000s", time.Second, true},
		{"060s", 0, false},
		{"01s", 0, false},
		{"00s", 0, false},
		{"-01s", 0, false},
		{"00.5s", 0, false},
		{"1.0000000001s", 0, false},
		{"1.0000000000s", 0, false},
		{"1..2s", 0, false},
		{".s", 0, false},
		{"1m", 0, false},
		{"60", 0, false},
		{"+s", 0, false},
		{"++60s", 0, false},
		{"+-60s", 0, false},
		{"6+0s", 0, false},
		{"60-s", 0, false},
	}

	for _, tc := range tests {
		got, ok := Parse(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("Parse(%q) = (%v, %v), want (%v, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}
