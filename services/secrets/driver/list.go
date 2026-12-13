package driver

import "errors"

// ErrInvalidListInput marks a ListSecrets request whose filter key, SortBy,
// SortOrder or MaxResults violates the API model. AWS Secrets Manager answers
// it as ValidationException. The wrapped message is the modeled constraint text.
var ErrInvalidListInput = errors.New("invalid ListSecrets input")

// ErrInvalidNextToken marks a ListSecrets NextToken that does not decode to a
// position in the result set. AWS Secrets Manager answers it as
// InvalidNextTokenException.
var ErrInvalidNextToken = errors.New("the NextToken value is invalid")

// ListSecretFilter is one ListSecrets filter: a key (description, name,
// tag-key, tag-value, primary-region, owning-service or all) and the values to
// match. Filters are ANDed, values within a filter are ORed, and a value
// prefixed with "!" negates.
type ListSecretFilter struct {
	Key    string
	Values []string
}

// ListSecretsOptions is the AWS ListSecrets request surface.
type ListSecretsOptions struct {
	// IncludePlannedDeletion also lists secrets scheduled for deletion.
	IncludePlannedDeletion bool
	Filters                []ListSecretFilter
	// SortBy is created-date, last-accessed-date, last-changed-date or name.
	// SortOrder is asc or desc. With neither set the result is ordered by name.
	SortBy    string
	SortOrder string
	// MaxResults is the page size (1-100). Nil returns everything after NextToken.
	MaxResults *int32
	NextToken  string
}

// ListSecretsResult is one ListSecrets page and the token for the next one
// ("" on the last page).
type ListSecretsResult struct {
	Secrets   []SecretInfo
	NextToken string
}
