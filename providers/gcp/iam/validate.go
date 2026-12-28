package iam

import (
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
)

var (
	// accountIDPattern is the RFC1035 label form a service account id must match.
	accountIDPattern = regexp.MustCompile(`^[a-z]([-a-z0-9]*[a-z0-9])$`)
	roleIDPattern    = regexp.MustCompile(`^[a-zA-Z0-9_.]{3,64}$`)
)

// checkAccount checks a new service account. Only a name that is the email of
// the project in Path is a full account; the portable API uses any name.
func checkAccount(cfg *driver.UserConfig) error {
	id, ok := strings.CutSuffix(cfg.Name, "@"+cfg.Path+".iam.gserviceaccount.com")
	if !ok || cfg.Path == "" {
		return nil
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

func checkAccountText(tags map[string]string) error {
	if len(tags[driver.GCPDisplayNameTag]) > maxDisplayNameBytes {
		return cerrors.Newf(cerrors.InvalidArgument, "displayName must be at most %d UTF-8 bytes.", maxDisplayNameBytes)
	}

	if len(tags[driver.GCPDescriptionTag]) > maxDescriptionBytes {
		return cerrors.Newf(cerrors.InvalidArgument, "description must be at most %d UTF-8 bytes.", maxDescriptionBytes)
	}

	return nil
}

// checkNewRole checks a new custom role. Only a role with the project or
// organization in Path is one; the portable API uses any name and document, and
// "/" as the path, which is what AWS code sends.
func checkNewRole(cfg *driver.RoleConfig) error {
	if cfg.Path == "" || cfg.Path == "/" {
		return nil
	}

	if !roleIDPattern.MatchString(cfg.Name) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid role_id '%s': it must be 3 to 64 characters of letters, digits, underscores and periods.", cfg.Name)
	}

	if cfg.AssumeRolePolicyDoc == "" {
		return nil
	}

	return checkRoleDefinition(cfg.AssumeRolePolicyDoc)
}

// checkRoleDefinition checks the JSON definition of a custom role.
func checkRoleDefinition(doc string) error {
	var def struct {
		Title, Description, Stage string
		IncludedPermissions       []string
	}

	if err := json.Unmarshal([]byte(doc), &def); err != nil {
		return cerrors.New(cerrors.InvalidArgument, "the role definition must be a JSON object")
	}

	size := len(def.Title) + len(def.Description)

	for _, p := range def.IncludedPermissions {
		if !gcproles.Valid(p) {
			return cerrors.Newf(cerrors.InvalidArgument, "Permission %s is not valid.", p)
		}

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

// checkKeyDelete refuses the delete of a Google-managed key.
func checkKeyDelete(ak *accessKeyData) error {
	if strings.Contains(ak.SecretAccessKey, systemKeyMarker) {
		return cerrors.New(cerrors.FailedPrecondition,
			"Google-managed service account keys cannot be deleted, disabled or enabled.")
	}

	return nil
}
