package awsjson

import (
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// ByType returns errs where a reason that is the exception name of one of its
// codes answers with that code's entry. An entry of errs.Reasons wins. One
// exception must have one status in errs.
func ByType(errs wire.Table[Entry]) wire.Table[Entry] {
	reasons := make(map[string]Entry, len(errs.Codes))
	for _, e := range errs.Codes {
		reasons[e.Type] = e
	}

	return wire.Table[Entry]{Reasons: reasons}.With(errs)
}

// Reasons of a request a restJson1 service refuses before it looks at the
// resource. Services answer them with exceptions of their own.
const (
	ReasonMethodNotAllowed = "MethodNotAllowed"
	ReasonUnknownPath      = "UnknownPath"
	ReasonTooLarge         = "RequestTooLarge"
	// ReasonNotSupported is an operation the backend does not have.
	ReasonNotSupported = "NotSupported"
)

// Named returns e with the exception name errType, for a service that names the
// exception of a shared status itself.
func (e Entry) Named(errType string) Entry {
	e.Type = errType

	return e
}

// Unauthorized is the entry of the services that answer missing credentials with
// their own 401 exception.
func Unauthorized() Entry {
	return Entry{Status: http.StatusUnauthorized, Type: "UnauthorizedException"}
}

// WriteRESTError writes the restJson1 answer e: the exception name goes in
// the X-Amzn-Errortype header, where the SDKs look first. body holds the
// members the service documents; nil sends the message alone.
func WriteRESTError(w http.ResponseWriter, e Entry, msg string, body any) {
	wire.NoteError(w, e.Type, msg)

	if body == nil {
		body = map[string]string{"message": msg}
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Amzn-Errortype", e.Type)
	w.WriteHeader(e.Status)

	_ = json.NewEncoder(w).Encode(body)
}

// WriteRESTMessage writes the answer errs holds for err as {"Message": ...}, the
// body of an endpoint that AWS puts in front of a data plane.
func WriteRESTMessage(w http.ResponseWriter, errs wire.Table[Entry], err error) {
	msg := cerrors.Message(err)
	WriteRESTError(w, errs.Resolve(err), msg, map[string]string{"Message": msg})
}

// WriteRESTCErr writes the answer errs holds for err with the message alone.
func WriteRESTCErr(w http.ResponseWriter, errs wire.Table[Entry], err error) {
	WriteRESTError(w, errs.Resolve(err), cerrors.Message(err), nil)
}
