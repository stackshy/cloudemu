package elbv2

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// Codes of the requests a handler refuses itself.
const (
	codeDuplicateTagKeys    = "DuplicateTagKeys"
	codeUnsupportedProtocol = "UnsupportedProtocol"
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
	return map[string]awsquery.Entry{
		codeDuplicateTagKeys:                            {Status: http.StatusBadRequest, Code: codeDuplicateTagKeys},
		codeUnsupportedProtocol:                         {Status: http.StatusBadRequest, Code: codeUnsupportedProtocol},
		lbdriver.ELBReasonInvalidTarget:                 {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonInvalidTarget},
		lbdriver.ELBReasonTooManyTargets:                {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonTooManyTargets},
		lbdriver.ELBReasonSSLPolicyNotFound:             {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonSSLPolicyNotFound},
		lbdriver.ELBReasonTrustStoreNotFound:            {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonTrustStoreNotFound},
		lbdriver.ELBReasonTrustStoreInUse:               {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonTrustStoreInUse},
		lbdriver.ELBReasonTrustStoreNotReady:            {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonTrustStoreNotReady},
		lbdriver.ELBReasonDuplicateTrustStoreName:       {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonDuplicateTrustStoreName},
		lbdriver.ELBReasonTooManyTrustStores:            {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonTooManyTrustStores},
		lbdriver.ELBReasonCaBundleNotFound:              {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonCaBundleNotFound},
		lbdriver.ELBReasonInvalidCaBundle:               {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonInvalidCaBundle},
		lbdriver.ELBReasonInvalidRevocationContent:      {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonInvalidRevocationContent},
		lbdriver.ELBReasonRevocationContentNotFound:     {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonRevocationContentNotFound},
		lbdriver.ELBReasonRevocationIDNotFound:          {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonRevocationIDNotFound},
		lbdriver.ELBReasonTooManyRevocationEntries:      {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonTooManyRevocationEntries},
		lbdriver.ELBReasonAssociationNotFound:           {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonAssociationNotFound},
		lbdriver.ELBReasonDeleteAssociationSameAccount:  {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonDeleteAssociationSameAccount},
		lbdriver.ELBReasonResourceNotFound:              {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonResourceNotFound},
		lbdriver.ELBReasonCapacityUnitsLimitExceeded:    {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonCapacityUnitsLimitExceeded},
		lbdriver.ELBReasonCapacityReservationPending:    {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonCapacityReservationPending},
		lbdriver.ELBReasonCapacityDecreaseLimitExceeded: {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonCapacityDecreaseLimitExceeded},
		lbdriver.ELBReasonInvalidConfigurationRequest:   {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonInvalidConfigurationRequest},
		lbdriver.ELBReasonDuplicateListener:             {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonDuplicateListener},
		lbdriver.ELBReasonLoadBalancerNotFound:          {Status: http.StatusBadRequest, Code: lbdriver.ELBReasonLoadBalancerNotFound},
	}
}

// writeErr writes err as ELBv2 answers it.
func writeErr(w http.ResponseWriter, err error) {
	awsquery.WriteQueryCErr(w, Namespace, errorTable(err), err)
}
