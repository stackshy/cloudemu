package driver_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// wrapped is a driver a library user puts around another one.
type wrapped struct{ driver.Networking }

func (w wrapped) UnwrapNetworking() driver.Networking { return w.Networking }

func TestNetworkingAsReachesTheInnerDriver(t *testing.T) {
	n := wrapped{wrapped{cloudemu.NewGCP().VPC}}

	if _, ok := driver.Networking(n).(driver.GCPAddressStore); ok {
		t.Fatal("the wrapper itself should not claim the capability")
	}

	if _, ok := driver.NetworkingAs[driver.GCPNetResourceStore](n); !ok {
		t.Error("GCPNetResourceStore not reachable through the wrappers")
	}

	if _, ok := driver.NetworkingAs[driver.AzureNetworkInterfaces](n); ok {
		t.Error("a GCP driver reported an Azure capability")
	}
}
