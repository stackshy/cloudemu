package errormapper

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

var statusOf = map[cerrors.Code]int{ // want
	cerrors.NotFound: http.StatusNotFound,
}

var nameOf = map[any]string{ // want
	cerrors.AlreadyExists: "Conflict",
}

func status(err error) int {
	switch cerrors.GetCode(err) { // want
	case cerrors.NotFound:
		return http.StatusNotFound
	default:
		return http.StatusInternalServerError
	}
}

func chain(err error) int {
	if cerrors.Is(err, cerrors.NotFound) { // want
		return http.StatusNotFound
	} else if cerrors.Is(err, cerrors.AlreadyExists) {
		return http.StatusConflict
	} else if cerrors.Is(err, cerrors.InvalidArgument) {
		return http.StatusBadRequest
	}

	return http.StatusOK
}

func tagless(err error) int {
	switch { // want
	case cerrors.IsNotFound(err):
		return http.StatusNotFound
	case cerrors.IsThrottled(err), err == nil:
		return http.StatusTooManyRequests
	}

	return http.StatusOK
}

func helperChain(err error) string {
	if cerrors.IsNotFound(err) { // want
		return "NotFound"
	} else if cerrors.IsAlreadyExists(err) {
		return "Conflict"
	}

	return ""
}

// One check for one code is a branch, not a mapper.
func single(err error) bool {
	if cerrors.Is(err, cerrors.NotFound) {
		return true
	}

	switch {
	case cerrors.Is(err, cerrors.AlreadyExists):
		return false
	case err == nil:
		return true
	}

	return false
}
