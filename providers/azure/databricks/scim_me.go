package databricks

import (
	"cmp"
	"context"
	"net"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

var _ driver.CurrentUsers = (*Mock)(nil)

const (
	workspaceDomain = ".azuredatabricks.net"

	// The caller of an unauthenticated request, a workspace admin.
	adminName  = "Workspace Admin"
	adminEmail = "admin@example.com"

	adminsGroup = "admins"
)

// CurrentUser returns the caller of the workspace at workspaceHost.
func (m *Mock) CurrentUser(ctx context.Context, workspaceHost string) (*driver.CurrentUserInfo, error) {
	id, err := m.workspaceNumber(workspaceHost)
	if err != nil {
		return nil, err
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
		u.UserName = cmp.Or(c.AppID, c.ObjectID)
		u.DisplayName, u.Email = u.UserName, ""
	}

	return u, nil
}

// workspaceNumber returns the numeric id of the workspace host names.
func (m *Mock) workspaceNumber(host string) (int64, error) {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}

	if !strings.HasSuffix(strings.ToLower(host), workspaceDomain) {
		return strconv.ParseInt(workspaceID(""), 10, 64)
	}

	for _, ws := range m.workspaces.All() {
		if strings.EqualFold(ws.WorkspaceURL, host) {
			return strconv.ParseInt(ws.WorkspaceID, 10, 64)
		}
	}

	return 0, errors.Newf(errors.NotFound, "no workspace at %s", host)
}
