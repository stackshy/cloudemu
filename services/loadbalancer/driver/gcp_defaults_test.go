package driver

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGCPRuleDefaults(t *testing.T) {
	assert.Equal(t, "global", GCPScopeOrGlobal(""))
	assert.Equal(t, "regions/r", GCPScopeOrGlobal("regions/r"))
	assert.Equal(t, "TCP", GCPProtocolOrDefault(""))
	assert.Equal(t, "UDP", GCPProtocolOrDefault("UDP"))
	assert.Equal(t, "PREMIUM", GCPNetworkTierOf(nil))
	assert.Equal(t, "STANDARD", GCPNetworkTierOf(map[string]string{GCPRuleNetworkTierTag: "STANDARD"}))
}
