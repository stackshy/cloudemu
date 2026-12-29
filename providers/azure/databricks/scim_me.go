package databricks

import (
	"cmp"
	"context"
	"strconv"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

var _ driver.CurrentUsers = (*Mock)(nil)

const (
	// The caller of an unauthenticated request, a workspace admin.
	adminName  = "Workspace Admin"
	adminEmail = "admin@example.com"

	adminsGroup = "admins"
)

// CurrentUser returns the caller as a user of a workspace.
func (m *Mock) CurrentUser(ctx context.Context, workspaceID string) (*driver.CurrentUserInfo, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	id, err := strconv.ParseInt(string(ws), 10, 64)
	if err != nil {
		return nil, errors.Newf(errors.Internal, "workspace id %s is not a number", ws)
	}

	u := &driver.CurrentUserInfo{
		ID: numericID(adminEmail), UserName: adminEmail, DisplayName: adminName, Email: adminEmail,
		Groups:       []driver.UserGroup{{ID: numericID(adminsGroup), DisplayName: adminsGroup}},
		Entitlements: []string{"allow-cluster-create", "allow-instance-pool-create", "databricks-sql-access", "workspace-access"},
		Active:       true,
		WorkspaceID:  id,
	}

	// A token names its caller by object id and, for a service principal, by
	// the application id Databricks uses as its user name.
	if c, ok := driver.CallerFrom(ctx); ok {
		u.ID = numericID(cmp.Or(c.ObjectID, c.AppID))
		u.UserName = callerName(ctx)
		u.DisplayName, u.Email = u.UserName, ""
	}

	return u, nil
}

// callerName returns the user name CurrentUser gives the caller.
func callerName(ctx context.Context) string {
	if c, ok := driver.CallerFrom(ctx); ok {
		return cmp.Or(c.AppID, c.ObjectID)
	}

	return adminEmail
}
