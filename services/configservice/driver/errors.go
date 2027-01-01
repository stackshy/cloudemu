package driver

// AWS Config exception names, used to select the precise X-Amzn-Errortype at the
// wire layer. Config models many distinct exceptions that don't map one-to-one
// to canonical cloudemu codes, so errors carry the exception they concern.
const (
	ExNoSuchConfigRule                          = "NoSuchConfigRuleException"
	ExNoSuchConfigurationRecorder               = "NoSuchConfigurationRecorderException"
	ExNoSuchDeliveryChannel                     = "NoSuchDeliveryChannelException"
	ExNoSuchBucket                              = "NoSuchBucketException"
	ExNoSuchConfigurationAggregator             = "NoSuchConfigurationAggregatorException"
	ExNoSuchConformancePack                     = "NoSuchConformancePackException"
	ExNoSuchConfigRuleInConformancePack         = "NoSuchConfigRuleInConformancePackException"
	ExNoSuchOrganizationConfigRule              = "NoSuchOrganizationConfigRuleException"
	ExNoSuchOrganizationConformancePack         = "NoSuchOrganizationConformancePackException"
	ExNoSuchRemediationConfiguration            = "NoSuchRemediationConfigurationException"
	ExNoSuchRetentionConfiguration              = "NoSuchRetentionConfigurationException"
	ExInvalidRecordingGroup                     = "InvalidRecordingGroupException"
	ExInvalidParameterValue                     = "InvalidParameterValueException"
	ExInvalidResultToken                        = "InvalidResultTokenException"
	ExInvalidExpression                         = "InvalidExpressionException"
	ExValidation                                = "ValidationException"
	ExResourceInUse                             = "ResourceInUseException"
	ExResourceNotFound                          = "ResourceNotFoundException"
	ExResourceNotDiscovered                     = "ResourceNotDiscoveredException"
	ExMaxNumberOfConfigurationRecordersExceeded = "MaxNumberOfConfigurationRecordersExceededException"
	ExMaxNumberOfDeliveryChannelsExceeded       = "MaxNumberOfDeliveryChannelsExceededException"
	ExMaxNumberOfConfigRulesExceeded            = "MaxNumberOfConfigRulesExceededException"
	ExMaxNumberOfConformancePacksExceeded       = "MaxNumberOfConformancePacksExceededException"
	ExInvalidNextToken                          = "InvalidNextTokenException"
	ExNoAvailableConfigurationRecorder          = "NoAvailableConfigurationRecorderException"
	ExNoAvailableDeliveryChannel                = "NoAvailableDeliveryChannelException"
	ExNoRunningConfigurationRecorder            = "NoRunningConfigurationRecorderException"
	ExConformancePackTemplateValidation         = "ConformancePackTemplateValidationException"
	ExLastDeliveryChannelDeleteFailed           = "LastDeliveryChannelDeleteFailedException"
	ExTooManyTags                               = "TooManyTagsException"
)
