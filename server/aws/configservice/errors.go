package configservice

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	cfgdriver "github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

// errorTable holds the AWS Config exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: cfgdriver.ExResourceInUse},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: "ResourceConcurrentModificationException"},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			cfgdriver.ExInvalidExpression,
			cfgdriver.ExInvalidNextToken,
			cfgdriver.ExInvalidParameterValue,
			cfgdriver.ExInvalidResultToken,
			cfgdriver.ExLastDeliveryChannelDeleteFailed,
			cfgdriver.ExMaxNumberOfConfigRulesExceeded,
			cfgdriver.ExMaxNumberOfConfigurationRecordersExceeded,
			cfgdriver.ExMaxNumberOfConformancePacksExceeded,
			cfgdriver.ExMaxNumberOfDeliveryChannelsExceeded,
			cfgdriver.ExNoAvailableConfigurationRecorder,
			cfgdriver.ExNoAvailableDeliveryChannel,
			cfgdriver.ExNoSuchBucket,
			cfgdriver.ExNoSuchConfigRule,
			cfgdriver.ExNoSuchConfigurationAggregator,
			cfgdriver.ExNoSuchConfigurationRecorder,
			cfgdriver.ExNoSuchConformancePack,
			cfgdriver.ExNoSuchDeliveryChannel,
			cfgdriver.ExNoSuchOrganizationConfigRule,
			cfgdriver.ExNoSuchOrganizationConformancePack,
			cfgdriver.ExNoSuchRemediationConfiguration,
			cfgdriver.ExNoSuchRetentionConfiguration,
			cfgdriver.ExResourceInUse,
			cfgdriver.ExResourceNotDiscovered,
			cfgdriver.ExResourceNotFound,
			cfgdriver.ExTooManyTags,
			cfgdriver.ExValidation,
		},
	})})
}

// writeErr maps a driver error to the closest Config JSON error type. Errors
// tagged with a specific Config exception (via driver.APIError) take precedence
// via errors.As so distinct exceptions surface as themselves rather than a
// generic code map.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *cfgdriver.APIError
	if errors.As(err, &apiErr) {
		err = wire.WithReason(err, apiErr.Exception)
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
