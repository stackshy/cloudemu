package errormapper

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func separateIfs(err error) int { // want
	if cerrors.IsNotFound(err) {
		return http.StatusNotFound
	}

	if cerrors.Is(err, cerrors.AlreadyExists) {
		return http.StatusConflict
	}

	return http.StatusInternalServerError
}

// Checks of two errors, or without a status, are branches.
func branches(first, second error) int {
	if cerrors.IsNotFound(first) {
		return http.StatusNoContent
	}

	if cerrors.IsAlreadyExists(second) {
		return http.StatusOK
	}

	if cerrors.IsThrottled(first) {
		return 0
	}

	return http.StatusAccepted
}
