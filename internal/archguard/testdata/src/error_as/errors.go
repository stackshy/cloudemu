// archguard:path server/aws/thing
package thing

import (
	stderrors "errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/thing/driver"
)

func allowed(err error) bool {
	var (
		own    *wireError
		std    *http.MaxBytesError
		shared *cerrors.Error
	)

	if stderrors.As(err, &own) || stderrors.As(err, &std) || stderrors.As(err, &shared) {
		return true
	}

	_, ok := stderrors.AsType[*wireError](err)

	return ok
}

func flagged(err error) bool {
	var api *driver.APIError
	if stderrors.As(err, &api) { // want
		return true
	}

	var named coder
	if stderrors.As(err, &named) { // want
		return true
	}

	var inline interface{ WireCode() string }
	if stderrors.As(err, &inline) { // want
		return true
	}

	if stderrors.As(err, new(*wireError)) { // want
		return true
	}

	_, ok := stderrors.AsType[*driver.APIError](err) // want

	return ok
}
