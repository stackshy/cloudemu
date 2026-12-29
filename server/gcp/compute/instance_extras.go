package compute

import (
	"encoding/json"

	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// instanceExtras are the instance fields the portable driver model has no place
// for and that round-trip as one block.
type instanceExtras struct {
	Description    string         `json:"description,omitempty"`
	Hostname       string         `json:"hostname,omitempty"`
	MinCPUPlatform string         `json:"minCpuPlatform,omitempty"`
	CanIPForward   bool           `json:"canIpForward"`
	DisplayDevice  *displayDevice `json:"displayDevice,omitempty"`
}

type displayDevice struct {
	EnableDisplay bool `json:"enableDisplay"`
}

const (
	keyExtras    = "cloudemu:gcp:extras"
	keyNICExtras = computedriver.GCPNICTag
)

func decodeExtras(tags map[string]string) instanceExtras {
	var e instanceExtras

	if raw := tags[keyExtras]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &e); err != nil {
			return instanceExtras{}
		}
	}

	return e
}

// cpuPlatform is the platform a VM reports: its minimum one when set.
func cpuPlatform(minimum string) string {
	if minimum == "" || minimum == "Automatic" {
		return defaultCPUPlatform
	}

	return minimum
}
