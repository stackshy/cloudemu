package vnet

import (
	"context"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAllocateAddressIPv6ReturnsIPv6Address(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	eip, err := m.AllocateAddress(ctx, driver.ElasticIPConfig{IPVersion: "IPv6"})
	require.NoError(t, err)
	assert.True(t, strings.Contains(eip.PublicIP, ":"), "IPv6 allocation got %q", eip.PublicIP)
	assert.Equal(t, "IPv6", eip.IPVersion)
}
