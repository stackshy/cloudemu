package servicenetworking

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

var errTrailingData = errors.New("unexpected data after the JSON object")

// connectionBody is a Connection as a client sends it. The proto3 JSON mapping
// accepts a field under its original proto name too. Service and Peering are
// output only: they are decoded so that a client may send them, and not used.
type connectionBody struct {
	Network                    string   `json:"network"`
	ReservedPeeringRanges      []string `json:"reservedPeeringRanges"`
	ReservedPeeringRangesProto []string `json:"reserved_peering_ranges"`
	Service                    string   `json:"service"`
	Peering                    string   `json:"peering"`
}

func (b *connectionBody) ranges() []string {
	if b.ReservedPeeringRanges != nil {
		return b.ReservedPeeringRanges
	}

	return b.ReservedPeeringRangesProto
}

// deleteConnectionBody is a DeleteConnectionRequest as a client sends it.
type deleteConnectionBody struct {
	ConsumerNetwork      string `json:"consumerNetwork"`
	ConsumerNetworkProto string `json:"consumer_network"`
}

func (b *deleteConnectionBody) network() string {
	if b.ConsumerNetwork != "" {
		return b.ConsumerNetwork
	}

	return b.ConsumerNetworkProto
}

// decodeBody reads the request body into v like Google's JSON parser: one JSON
// object with known fields of the right type. An empty body is an empty
// message. It answers 400 and returns false for anything else.
func decodeBody[T any](w http.ResponseWriter, r *http.Request, v *T) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, gcprest.MaxBodyBytes))
	dec.DisallowUnknownFields()

	// A JSON null leaves msg nil, unlike an object.
	msg := v

	err := dec.Decode(&msg)
	if errors.Is(err, io.EOF) {
		return true
	}

	if err == nil {
		err = trailingData(dec)
	}

	if err == nil && msg != nil {
		return true
	}

	gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, decodeMessage(err)))

	return false
}

// trailingData returns an error when dec has more input after the value it
// decoded.
func trailingData(dec *json.Decoder) error {
	_, err := dec.Token()
	if errors.Is(err, io.EOF) {
		return nil
	}

	if err == nil {
		err = errTrailingData
	}

	return err
}

// decodeMessage words a decode failure like Google does. A nil err stands for
// a JSON null.
func decodeMessage(err error) string {
	const prefix = "Invalid JSON payload received. "

	var (
		tooLarge  *http.MaxBytesError
		wrongType *json.UnmarshalTypeError
	)

	switch {
	case errors.As(err, &tooLarge):
		return fmt.Sprintf("Request payload size exceeds the limit: %d bytes.", tooLarge.Limit)
	case err == nil, errors.As(err, &wrongType) && wrongType.Field == "":
		return prefix + "Root element must be a message."
	case wrongType != nil:
		return prefix + fmt.Sprintf("Invalid value at '%s': unexpected %s.", wrongType.Field, wrongType.Value)
	}

	if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		return prefix + "Unknown name " + name + ": Cannot find field."
	}

	return prefix + err.Error()
}
