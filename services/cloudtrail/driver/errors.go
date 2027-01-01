package driver

// CloudTrail exception names, used to select the precise X-Amzn-Errortype at the
// wire layer. CloudTrail models many distinct exceptions that don't map
// one-to-one to canonical codes, so errors carry the exception they concern.
const (
	ExTrailNotFound            = "TrailNotFoundException"
	ExTrailAlreadyExists       = "TrailAlreadyExistsException"
	ExS3BucketDoesNotExist     = "S3BucketDoesNotExistException"
	ExInvalidTrailName         = "InvalidTrailNameException"
	ExEventDataStoreNotFound   = "EventDataStoreNotFoundException"
	ExEventDataStoreAlreadyEx  = "EventDataStoreAlreadyExistsException"
	ExEventDataStoreARNInvalid = "EventDataStoreARNInvalidException"
	ExInvalidParameter         = "InvalidParameterException"
	ExResourceNotFound         = "ResourceNotFoundException"
	ExChannelNotFound          = "ChannelNotFoundException"
	ExChannelARNInvalid        = "ChannelARNInvalidException"
	ExChannelAlreadyExists     = "ChannelAlreadyExistsException"
	ExResourcePolicyNotFound   = "ResourcePolicyNotFoundException"
	ExImportNotFound           = "ImportNotFoundException"
	ExQueryIDNotFound          = "QueryIdNotFoundException"
	ExInvalidEDSStatus         = "InvalidEventDataStoreStatusException"
	ExCloudTrailARNInvalid     = "CloudTrailARNInvalidException"
	ExEDSTerminationProtected  = "EventDataStoreTerminationProtectedException"
)
