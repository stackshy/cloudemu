package iam

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Field limits of the IAM v1 ServiceAccount and Role resources.
// https://cloud.google.com/iam/docs/reference/rest/v1/projects.serviceAccounts
// https://cloud.google.com/iam/quotas
const (
	maxDisplayNameBytes = 100
	maxDescriptionBytes = 256
	maxRoleTitleBytes   = 100
	maxRoleDescBytes    = 300
	maxRolePermissions  = 3000
	maxRoleBytes        = 64 << 10

	// maxProjectIDLen is the length limit of a project ID, without its domain.
	maxProjectIDLen = 30
)

var (
	roleIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_.]{3,64}$`)

	// projectIDPattern is a project ID (lowercase letters, digits and hyphens,
	// starting with a letter and not ending with a hyphen).
	projectIDPattern = regexp.MustCompile(`^[a-z]([a-z0-9-]*[a-z0-9])?$`)
	// domainPattern is the domain of a domain-scoped project
	// ("example.com:my-project").
	domainPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	// numericIDPattern is a project number or an organization ID.
	numericIDPattern = regexp.MustCompile(`^[0-9]+$`)
)

// validateParent returns the 400 message for a create call whose parent is not
// a complete project or organization ID, or "". scope is a project or an
// orgScope. Project IDs shorter than Google's 6 characters are accepted, because
// an emulator project is often named like "demo".
// https://cloud.google.com/resource-manager/docs/creating-managing-projects
func validateParent(scope string) string {
	if org, ok := strings.CutPrefix(scope, orgScopePrefix); ok {
		if numericIDPattern.MatchString(org) {
			return ""
		}

		return "Invalid organization ID '" + org + "' in parent '" + roleParent(scope) + "': it must be numeric."
	}

	id := scope

	if domain, rest, scoped := strings.Cut(scope, domainSep); scoped {
		if !domainPattern.MatchString(domain) {
			return invalidProjectMessage(scope)
		}

		id = rest
	} else if numericIDPattern.MatchString(scope) {
		return ""
	}

	if len(id) > maxProjectIDLen || !projectIDPattern.MatchString(id) {
		return invalidProjectMessage(scope)
	}

	return ""
}

func invalidProjectMessage(project string) string {
	return "Invalid project ID '" + project + "' in parent '" + roleParent(project) + "': it must be at most " +
		strconv.Itoa(maxProjectIDLen) + " lowercase letters, digits and hyphens, start with a letter and not end with a hyphen."
}

// validateRoleID returns the 400 message for a bad roleId, or "".
func validateRoleID(id string) string {
	if roleIDPattern.MatchString(id) {
		return ""
	}

	return "Invalid role_id '" + id + "': it must be 3 to 64 characters of letters, digits, underscores and periods."
}

// validateAccountText returns the 400 message for an over-long displayName or
// description, or "".
func validateAccountText(displayName, description string) string {
	if len(displayName) > maxDisplayNameBytes {
		return "displayName must be at most " + strconv.Itoa(maxDisplayNameBytes) + " UTF-8 bytes."
	}

	if len(description) > maxDescriptionBytes {
		return "description must be at most " + strconv.Itoa(maxDescriptionBytes) + " UTF-8 bytes."
	}

	return ""
}

// validateRoleProps returns the 400 message for a custom role definition that
// breaks a stage or size rule, or "".
func validateRoleProps(props *roleProps) string {
	stages := []string{"", "ALPHA", "BETA", "GA", "DEPRECATED", stageDisabled, "EAP"}
	if !slices.Contains(stages, props.Stage) {
		return "Invalid value for stage: " + props.Stage
	}

	if len(props.IncludedPermissions) > maxRolePermissions {
		return "A custom role can contain at most " + strconv.Itoa(maxRolePermissions) + " permissions."
	}

	if len(props.Title) > maxRoleTitleBytes {
		return "The role title must be at most " + strconv.Itoa(maxRoleTitleBytes) + " bytes."
	}

	if len(props.Description) > maxRoleDescBytes {
		return "The role description must be at most " + strconv.Itoa(maxRoleDescBytes) + " bytes."
	}

	size := len(props.Title) + len(props.Description)
	for _, p := range props.IncludedPermissions {
		size += len(p)
	}

	if size > maxRoleBytes {
		return "The title, description and permission names of a role must be at most 64 KB together."
	}

	return ""
}
