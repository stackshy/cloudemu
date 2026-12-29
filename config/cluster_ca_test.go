package config_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
)

type fixedCA string

func (c fixedCA) CertPEM() []byte { return []byte(c) }

func TestClusterCAData(t *testing.T) {
	if got, want := config.NewOptions(config.WithClusterCA(fixedCA("ca"))).ClusterCAData(), "Y2E="; got != want {
		t.Errorf("ClusterCAData with a CA = %q, want %q", got, want)
	}

	if got := (&config.Options{}).ClusterCAData(); got != "" {
		t.Errorf("ClusterCAData without a CA = %q, want empty", got)
	}

	var none *config.Options
	if got := none.ClusterCAData(); got != "" {
		t.Errorf("ClusterCAData of nil options = %q, want empty", got)
	}
}
