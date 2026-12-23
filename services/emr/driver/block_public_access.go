package driver

import "time"

// BlockPublicAccess is the account's block-public-access setting for a Region
// and who last changed it.
type BlockPublicAccess struct {
	Configuration BlockPublicAccessConfiguration
	CreatedByArn  string
	Created       time.Time
}

// BlockPublicAccessConfiguration models BlockPublicAccessConfiguration.
type BlockPublicAccessConfiguration struct {
	BlockPublicSecurityGroupRules          *bool             `json:"BlockPublicSecurityGroupRules"`
	PermittedPublicSecurityGroupRuleRanges []PortRange       `json:"PermittedPublicSecurityGroupRuleRanges"`
	Classification                         *string           `json:"Classification,omitempty"`
	Configurations                         []Configuration   `json:"Configurations,omitempty"`
	Properties                             map[string]string `json:"Properties,omitempty"`
}

// PortRange models PortRange.
type PortRange struct {
	MinRange *int32 `json:"MinRange"`
	MaxRange *int32 `json:"MaxRange,omitempty"`
}
