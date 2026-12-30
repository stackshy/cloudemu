package ipalloc

import (
	"net"
	"testing"
)

func TestFirstFree(t *testing.T) {
	tests := []struct {
		name   string
		layout Layout
		cidr   string
		used   map[string]bool
		want   string
	}{
		{"azure skips reserved low addresses", Azure, "10.1.0.0/24", nil, "10.1.0.4"},
		{"azure skips used", Azure, "10.1.0.0/24", map[string]bool{"10.1.0.4": true}, "10.1.0.5"},
		{"azure exhausted", Azure, "10.1.0.0/29", map[string]bool{"10.1.0.4": true, "10.1.0.5": true, "10.1.0.6": true}, ""},
		{"azure too small", Azure, "10.1.0.0/30", nil, ""},
		{"gcp first host is .2", GCP, "10.1.0.0/24", nil, "10.1.0.2"},
		{"gcp skips used", GCP, "10.1.0.0/24", map[string]bool{"10.1.0.2": true}, "10.1.0.3"},
		{"gcp exhausted", GCP, "10.1.0.0/29", map[string]bool{
			"10.1.0.2": true, "10.1.0.3": true, "10.1.0.4": true, "10.1.0.5": true,
		}, ""},
		{"gcp too small", GCP, "10.1.0.0/30", nil, ""},
		{"not ipv4", GCP, "fd00::/64", nil, ""},
		{"malformed", Azure, "nope", nil, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.layout.FirstFree(tt.cidr, tt.used); got != tt.want {
				t.Errorf("FirstFree(%q)=%q want %q", tt.cidr, got, tt.want)
			}
		})
	}
}

func TestUsable(t *testing.T) {
	tests := []struct {
		layout Layout
		ip     string
		want   bool
	}{
		{Azure, "10.1.0.4", true},
		{Azure, "10.1.255.254", true},
		{Azure, "10.1.0.1", false},
		{Azure, "10.1.255.255", false},
		{GCP, "10.1.0.2", true},
		{GCP, "10.1.0.1", false},
		{GCP, "10.1.255.253", true},
		{GCP, "10.1.255.254", false},
		{GCP, "10.99.0.5", false},
		{GCP, "bogus", false},
	}

	for _, tt := range tests {
		if got := tt.layout.Usable("10.1.0.0/16", tt.ip); got != tt.want {
			t.Errorf("layout %d Usable(%q)=%v want %v", tt.layout, tt.ip, got, tt.want)
		}
	}
}

func TestFreeBlock(t *testing.T) {
	cidrs := func(in ...string) []*net.IPNet {
		out := make([]*net.IPNet, 0, len(in))

		for _, c := range in {
			_, n, err := net.ParseCIDR(c)
			if err != nil {
				t.Fatal(err)
			}

			out = append(out, n)
		}

		return out
	}

	tests := []struct {
		name   string
		pool   string
		prefix int
		used   []*net.IPNet
		want   string
	}{
		{"first block", "10.0.0.0/8", 16, nil, "10.0.0.0"},
		{"skips a used range", "10.0.0.0/8", 16, cidrs("10.0.0.0/16"), "10.1.0.0"},
		{"skips a block a smaller range sits in", "10.0.0.0/8", 16, cidrs("10.0.5.0/24", "10.1.0.0/16"), "10.2.0.0"},
		{"skips a block inside a larger range", "10.0.0.0/8", 24, cidrs("10.0.0.0/23"), "10.0.2.0"},
		{"whole pool", "10.0.0.0/8", 8, nil, "10.0.0.0"},
		{"exhausted", "10.0.0.0/8", 8, cidrs("10.200.0.0/16"), ""},
		{"prefix wider than pool", "10.0.0.0/8", 7, nil, ""},
		{"prefix too long", "10.0.0.0/8", 33, nil, ""},
		{"whole address space", "0.0.0.0/0", 8, nil, ""},
		{"not ipv4", "fd00::/8", 16, nil, ""},
		{"malformed", "nope", 16, nil, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := FreeBlock(tt.pool, tt.prefix, tt.used); got != tt.want {
				t.Errorf("FreeBlock(%q, %d)=%q want %q", tt.pool, tt.prefix, got, tt.want)
			}
		})
	}
}
