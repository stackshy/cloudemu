package blobstorage

import (
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// The limits of a blob's tag set:
// https://learn.microsoft.com/en-us/rest/api/storageservices/set-blob-tags
const (
	maxBlobTags        = 10
	maxTagKeyLength    = 128
	maxTagValueLength  = 256
	allowedTagSymbols  = " +-./:=_"
	invalidTagsMessage = "The tags specified are invalid: "
)

// validateBlobTags checks a blob's tag set and reports a violation. An empty
// set is valid: it clears the tags.
func validateBlobTags(tags map[string]string) error {
	if len(tags) > maxBlobTags {
		return cerrors.Newf(cerrors.InvalidArgument, invalidTagsMessage+"a blob has at most %d tags, got %d.", maxBlobTags, len(tags))
	}

	for k, v := range tags {
		if !validTagText(k) || !validTagText(v) {
			return cerrors.Newf(cerrors.InvalidArgument,
				invalidTagsMessage+"tag %q=%q has a character other than letters, digits and %q.", k, v, allowedTagSymbols)
		}

		if k == "" || len(k) > maxTagKeyLength {
			return cerrors.Newf(cerrors.InvalidArgument, invalidTagsMessage+"key %q must have 1 to %d characters.", k, maxTagKeyLength)
		}

		if len(v) > maxTagValueLength {
			return cerrors.Newf(cerrors.InvalidArgument, invalidTagsMessage+"the value of %q has more than %d characters.", k, maxTagValueLength)
		}
	}

	return nil
}

// validTagText reports whether every character of s is allowed in a tag key or
// value. The allowed ones are all ASCII, so len is the length of valid text.
func validTagText(s string) bool {
	for _, c := range s {
		letter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		digit := c >= '0' && c <= '9'

		if !letter && !digit && !strings.ContainsRune(allowedTagSymbols, c) {
			return false
		}
	}

	return true
}
