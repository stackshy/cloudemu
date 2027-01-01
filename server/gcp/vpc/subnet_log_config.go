package vpc

import (
	"encoding/json"

	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const subnetLogConfigTag = netdriver.GCPSubnetLogConfigTag

// subnetLogConfig is a subnetwork's logConfig block, its VPC flow log settings.
// A nil field was never set and does not read back.
type subnetLogConfig struct {
	Enable              *bool    `json:"enable,omitempty"`
	AggregationInterval *string  `json:"aggregationInterval,omitempty"`
	FlowSampling        *float64 `json:"flowSampling,omitempty"`
	Metadata            *string  `json:"metadata,omitempty"`
	MetadataFields      []string `json:"metadataFields,omitempty"`
	FilterExpr          *string  `json:"filterExpr,omitempty"`
}

// storedLogConfig returns the flow log settings kept in a subnetwork's tags, or
// nil when it has none.
func storedLogConfig(tags map[string]string) *subnetLogConfig {
	raw := tags[subnetLogConfigTag]
	if raw == "" {
		return nil
	}

	var c subnetLogConfig
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return nil
	}

	return &c
}
