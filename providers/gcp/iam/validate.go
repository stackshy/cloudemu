package iam

import (
	"regexp"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/gcp/iam/catalog"
)

const (
	projectParent = "projects/"
	orgParent     = "organizations/"

	// domainSep splits the domain from the ID of a domain-scoped project
	// ("example.com:my-project").
	domainSep = ":"

	// maxProjectIDLen is the length limit of a project ID, without its domain.
	maxProjectIDLen = 30

	// orgOnlyResMgrPrefix and folderResMgrPrefix are Resource Manager
	// permissions that cannot be included in project-level custom roles.
	orgOnlyResMgrPrefix = "resourcemanager.organizations."
	folderResMgrPrefix  = "resourcemanager.folders."

	permissionWildcard = "*"
)

var (
	// projectIDPattern is a project ID (lowercase letters, digits and hyphens,
	// starting with a letter and not ending with a hyphen).
	projectIDPattern = regexp.MustCompile(`^[a-z]([a-z0-9-]*[a-z0-9])?$`)
	// domainPattern is the domain of a domain-scoped project
	// ("example.com:my-project").
	domainPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	// numericIDPattern is a project number or an organization ID.
	numericIDPattern = regexp.MustCompile(`^\d+$`)
)

// CheckParent refuses a parent that is not a complete project or organization
// name. Project IDs shorter than Google's 6 characters are accepted, because an
// emulator project is often named like "demo".
// https://cloud.google.com/resource-manager/docs/creating-managing-projects
func (*Mock) CheckParent(parent string) error {
	if org, ok := strings.CutPrefix(parent, orgParent); ok {
		if numericIDPattern.MatchString(org) {
			return nil
		}

		return cerrors.Newf(cerrors.InvalidArgument, "Invalid organization ID '%s' in parent '%s': it must be numeric.", org, parent)
	}

	project := strings.TrimPrefix(parent, projectParent)
	if validProject(project) {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument, "Invalid project ID '%s' in parent '%s%s': it must be at most "+
		"%d lowercase letters, digits and hyphens, start with a letter and not end with a hyphen.",
		project, projectParent, project, maxProjectIDLen)
}

// validProject reports whether project is a project number or a project ID,
// with or without a domain.
func validProject(project string) bool {
	id := project

	if domain, rest, scoped := strings.Cut(project, domainSep); scoped {
		if !domainPattern.MatchString(domain) {
			return false
		}

		id = rest
	} else if numericIDPattern.MatchString(project) {
		return true
	}

	return len(id) <= maxProjectIDLen && projectIDPattern.MatchString(id)
}

// CheckRolePermissions refuses the first permission no custom role of parent may
// include. Project-level custom roles cannot include organization- or
// folder-level Resource Manager permissions.
func (*Mock) CheckRolePermissions(parent string, permissions []string) error {
	projectLevel := !strings.HasPrefix(parent, orgParent)

	for _, p := range permissions {
		orgOnly := strings.HasPrefix(p, orgOnlyResMgrPrefix) || strings.HasPrefix(p, folderResMgrPrefix)
		if catalog.Valid(p) && (!projectLevel || !orgOnly) {
			continue
		}

		if p == "" {
			p = `""`
		}

		return cerrors.Newf(cerrors.InvalidArgument, "Permission %s is not valid.", p)
	}

	return nil
}

// CheckTestedPermissions refuses the first permission with a wildcard, like
// "*" or "storage.*".
// https://cloud.google.com/iam/docs/reference/rest/v1/projects.serviceAccounts/testIamPermissions
func (*Mock) CheckTestedPermissions(permissions []string) error {
	for _, p := range permissions {
		if strings.Contains(p, permissionWildcard) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Permission %s is not valid: permissions with wildcards are not allowed.", p)
		}
	}

	return nil
}
