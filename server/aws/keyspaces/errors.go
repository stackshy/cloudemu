package keyspaces

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awscbor"
)

const codeSerialization = "SerializationException"

// writeCBORErr writes an error of the CBOR conversion. An error of the operation
// itself keeps the answer of the JSON handler.
func writeCBORErr(w http.ResponseWriter, err error) {
	awscbor.WriteCErr(w, awscbor.Errors().With(wire.Table[awscbor.Entry]{
		Reasons: awscbor.Reasons(map[int][]string{http.StatusBadRequest: {codeSerialization}}),
	}), err)
}
