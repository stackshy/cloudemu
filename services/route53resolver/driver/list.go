package driver

import cerrors "github.com/stackshy/cloudemu/v2/errors"

// ExceptionInvalidNextToken is the exception a List call reports when the
// NextToken it was given is not one the service issued.
const ExceptionInvalidNextToken = "InvalidNextTokenException"

// Filter is one Name/Values filter of a List request. Values are ORed, and
// separate filters are ANDed.
type Filter struct {
	Name   string
	Values []string
}

// ListOptions carries the filtering and paging inputs of a List request. A nil
// MaxResults means the request did not set it.
type ListOptions struct {
	Filters    []Filter
	MaxResults *int32
	NextToken  string
}

// ErrInvalidNextToken is returned for a NextToken the service did not issue.
func ErrInvalidNextToken() error {
	return NewTypedError(ExceptionInvalidNextToken, cerrors.InvalidArgument,
		"The value that you specified for NextToken in a List request isn't valid.")
}
