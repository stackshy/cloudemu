package driver

// Configuration is an application configuration classification.
type Configuration struct {
	Classification *string           `json:"Classification,omitempty"`
	Configurations []Configuration   `json:"Configurations,omitempty"`
	Properties     map[string]string `json:"Properties,omitempty"`
}

// EbsConfiguration models EbsConfiguration.
type EbsConfiguration struct {
	EbsOptimized          *bool                  `json:"EbsOptimized,omitempty"`
	EbsBlockDeviceConfigs []EbsBlockDeviceConfig `json:"EbsBlockDeviceConfigs,omitempty"`
}

// EbsBlockDeviceConfig models EbsBlockDeviceConfig.
type EbsBlockDeviceConfig struct {
	VolumeSpecification *VolumeSpecification `json:"VolumeSpecification,omitempty"`
	VolumesPerInstance  *int32               `json:"VolumesPerInstance,omitempty"`
}

// VolumeSpecification models VolumeSpecification.
type VolumeSpecification struct {
	VolumeType *string `json:"VolumeType,omitempty"`
	SizeInGB   *int32  `json:"SizeInGB,omitempty"`
	Iops       *int32  `json:"Iops,omitempty"`
	Throughput *int32  `json:"Throughput,omitempty"`
}

// KerberosAttributes models KerberosAttributes.
type KerberosAttributes struct {
	Realm                            *string `json:"Realm,omitempty"`
	KdcAdminPassword                 *string `json:"KdcAdminPassword,omitempty"`
	CrossRealmTrustPrincipalPassword *string `json:"CrossRealmTrustPrincipalPassword,omitempty"`
	ADDomainJoinUser                 *string `json:"ADDomainJoinUser,omitempty"`
	ADDomainJoinPassword             *string `json:"ADDomainJoinPassword,omitempty"`
}

// PlacementGroupConfig models PlacementGroupConfig.
type PlacementGroupConfig struct {
	InstanceRole      string `json:"InstanceRole"`
	PlacementStrategy string `json:"PlacementStrategy,omitempty"`
}

// MonitoringConfiguration models MonitoringConfiguration.
type MonitoringConfiguration struct {
	CloudWatchLogConfiguration *CloudWatchLogConfiguration `json:"CloudWatchLogConfiguration,omitempty"`
	S3LoggingConfiguration     *S3LoggingConfiguration     `json:"S3LoggingConfiguration,omitempty"`
}

// CloudWatchLogConfiguration models CloudWatchLogConfiguration.
type CloudWatchLogConfiguration struct {
	Enabled             *bool               `json:"Enabled"`
	EncryptionKeyArn    *string             `json:"EncryptionKeyArn,omitempty"`
	LogGroupName        *string             `json:"LogGroupName,omitempty"`
	LogStreamNamePrefix *string             `json:"LogStreamNamePrefix,omitempty"`
	LogTypes            map[string][]string `json:"LogTypes,omitempty"`
}

// S3LoggingConfiguration models S3LoggingConfiguration.
type S3LoggingConfiguration struct {
	LogTypeUploadPolicy map[string]string `json:"LogTypeUploadPolicy,omitempty"`
}

// ModifyClusterInput carries the mutable settings of ModifyCluster. A nil
// member is left unchanged.
type ModifyClusterInput struct {
	StepConcurrencyLevel *int32
	ExtendedSupport      *bool
}
