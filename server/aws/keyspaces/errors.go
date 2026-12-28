package keyspaces

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awscbor"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

const codeSerialization = "SerializationException"

// typeInternalServer answers more than one error.
const typeInternalServer = "InternalServerException"

// errorTable holds the Keyspaces exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.Internal:          {Status: http.StatusInternalServerError, Type: typeInternalServer},
		cerrors.ResourceExhausted: {Status: http.StatusBadRequest, Type: "ServiceQuotaExceededException"},
		cerrors.Aborted:           {Status: http.StatusBadRequest, Type: "ConflictException"},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			"SerializationException",
		},
	})})
}

// writeErr maps a canonical error to a Keyspaces exception.
func writeErr(w http.ResponseWriter, err error) {
	awsjson.WriteCErr(w, errorTable(), err)
}

// writeCBORErr writes an error of the CBOR conversion. An error of the operation
// itself keeps the answer of the JSON handler.
func writeCBORErr(w http.ResponseWriter, err error) {
	awscbor.WriteCErr(w, awscbor.Errors().With(wire.Table[awscbor.Entry]{
		Reasons: awscbor.Reasons(map[int][]string{http.StatusBadRequest: {codeSerialization}}),
	}), err)
}
