package iam

import (
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/gcp/iam/catalog"
)

// ValidateTokenScopes checks the space-separated scopes of an access token
// request. At least one is required and every one must exist. The message is
// the one Google's token endpoint sends.
// https://developers.google.com/identity/protocols/oauth2/service-account#error-codes
func (*Mock) ValidateTokenScopes(scopes string) error {
	requested := strings.Fields(scopes)

	valid := len(requested) > 0
	for _, s := range requested {
		valid = valid && catalog.ValidScope(s)
	}

	if !valid {
		return cerrors.New(cerrors.InvalidArgument, "Invalid OAuth scope or ID token audience provided.")
	}

	return nil
}
