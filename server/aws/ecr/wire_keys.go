package ecr

// JSON keys and values the ECR response builders repeat.
const (
	keyRegistryID        = "registryId"
	keyRepositoryName    = "repositoryName"
	keyImageID           = "imageId"
	keyStatus            = "status"
	keySeverityCounts    = "findingSeverityCounts"
	keyValue             = "value"
	keyDescription       = "description"
	keyImageTags         = "imageTags"
	keyVersion           = "version"
	keyScore             = "score"
	keyCVSS              = "cvss"
	keySource            = "source"
	keyUploadID          = "uploadId"
	keyLayerDigest       = "layerDigest"
	keyFailureCode       = "failureCode"
	keyLayerAvailability = "layerAvailability"
	keyFailures          = "failures"
	keyTemplate          = "repositoryCreationTemplate"
	keyName              = "name"
	keySeverity          = "severity"
	keyType              = "type"
	keyScoringVector     = "scoringVector"
	keyFailureReason     = "failureReason"

	statusComplete = "COMPLETE"
	cvssVersion    = "3.1"
	cvssVector     = "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"
)
