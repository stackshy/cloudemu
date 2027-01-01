package iam

import (
	"regexp"

	"github.com/stackshy/cloudemu/v2/errors"
)

// The longest names AWS accepts.
const (
	maxUserNameLen  = 64
	maxRoleNameLen  = 64
	maxGroupNameLen = 128
)

// namePattern holds the characters AWS allows in user, group and role names.
var namePattern = regexp.MustCompile(`^[\w+=,.@-]+$`)

// checkName refuses a name with a character AWS does not allow, or with more
// than maxLen characters. field is the request field the message names.
func checkName(field, name string, maxLen int) error {
	if !namePattern.MatchString(name) {
		return errors.NewReasonf(errors.InvalidArgument, "ValidationError",
			"The specified value for %s is invalid. It must contain only alphanumeric characters "+
				"and/or the following: +=,.@_-", field)
	}

	// The pattern allows only ASCII, so bytes are characters here.
	if len(name) > maxLen {
		return errors.NewReasonf(errors.InvalidArgument, "ValidationError",
			"1 validation error detected: Value at '%s' failed to satisfy constraint: "+
				"Member must have length less than or equal to %d", field, maxLen)
	}

	return nil
}
