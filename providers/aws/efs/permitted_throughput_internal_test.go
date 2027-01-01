package efs

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
)

func TestBurstPermittedThroughputScalesWithSizeAndRegion(t *testing.T) {
	const (
		mib = 1 << 20
		gib = 1 << 30
		tib = 1 << 40
	)

	tests := []struct {
		region string
		bytes  int64
		want   float64
	}{
		{"us-east-1", 0, 100 * mib},
		{"us-east-1", tib, 100 * mib},
		{"us-east-1", 5 * tib, 500 * mib},
		{"us-east-1", 100 * tib, 3 * gib},
		{"eu-north-1", 5 * tib, 500 * mib},
		{"eu-north-1", 100 * tib, 1 * gib},
	}

	for _, tc := range tests {
		m := New(config.NewOptions(config.WithRegion(tc.region)))
		if got := m.burstPermittedThroughput(tc.bytes); got != tc.want {
			t.Errorf("%s %d bytes: got %v, want %v", tc.region, tc.bytes, got, tc.want)
		}
	}
}
