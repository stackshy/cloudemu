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

// ReleaseLabelFilter models ReleaseLabelFilter: a label prefix ("emr-5") and an
// application with an optional version ("spark@2.1.0").
type ReleaseLabelFilter struct {
	Prefix      string
	Application string
}

// SupportedInstanceType models SupportedInstanceType.
type SupportedInstanceType struct {
	Type                  string  `json:"Type"`
	MemoryGB              float32 `json:"MemoryGB"`
	StorageGB             int32   `json:"StorageGB"`
	VCPU                  int32   `json:"VCPU"`
	Is64BitsOnly          bool    `json:"Is64BitsOnly"`
	InstanceFamilyID      string  `json:"InstanceFamilyId"`
	EbsOptimizedAvailable bool    `json:"EbsOptimizedAvailable"`
	EbsOptimizedByDefault bool    `json:"EbsOptimizedByDefault"`
	NumberOfDisks         int32   `json:"NumberOfDisks"`
	EbsStorageOnly        bool    `json:"EbsStorageOnly"`
	Architecture          string  `json:"Architecture"`
}
