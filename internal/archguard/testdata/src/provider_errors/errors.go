package providererrors

import (
	"fmt"
	nethttp "net/http"
)

type OpError struct {
	Status int // want
	Code   string
}

func (e *OpError) Error() string { return e.Code }

// InvokeResult is a product response, not an error.
type InvokeResult struct {
	Status int
	Body   []byte
}

func newStatusErr(status int, msg string) error { return fmt.Errorf("%d: %s", status, msg) }

func lookup(found bool) (*InvokeResult, error) {
	if !found {
		return nil, &OpError{Status: nethttp.StatusNotFound, Code: "BlobNotFound"} // want
	}

	if !found {
		return nil, newStatusErr(nethttp.StatusConflict, "lease held") // want
	}

	return &InvokeResult{Status: nethttp.StatusOK}, nil
}
