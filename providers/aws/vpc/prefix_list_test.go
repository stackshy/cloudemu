package vpc

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func TestDescribeVisiblePrefixLists(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	own, err := m.CreateManagedPrefixList(ctx, driver.PrefixListConfig{Name: "p", AddressFamily: "IPv4", MaxEntries: 1})
	requireNoError(t, err)

	all, err := m.DescribeVisiblePrefixLists(ctx, "us-east-1", nil)
	requireNoError(t, err)
	assertEqual(t, 1+len(gatewayServices()), len(all))

	both, err := m.DescribeVisiblePrefixLists(ctx, "us-east-1", []string{own.ID, all[1].ID})
	requireNoError(t, err)
	assertEqual(t, 2, len(both))

	if _, err = m.DescribeVisiblePrefixLists(ctx, "us-east-1", []string{own.ID, "pl-gone"}); !errors.IsNotFound(err) {
		t.Errorf("unknown list: err = %v, want NotFound", err)
	}
}

func TestCheckPrefixListVersion(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	own, err := m.CreateManagedPrefixList(ctx, driver.PrefixListConfig{Name: "p", AddressFamily: "IPv4", MaxEntries: 1})
	requireNoError(t, err)

	requireNoError(t, m.CheckPrefixListVersion(ctx, own.ID, own.Version))

	if err := m.CheckPrefixListVersion(ctx, own.ID, own.Version+1); !errors.IsFailedPrecondition(err) {
		t.Errorf("other version: err = %v, want FailedPrecondition", err)
	}

	if err := m.CheckPrefixListVersion(ctx, "pl-gone", 1); !errors.IsNotFound(err) {
		t.Errorf("unknown list: err = %v, want NotFound", err)
	}
}

func TestRequestDefaultsAndRefusals(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	v, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	requireNoError(t, err)

	ep, err := m.CreateVPCEndpoint(ctx, driver.VPCEndpointConfig{VPCID: v.ID, ServiceName: "com.amazonaws.us-east-1.s3"})
	requireNoError(t, err)
	assertEqual(t, "Gateway", ep.EndpointType)

	_, err = m.AssociateAddress(ctx, "eipalloc-gone", driver.AssociateAddressInput{InstanceID: "i-1", NetworkInterfaceID: "eni-1"})
	assertEqual(t, "InvalidParameterCombination", errors.ReasonOf(err))

	if _, err = m.CreateNetworkInterface(ctx, "", "", nil, nil); !errors.IsInvalidArgument(err) {
		t.Errorf("no subnet: err = %v, want InvalidArgument", err)
	}
}
