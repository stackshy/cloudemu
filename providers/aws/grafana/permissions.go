package grafana

import (
	"context"
	"maps"
	"regexp"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

// maxUpdateInstructions is the largest UpdatePermissions batch.
const maxUpdateInstructions = 20

// ssoIDPattern is the documented format of an IAM Identity Center user or group
// id.
var ssoIDPattern = regexp.MustCompile(
	`^([0-9a-fA-F]{10}-|)[A-Fa-f0-9]{8}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{12}$`)

// permissionKey identifies a user or group in a workspace.
func permissionKey(u driver.User) string {
	return u.Type + "/" + u.ID
}

// UpdatePermissions applies a batch of role changes in order. A user or group
// holds one role in a workspace, so adding a role replaces the previous one.
// Revoking a role the user does not hold changes nothing. The whole batch is
// validated before any of it is applied. The workspace must be active.
func (m *Mock) UpdatePermissions(_ context.Context, workspaceID string, batch []driver.UpdateInstruction) error {
	if err := validateInstructions(batch); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err := m.requireActive(workspaceID); err != nil {
		return withoutConflict(err)
	}

	permissions := m.accessFor(workspaceID).Permissions

	for i := range batch {
		for _, u := range batch[i].Users {
			key := permissionKey(u)

			switch {
			case batch[i].Action == driver.ActionAdd:
				permissions[key] = driver.PermissionEntry{User: u, Role: batch[i].Role}
			case permissions[key].Role == batch[i].Role:
				delete(permissions, key)
			}
		}
	}

	return nil
}

func validateInstructions(batch []driver.UpdateInstruction) error {
	const field = "updateInstructionBatch"

	if batch == nil {
		return validation(field, "%s is required", field)
	}

	if len(batch) > maxUpdateInstructions {
		return validation(field, "%s must have at most %d items", field, maxUpdateInstructions)
	}

	for i := range batch {
		if err := validateInstruction(&batch[i]); err != nil {
			return err
		}
	}

	return nil
}

func validateInstruction(in *driver.UpdateInstruction) error {
	if err := validateEnum("action", in.Action, driver.ActionAdd, driver.ActionRevoke); err != nil {
		return err
	}

	if err := validateRole("role", in.Role); err != nil {
		return err
	}

	if in.Users == nil {
		return validation("users", "users is required")
	}

	for _, u := range in.Users {
		if err := validateEnum("type", u.Type, driver.UserTypeSSOUser, driver.UserTypeSSOGroup); err != nil {
			return err
		}

		if !ssoIDPattern.MatchString(u.ID) {
			return validation("id", "%q is not a valid IAM Identity Center user or group id", u.ID)
		}
	}

	return nil
}

// ListPermissions returns a page of the users and groups that have a role,
// ordered by type and id.
func (m *Mock) ListPermissions(_ context.Context, in *driver.ListPermissionsInput) (
	entries []driver.PermissionEntry, nextToken string, err error,
) {
	if in.UserType != "" {
		err = validateEnum("userType", in.UserType, driver.UserTypeSSOUser, driver.UserTypeSSOGroup)
		if err != nil {
			return nil, "", err
		}
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	access, err := m.readAccess(in.WorkspaceID)
	if err != nil {
		return nil, "", err
	}

	for _, key := range slices.Sorted(maps.Keys(access.Permissions)) {
		if e := access.Permissions[key]; matchesPermission(e.User, in) {
			entries = append(entries, e)
		}
	}

	start, end, next := paginate(len(entries), in.Page)

	return entries[start:end], next, nil
}

func matchesPermission(u driver.User, in *driver.ListPermissionsInput) bool {
	if in.UserType != "" && u.Type != in.UserType {
		return false
	}

	if in.UserID != "" && (u.Type != driver.UserTypeSSOUser || u.ID != in.UserID) {
		return false
	}

	return in.GroupID == "" || (u.Type == driver.UserTypeSSOGroup && u.ID == in.GroupID)
}
