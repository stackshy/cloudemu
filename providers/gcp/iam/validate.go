package iam

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/iam/driver/gcproles"
)

// Field limits of the IAM v1 ServiceAccount and Role resources.
// https://cloud.google.com/iam/docs/reference/rest/v1/projects.serviceAccounts
// https://cloud.google.com/iam/quotas
const (
	minAccountIDLen     = 6
	maxAccountIDLen     = 30
	maxDisplayNameBytes = 100
	maxDescriptionBytes = 256
	maxRoleTitleBytes   = 100
	maxRoleDescBytes    = 300
	maxRolePermissions  = 3000
	maxRoleBytes        = 64 << 10

	projectParent = "projects/"
	orgParent     = "organizations/"

	// domainSep splits the domain from the ID of a domain-scoped project
	// ("example.com:my-project").
	domainSep = ":"

	// maxProjectIDLen is the length limit of a project ID, without its domain.
	maxProjectIDLen = 30

	permissionWildcard = "*"
)

var (
	// accountIDPattern is the RFC1035 label form a service account id must match.
	accountIDPattern = regexp.MustCompile(`^[a-z]([-a-z0-9]*[a-z0-9])$`)
	roleIDPattern    = regexp.MustCompile(`^[a-zA-Z0-9_.]{3,64}$`)
	// projectIDPattern is a project ID (lowercase letters, digits and hyphens,
	// starting with a letter and not ending with a hyphen).
	projectIDPattern = regexp.MustCompile(`^[a-z]([a-z0-9-]*[a-z0-9])?$`)
	// domainPattern is the domain of a domain-scoped project
	// ("example.com:my-project").
	domainPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	// numericIDPattern is a project number or an organization ID.
	numericIDPattern = regexp.MustCompile(`^\d+$`)
)

// checkAccount checks a new service account. Only a name that is the email of
// the project in Path is a full account; the portable API uses any name.
func checkAccount(cfg *driver.UserConfig) error {
	id, ok := strings.CutSuffix(cfg.Name, "@"+emailDomain(cfg.Path)+".iam.gserviceaccount.com")
	if !ok || cfg.Path == "" {
		return nil
	}

	if err := checkParent(projectParent + cfg.Path); err != nil {
		return err
	}

	if id == "" {
		return cerrors.New(cerrors.InvalidArgument, "accountId is required")
	}

	if len(id) < minAccountIDLen || len(id) > maxAccountIDLen || !accountIDPattern.MatchString(id) {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid service account ID '%s'. Service account IDs must be 6-30 characters "+
			"long and match the regular expression [a-z]([-a-z0-9]*[a-z0-9]) to comply with RFC1035.", id)
	}

	return checkAccountText(cfg.Tags)
}

// emailDomain is the project part of a service account email: the
// domain-scoped project "example.com:my-project" gives "my-project.example.com".
func emailDomain(project string) string {
	if domain, id, ok := strings.Cut(project, domainSep); ok {
		return id + "." + domain
	}

	return project
}

func checkAccountText(tags map[string]string) error {
	if len(tags[driver.GCPDisplayNameTag]) > maxDisplayNameBytes {
		return cerrors.Newf(cerrors.InvalidArgument, "displayName must be at most %d UTF-8 bytes.", maxDisplayNameBytes)
	}

	if len(tags[driver.GCPDescriptionTag]) > maxDescriptionBytes {
		return cerrors.Newf(cerrors.InvalidArgument, "description must be at most %d UTF-8 bytes.", maxDescriptionBytes)
	}

	return nil
}

// gcpRole reports whether path, the Path of a custom role, is a project or an
// organization scope. The portable API uses "/"-rooted paths, as AWS code does.
func gcpRole(path string) bool {
	return path != "" && !strings.HasPrefix(path, "/")
}

// roleParentOf is the parent that path, the Path of a custom role, names: a
// project ID, an organization scope, or the full name of either.
func roleParentOf(path string) string {
	if org, ok := strings.CutPrefix(path, driver.GCPOrgScopePrefix); ok {
		return orgParent + org
	}

	if strings.HasPrefix(path, projectParent) || strings.HasPrefix(path, orgParent) {
		return path
	}

	return projectParent + path
}

// checkNewRole checks a new custom role. Only a role with the project or
// organization in Path is one; the portable API uses any name and document.
func checkNewRole(cfg *driver.RoleConfig) error {
	if !gcpRole(cfg.Path) {
		return nil
	}

	if err := checkParent(roleParentOf(cfg.Path)); err != nil {
		return err
	}

	if !roleIDPattern.MatchString(cfg.Name) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid role_id '%s': it must be 3 to 64 characters of letters, digits, underscores and periods.", cfg.Name)
	}

	if cfg.AssumeRolePolicyDoc == "" {
		return nil
	}

	return checkRoleDefinition(cfg.Path, cfg.AssumeRolePolicyDoc)
}

// checkRoleDefinition checks the JSON definition of a custom role whose Path is
// path.
func checkRoleDefinition(path, doc string) error {
	var def struct {
		Title, Description, Stage string
		IncludedPermissions       []string
	}

	if err := json.Unmarshal([]byte(doc), &def); err != nil {
		return cerrors.New(cerrors.InvalidArgument, "the role definition must be a JSON object")
	}

	if err := checkRolePermissions(path, def.IncludedPermissions); err != nil {
		return err
	}

	size := len(def.Title) + len(def.Description)
	for _, p := range def.IncludedPermissions {
		size += len(p)
	}

	stages := []string{"", "ALPHA", "BETA", "GA", "DEPRECATED", "DISABLED", "EAP"}

	switch {
	case !slices.Contains(stages, def.Stage):
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for stage: %s", def.Stage)
	case len(def.IncludedPermissions) > maxRolePermissions:
		return cerrors.Newf(cerrors.InvalidArgument, "A custom role can contain at most %d permissions.", maxRolePermissions)
	case len(def.Title) > maxRoleTitleBytes:
		return cerrors.Newf(cerrors.InvalidArgument, "The role title must be at most %d bytes.", maxRoleTitleBytes)
	case len(def.Description) > maxRoleDescBytes:
		return cerrors.Newf(cerrors.InvalidArgument, "The role description must be at most %d bytes.", maxRoleDescBytes)
	case size > maxRoleBytes:
		return cerrors.New(cerrors.InvalidArgument,
			"The title, description and permission names of a role must be at most 64 KB together.")
	}

	return nil
}

// checkRolePermissions refuses the first permission a custom role whose Path is
// path cannot include.
func checkRolePermissions(path string, permissions []string) error {
	for _, p := range permissions {
		if gcproles.Valid(p) && (!gcpRole(path) || usableAt(p, roleLevel(path))) {
			continue
		}

		if p == "" {
			p = `""`
		}

		return cerrors.Newf(cerrors.InvalidArgument, "Permission %s is not valid.", p)
	}

	return nil
}

// checkKeyDelete refuses the delete of a Google-managed key.
func checkKeyDelete(ak *accessKeyData) error {
	if strings.Contains(ak.SecretAccessKey, systemKeyMarker) {
		return cerrors.New(cerrors.FailedPrecondition,
			"Google-managed service account keys cannot be deleted, disabled or enabled.")
	}

	return nil
}

// CheckParent refuses a parent that is not a complete project or organization
// name. Project IDs shorter than Google's 6 characters are accepted, because an
// emulator project is often named like "demo".
// https://cloud.google.com/resource-manager/docs/creating-managing-projects
//
//cloudemu:nointercept checks a name before the intercepted create; no IAM operation
func (*Mock) CheckParent(_ context.Context, parent string) error {
	return checkParent(parent)
}

func checkParent(parent string) error {
	if org, ok := strings.CutPrefix(parent, orgParent); ok {
		if numericIDPattern.MatchString(org) {
			return nil
		}

		return cerrors.Newf(cerrors.InvalidArgument, "Invalid organization ID '%s' in parent '%s': it must be numeric.", org, parent)
	}

	project, ok := strings.CutPrefix(parent, projectParent)
	if !ok {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid parent '%s': it must be '%s{project}' or "+
			"'%s{organization}'.", parent, projectParent, orgParent)
	}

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

// resourceLevel is where a resource sits in the resource hierarchy.
type resourceLevel int

const (
	levelProject resourceLevel = iota // a project, or anything below one
	levelFolder
	levelOrganization
)

// roleLevel is the level of a custom role of the scope path.
func roleLevel(path string) resourceLevel {
	if strings.HasPrefix(roleParentOf(path), orgParent) {
		return levelOrganization
	}

	return levelProject
}

// usableAt reports whether permission has an effect when it is granted at level.
// A project-level custom role cannot include a permission that is only usable
// on an organization or a folder. Google publishes no list of them; these are
// the Resource Manager ones and two that create organization resources.
// https://cloud.google.com/iam/docs/roles-overview
func usableAt(permission string, level resourceLevel) bool {
	switch {
	case level == levelOrganization:
		return true
	case strings.HasPrefix(permission, "resourcemanager.organizations."),
		permission == "billing.accounts.create", permission == "accesscontextmanager.policies.create":
		return false
	case strings.HasPrefix(permission, "resourcemanager.folders."):
		return level == levelFolder
	}

	return true
}

// CheckTestedPermissions refuses the first permission with a wildcard, like
// "*" or "storage.*".
// https://cloud.google.com/iam/docs/reference/rest/v1/projects.serviceAccounts/testIamPermissions
func (*Mock) CheckTestedPermissions(_ context.Context, permissions []string) error {
	for _, p := range permissions {
		if strings.Contains(p, permissionWildcard) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Permission %s is not valid: permissions with wildcards are not allowed.", p)
		}
	}

	return nil
}
