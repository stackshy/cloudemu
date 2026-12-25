package providererrors

import (
	"fmt"
	nethttp "net/http"
)

type OpError struct {
	Status int    // want
	Code   string // want
}

func (e *OpError) Error() string { return e.Code }

// queueErr carries the wire name and the status as a number.
type queueErr struct {
	exception  string // want
	StatusCode int    // want
	Message    string
	Retries    int
}

func (e queueErr) Error() string { return e.Message }

// InvokeResult is a product response, not an error.
type InvokeResult struct {
	Status int
	Code   string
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

	if !found {
		return nil, &queueErr{exception: "AWS.SimpleQueueService.QueueDeletedRecently", StatusCode: 400} // want
	}

	if !found {
		return nil, newStatusErr(503, "slow down") // want
	}

	if !found {
		return nil, &queueErr{Message: "try again", Retries: 3}
	}

	return &InvokeResult{Status: nethttp.StatusOK, Code: "200"}, nil
}
