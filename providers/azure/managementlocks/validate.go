package managementlocks

import (
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/managementlocks/driver"
)

const (
	// levelNotSpecified is in the API enum too, but it is the absence of a
	// level and is refused on create like a missing one.
	levelNotSpecified = "NotSpecified"

	maxNameLen  = 260
	maxNotesLen = 512

	// invalidNameChars are the characters ARM refuses in a lock name.
	invalidNameChars = `<>%&:\?/`
)

// CanonicalLevel validates a requested lock level and returns it in the
// enum's casing. A missing level, NotSpecified and anything outside the enum
// are InvalidArgument.
func CanonicalLevel(level string) (string, error) {
	switch {
	case strings.EqualFold(level, driver.LevelCanNotDelete):
		return driver.LevelCanNotDelete, nil
	case strings.EqualFold(level, driver.LevelReadOnly):
		return driver.LevelReadOnly, nil
	case level == "" || strings.EqualFold(level, levelNotSpecified):
		return "", cerrors.New(cerrors.InvalidArgument,
			"The lock level must be specified. Supported lock levels are 'CanNotDelete' and 'ReadOnly'.")
	default:
		return "", cerrors.Newf(cerrors.InvalidArgument,
			"The lock level '%s' is not valid. Supported lock levels are 'CanNotDelete' and 'ReadOnly'.", level)
	}
}

// ValidateLock checks a lock's name and notes against the ARM limits: a name
// of at most 260 characters without <, >, %, &, :, \, ? or /, and notes of at
// most 512 characters.
func ValidateLock(name, notes string) error {
	if name == "" || len(name) > maxNameLen || strings.ContainsAny(name, invalidNameChars) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"The lock name '%s' is invalid. It must be 1 to %d characters and cannot contain %s.", name, maxNameLen, invalidNameChars)
	}

	if len(notes) > maxNotesLen {
		return cerrors.Newf(cerrors.InvalidArgument, "The lock notes cannot be longer than %d characters.", maxNotesLen)
	}

	return nil
}
