package compute

import computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"

const (
	keyExtras    = computedriver.GCPExtrasTag
	keyNICExtras = computedriver.GCPNICTag
)

// cpuPlatform is the platform a VM reports: its minimum one when set.
func cpuPlatform(minimum string) string {
	if minimum == "" || minimum == "Automatic" {
		return defaultCPUPlatform
	}

	return minimum
}
