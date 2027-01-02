package vpc

import "encoding/json"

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

// storedLogConfig returns a subnetwork's flow log settings, or nil when it has
// none.
func storedLogConfig(raw json.RawMessage) *subnetLogConfig {
	if len(raw) == 0 {
		return nil
	}

	var c subnetLogConfig
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil
	}

	return &c
}
