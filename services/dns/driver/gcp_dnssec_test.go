package driver

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDNSSECFillGCPDefaults(t *testing.T) {
	c := &DNSSECConfig{}
	c.FillGCPDefaults()
	assert.Equal(t, &DNSSECConfig{State: "off", NonExistence: "nsec3", DefaultKeySpecs: []DNSKeySpec{}}, c)

	set := DNSSECConfig{State: "on", NonExistence: "nsec", DefaultKeySpecs: []DNSKeySpec{{}}}
	got := set
	got.FillGCPDefaults()
	assert.Equal(t, set, got)
}
