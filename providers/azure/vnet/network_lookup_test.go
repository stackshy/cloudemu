package vnet

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func TestFindAzureNetworkResources(t *testing.T) {
	m := newRefMock(t)
	ctx := t.Context()

	a, err := m.FindAzureVNet(ctx, "", "a")
	require.NoError(t, err)
	assert.Equal(t, "10.0.0.0/16", a.CIDRBlock)

	s, err := m.FindAzureSubnet(ctx, a.ID, "s")
	require.NoError(t, err)
	assert.Equal(t, a.ID, s.VPCID)

	_, err = m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{
		Name: "g", VPCID: a.ID, Tags: map[string]string{tagNSGName: "g", tagNSGGroup: "rg"},
	})
	require.NoError(t, err)

	_, err = m.FindAzureNSG(ctx, "RG", "g")
	require.NoError(t, err)

	for want, find := range map[string]func() error{
		"virtualNetwork a not found":       func() error { return errOnly(m.FindAzureVNet(ctx, "other", "a")) },
		"subnet x not found":               func() error { return errOnly(m.FindAzureSubnet(ctx, a.ID, "x")) },
		"networkSecurityGroup x not found": func() error { return errOnly(m.FindAzureNSG(ctx, "rg", "x")) },
		"routeTable x not found":           func() error { return errOnly(m.FindAzureRouteTable(ctx, "rg", "x")) },
		"publicIPAddress one not found":    func() error { return errOnly(m.FindAzurePublicIP(ctx, "other", "one")) },
		"natGateway x not found":           func() error { return errOnly(m.FindAzureNATGateway(ctx, "rg", "x")) },
	} {
		checkRefused(t, find(), cerrors.NotFound, want)
	}
}

func errOnly[T any](_ T, err error) error { return err }
