package redshift

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

func errClusterNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "Redshift cluster %q not found", id)
}

func errClusterSnapshotNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "Redshift cluster snapshot %q not found", id)
}

const codeInvalidParameterCombination = "InvalidParameterCombination"

// errorTable holds the Redshift error codes of err. The fault of a missing,
// taken or busy resource names its type, which only the message carries.
func errorTable(err error) wire.Table[awsquery.Entry] {
	return awsquery.QueryErrors().With(wire.Table[awsquery.Entry]{Codes: map[cerrors.Code]awsquery.Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Code: notFoundCode(err)},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Code: alreadyExistsCode(err)},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Code: invalidArgumentCode(err)},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Code: invalidStateCode(err)},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Code: "TagLimitExceededFault"},
	}, Reasons: awsquery.Reasons(map[int][]string{http.StatusBadRequest: {codeInvalidParameterCombination}})})
}

// writeErr writes err as Redshift answers it.
func writeErr(w http.ResponseWriter, err error) {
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
