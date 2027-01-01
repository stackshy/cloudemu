package redshift

import (
	"errors"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const codeInvalidParameterCombination = "InvalidParameterCombination"

// errorTable holds the Redshift error codes of err. The fault of a missing,
// taken or busy resource names its type, which only the message carries.
func errorTable(err error) wire.Table[awsquery.Entry] {
	table := awsquery.QueryErrors().With(wire.Table[awsquery.Entry]{Codes: map[cerrors.Code]awsquery.Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Code: notFoundCode(err)},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Code: alreadyExistsCode(err)},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Code: invalidArgumentCode(err)},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Code: invalidStateCode(err)},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Code: "TagLimitExceededFault"},
	}})

	// A provider error can name its exact fault code.
	if code := cerrors.ReasonOf(err); code != "" {
		table = table.With(wire.Table[awsquery.Entry]{Reasons: awsquery.Reasons(map[int][]string{faultStatus(code): {code}})})
	}

	return table
}

// faultStatus is the HTTP status the API reference gives for an error code.
func faultStatus(code string) int {
	switch code {
	case "ClusterSecurityGroupNotFound", "AuthorizationNotFound", "ReservedNodeNotFound", "ReservedNodeOfferingNotFound":
		return http.StatusNotFound
	default:
		return http.StatusBadRequest
	}
}

// writeErr writes err as Redshift answers it.
func writeErr(w http.ResponseWriter, err error) {
	if errors.Is(err, rdbdriver.ErrInvalidParameterCombination) {
		err = cerrors.NewReason(cerrors.InvalidArgument, codeInvalidParameterCombination, cerrors.Message(err))
	}

	awsquery.WriteQueryCErr(w, Namespace, errorTable(err), err)
}

// writeEventSubErr writes err with the fault codes of the event subscription
// operations.
func writeEventSubErr(w http.ResponseWriter, err error) {
	awsquery.WriteQueryCErr(w, Namespace, eventSubErrorTable(err), err)
}

// eventSubErrorTable holds the codes the event subscription operations answer
// differently from errorTable.
func eventSubErrorTable(err error) wire.Table[awsquery.Entry] {
	return errorTable(err).With(wire.Table[awsquery.Entry]{Codes: map[cerrors.Code]awsquery.Entry{
		cerrors.NotFound:        {Status: http.StatusNotFound, Code: eventSubNotFoundCode(cerrors.Message(err))},
		cerrors.AlreadyExists:   {Status: http.StatusBadRequest, Code: "SubscriptionAlreadyExist"},
		cerrors.InvalidArgument: {Status: http.StatusBadRequest, Code: eventSubInvalidArgumentCode(err)},
	}})
}

func eventSubInvalidArgumentCode(err error) string {
	if strings.Contains(cerrors.Message(err), "SNS topic ARN") {
		return "SNSInvalidTopic"
	}

	return invalidArgumentCode(err)
}
