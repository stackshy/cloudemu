package vnet

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// ListServiceTags returns service tags of a location. The tags are a sample of
// Azure's, and their address prefixes are the documentation ranges of RFC 5737,
// not Azure addresses.
func (*Mock) ListServiceTags(_ context.Context, location string) ([]driver.ServiceTag, error) {
	region := strings.ToLower(location)
	tag := func(name, service, tagRegion string, prefixes ...string) driver.ServiceTag {
		return driver.ServiceTag{Name: name, SystemService: service, Region: tagRegion, AddressPrefixes: prefixes}
	}

	return []driver.ServiceTag{
		tag("AzureActiveDirectory", "AzureAD", "", "192.0.2.0/28"),
		tag("AzureCloud", "", "", "192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24"),
		tag("AzureCloud."+region, "", region, "192.0.2.0/24"),
		tag("Sql", "AzureSQL", "", "198.51.100.0/28"),
		tag("Storage", "AzureStorage", "", "203.0.113.0/28"),
		tag("Storage."+region, "AzureStorage", region, "203.0.113.0/29"),
	}, nil
}
