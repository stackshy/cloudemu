package configservice

import (
	stderrors "errors"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

// Local aliases for the canonical cloudemu error codes used across this package.
const (
	invalidArgCode         = errors.InvalidArgument
	failedPreconditionCode = errors.FailedPrecondition
	notFoundCode           = errors.NotFound
)

// errTemplate marks a malformed value inside a conformance pack template.
var errTemplate = stderrors.New("invalid template")

// tagged builds an error with an exception name carrying a specific Config exception name over
// a canonical cloudemu error (so HTTP status resolves via Unwrap).
func tagged(exception string, code errors.Code, format string, args ...any) error {
	return errors.NewReasonf(code, exception, format, args...)
}

func noSuchConfigRule(name string) error {
	return tagged(driver.ExNoSuchConfigRule, errors.NotFound, "the Config rule %q does not exist", name)
}

func notAProcessCheck(name string) error {
	return tagged(driver.ExNoSuchConfigRule, errors.NotFound, "the Config rule %q is not a process check rule", name)
}

func noSuchRecorder(name string) error {
	return tagged(driver.ExNoSuchConfigurationRecorder, errors.NotFound,
		"the configuration recorder %q does not exist", name)
}

func noSuchDeliveryChannel(name string) error {
	return tagged(driver.ExNoSuchDeliveryChannel, errors.NotFound, "the delivery channel %q does not exist", name)
}

func noSuchAggregator(name string) error {
	return tagged(driver.ExNoSuchConfigurationAggregator, errors.NotFound,
		"the configuration aggregator %q does not exist", name)
}

func noSuchConformancePack(name string) error {
	return tagged(driver.ExNoSuchConformancePack, errors.NotFound, "the conformance pack %q does not exist", name)
}

func noSuchOrgConfigRule(name string) error {
	return tagged(driver.ExNoSuchOrganizationConfigRule, errors.NotFound,
		"the organization config rule %q does not exist", name)
}

func noSuchOrgConformancePack(name string) error {
	return tagged(driver.ExNoSuchOrganizationConformancePack, errors.NotFound,
		"the organization conformance pack %q does not exist", name)
}

func noSuchRemediationConfig(ruleName string) error {
	return tagged(driver.ExNoSuchRemediationConfiguration, errors.NotFound,
		"no remediation configuration for rule %q", ruleName)
}

func noSuchRetentionConfig(name string) error {
	return tagged(driver.ExNoSuchRetentionConfiguration, errors.NotFound,
		"the retention configuration %q does not exist", name)
}

func noSuchStoredQuery(name string) error {
	return tagged(driver.ExResourceNotFound, errors.NotFound, "the stored query %q does not exist", name)
}

func noSuchBucket(name string) error {
	return tagged(driver.ExNoSuchBucket, errors.NotFound, "the bucket %q does not exist", name)
}

func invalidRecordingGroup(format string, args ...any) error {
	return tagged(driver.ExInvalidRecordingGroup, errors.InvalidArgument, format, args...)
}

func invalidParameter(format string, args ...any) error {
	return tagged(driver.ExInvalidParameterValue, errors.InvalidArgument, format, args...)
}

func validation(format string, args ...any) error {
	return tagged(driver.ExValidation, errors.InvalidArgument, format, args...)
}

func invalidNextToken(token string) error {
	return tagged(driver.ExInvalidNextToken, errors.InvalidArgument, "the nextToken %q is invalid", token)
}

func maxRecordersExceeded() error {
	return tagged(driver.ExMaxNumberOfConfigurationRecordersExceeded, errors.FailedPrecondition,
		"an account supports only one configuration recorder")
}

func maxDeliveryChannelsExceeded() error {
	return tagged(driver.ExMaxNumberOfDeliveryChannelsExceeded, errors.FailedPrecondition,
		"an account supports only one delivery channel")
}

func tooManyTags(limit int) error {
	return tagged(driver.ExTooManyTags, errors.InvalidArgument, "a resource may have at most %d tags", limit)
}

func resourceInUse(format string, args ...any) error {
	return tagged(driver.ExResourceInUse, errors.FailedPrecondition, format, args...)
}

func noAvailableDeliveryChannel() error {
	return tagged(driver.ExNoAvailableDeliveryChannel, errors.FailedPrecondition,
		"recording cannot start without a delivery channel")
}

func noAvailableConfigurationRecorder() error {
	return tagged(driver.ExNoAvailableConfigurationRecorder, errors.FailedPrecondition,
		"a delivery channel cannot be created without a configuration recorder")
}

func invalidResultToken(token string) error {
	return tagged(driver.ExInvalidResultToken, errors.InvalidArgument, "the result token %q is invalid", token)
}

func noRunningConfigurationRecorder() error {
	return tagged(driver.ExNoRunningConfigurationRecorder, errors.FailedPrecondition,
		"there is no configuration recorder running")
}

// s3ErrorCode names err for a snapshot delivery status with the code S3 uses.
func s3ErrorCode(err error) string {
	codes := map[errors.Code]string{
		errors.NotFound: "NoSuchBucket", errors.PermissionDenied: "AccessDenied", errors.InvalidArgument: "InvalidArgument",
	}

	if code, ok := codes[errors.GetCode(err)]; ok {
		return code
	}

	return "InternalError"
}

// errorCode names err for a notification delivery status: its canonical code.
func errorCode(err error) string {
	return errors.GetCode(err).String()
}
