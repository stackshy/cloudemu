package elbv2

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// errorTable holds the ELBv2 error codes of err. The code of a missing, taken or
// busy resource names its type, which only the message carries.
func errorTable(err error) wire.Table[awsquery.Entry] {
	return awsquery.QueryErrors().With(wire.Table[awsquery.Entry]{
		Codes: map[cerrors.Code]awsquery.Entry{
			cerrors.NotFound:           {Status: http.StatusBadRequest, Code: notFoundCode(err)},
			cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Code: duplicateNameCode(err)},
			cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Code: failedPreconditionCode(err)},
			cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Code: "TooManyCertificates"},
		},
		Reasons: reasonEntries(),
	})
}

// reasonEntries holds the codes that depend only on the reason.
func reasonEntries() map[string]awsquery.Entry {
	out := map[string]awsquery.Entry{}

	for _, reason := range []string{
		lbdriver.ELBReasonInvalidTarget,
		lbdriver.ELBReasonTooManyTargets,
		lbdriver.ELBReasonSSLPolicyNotFound,
		lbdriver.ELBReasonTrustStoreNotFound,
		lbdriver.ELBReasonTrustStoreInUse,
		lbdriver.ELBReasonTrustStoreNotReady,
		lbdriver.ELBReasonDuplicateTrustStoreName,
		lbdriver.ELBReasonTooManyTrustStores,
		lbdriver.ELBReasonCaBundleNotFound,
		lbdriver.ELBReasonInvalidCaBundle,
		lbdriver.ELBReasonInvalidRevocationContent,
		lbdriver.ELBReasonRevocationContentNotFound,
		lbdriver.ELBReasonRevocationIDNotFound,
		lbdriver.ELBReasonTooManyRevocationEntries,
		lbdriver.ELBReasonAssociationNotFound,
		lbdriver.ELBReasonDeleteAssociationSameAccount,
		lbdriver.ELBReasonResourceNotFound,
		lbdriver.ELBReasonCapacityUnitsLimitExceeded,
		lbdriver.ELBReasonCapacityReservationPending,
		lbdriver.ELBReasonCapacityDecreaseLimitExceeded,
		lbdriver.ELBReasonInvalidConfigurationRequest,
		lbdriver.ELBReasonLoadBalancerNotFound,
	} {
		out[reason] = awsquery.Entry{Status: http.StatusBadRequest, Code: reason}
	}

	return out
}

// writeErr writes err as ELBv2 answers it.
func writeErr(w http.ResponseWriter, err error) {
	awsquery.WriteQueryCErr(w, Namespace, errorTable(err), err)
}
