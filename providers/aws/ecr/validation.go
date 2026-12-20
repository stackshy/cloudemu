package ecr

import (
	"regexp"

	"github.com/stackshy/cloudemu/v2/errors"
)

// Repository name limits from the CreateRepository API reference.
const (
	minRepoNameLen = 2
	maxRepoNameLen = 256

	minPTCPrefixLen      = 2
	maxPTCPrefixLen      = 30
	maxCustomRoleARNLen  = 2048
	ptcPrefixField       = "ecrRepositoryPrefix"
	ptcUpstreamPrefixFld = "upstreamRepositoryPrefix"
	ptcCustomRoleARNFld  = "customRoleArn"
)

// repoNamePattern is the repository name pattern from the ECR API reference.
var repoNamePattern = regexp.MustCompile(
	`^[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*(/[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*)*$`)

// ptcPrefixPattern is the pull-through cache repository prefix pattern from the
// CreatePullThroughCacheRule API reference, including the ROOT sentinel.
var ptcPrefixPattern = regexp.MustCompile(
	`^([a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*(/[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*)*/?|ROOT)$`)

// validateRepositoryName checks a new repository name's length and pattern.
func validateRepositoryName(name string) error {
	if name == "" {
		return errors.New(errors.InvalidArgument, "repository name is required")
	}

	if len(name) < minRepoNameLen || len(name) > maxRepoNameLen || !repoNamePattern.MatchString(name) {
		return errors.Newf(errors.InvalidArgument,
			"Invalid parameter at 'repositoryName' failed to satisfy constraint: "+
				"'must satisfy regular expression '%s' and be %d to %d characters long'",
			repoNamePattern.String(), minRepoNameLen, maxRepoNameLen)
	}

	return nil
}

// validatePullThroughPrefix checks a PTC repository prefix. required=true
// rejects an empty value; an omitted optional prefix is accepted.
func validatePullThroughPrefix(field, value string, required bool) error {
	if value == "" {
		if required {
			return errors.Newf(errors.InvalidArgument, "%s is required", field)
		}

		return nil
	}

	if len(value) < minPTCPrefixLen || len(value) > maxPTCPrefixLen || !ptcPrefixPattern.MatchString(value) {
		return errors.Newf(errors.InvalidArgument,
			"Invalid parameter at '%s' failed to satisfy constraint: "+
				"'must satisfy regular expression '%s' and be %d to %d characters long'",
			field, ptcPrefixPattern.String(), minPTCPrefixLen, maxPTCPrefixLen)
	}

	return nil
}

// validateCustomRoleARN checks the optional customRoleArn length constraint.
func validateCustomRoleARN(arn string) error {
	if len(arn) > maxCustomRoleARNLen {
		return errors.Newf(errors.InvalidArgument,
			"Invalid parameter at '%s' failed to satisfy constraint: 'must be at most %d characters long'",
			ptcCustomRoleARNFld, maxCustomRoleARNLen)
	}

	return nil
}
