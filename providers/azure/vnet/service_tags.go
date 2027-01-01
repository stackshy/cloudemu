package vnet

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// ListServiceTags returns the service tags of every region. The location only
// names the version to read and filters nothing:
// https://learn.microsoft.com/rest/api/virtualnetwork/service-tags/list
// The tags are a sample of Azure's, and their address prefixes are the documentation ranges of RFC 5737,
// not Azure addresses.
func (*Mock) ListServiceTags(_ context.Context, _ string) ([]driver.ServiceTag, error) {
	tag := func(name, service, tagRegion string, prefixes ...string) driver.ServiceTag {
		return driver.ServiceTag{Name: name, SystemService: service, Region: tagRegion, AddressPrefixes: prefixes}
	}

	return []driver.ServiceTag{
		tag("AzureActiveDirectory", "AzureAD", "", "192.0.2.0/28"),
		tag("AzureCloud", "", "", "192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24"),
		tag("AzureCloud.eastus", "", "eastus", "192.0.2.0/24"),
		tag("AzureCloud.westus", "", "westus", "198.51.100.0/24"),
		tag("Sql", "AzureSQL", "", "198.51.100.0/28"),
		tag("Storage", "AzureStorage", "", "203.0.113.0/28"),
		tag("Storage.eastus", "AzureStorage", "eastus", "203.0.113.0/29"),
		tag("Storage.westus", "AzureStorage", "westus", "203.0.113.8/29"),
	}, nil
}
