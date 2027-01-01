package resourceiam

import (
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// CheckMembers rejects binding members that are not in one of the principal
// forms of https://cloud.google.com/iam/docs/reference/rest/v1/Policy.
func CheckMembers(members []string) error {
	for _, m := range members {
		if !validMember(m) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"invalid member %q: use allUsers, allAuthenticatedUsers or a prefixed principal such as user:, "+
					"serviceAccount:, group:, domain: or principal://", m)
		}
	}

	return nil
}

func validMember(m string) bool {
	if m == "allUsers" || m == "allAuthenticatedUsers" {
		return true
	}

	kind, value, ok := strings.Cut(strings.TrimPrefix(m, "deleted:"), ":")
	if !ok || value == "" {
		return false
	}

	switch kind {
	case "user", "serviceAccount", "group", "domain", "projectOwner", "projectEditor", "projectViewer":
		return true
	case "principal", "principalSet":
		return strings.HasPrefix(value, "//")
	default:
		return false
	}
}
