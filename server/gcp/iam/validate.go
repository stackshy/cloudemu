package iam

import (
	"net/http"
	"regexp"
	"slices"
	"strconv"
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
)

var roleIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_.]{3,64}$`)

// checkParent asks the provider whether parent can hold the resource a request
// creates. It writes the error and returns false when it cannot.
func (h *Handler) checkParent(w http.ResponseWriter, parent string) bool {
	s, ok := h.store(w)
	if !ok {
		return false
	}

	if err := s.CheckParent(parent); err != nil {
		writeCErr(w, err)
		return false
	}

	return true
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
	stages := []string{"", stageAlpha, stageBeta, stageGA, stageDeprecated, stageDisabled, stageEAP}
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
