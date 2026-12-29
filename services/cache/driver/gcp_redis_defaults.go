package driver

import (
	"cmp"
	"strings"
)

// GCPRedisReady is the state of a usable Memorystore instance.
const GCPRedisReady = "READY"

// GCPRedisTierBasic is the tier of an instance that names none.
const GCPRedisTierBasic = "BASIC"

// GCPRedisTierOf returns the tier of an instance.
func GCPRedisTierOf(info *CacheInfo) string { return cmp.Or(info.NodeType, GCPRedisTierBasic) }

// GCPRedisNetwork returns the authorized network of an instance as a full name,
// by default the network "default" of the project.
func GCPRedisNetwork(project, network string) string {
	network = cmp.Or(network, "default")
	if strings.Contains(network, "/") {
		return network
	}

	return "projects/" + project + "/global/networks/" + network
}

// GCPRedisConnectMode returns the connect mode, by default DIRECT_PEERING.
func GCPRedisConnectMode(mode string) string { return cmp.Or(mode, "DIRECT_PEERING") }

// GCPRedisState returns the state of an instance; one without a status is ready.
func GCPRedisState(status string) string {
	if status == "" || strings.EqualFold(status, GCPRedisReady) {
		return GCPRedisReady
	}

	return status
}
