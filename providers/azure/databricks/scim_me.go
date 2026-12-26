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
		return parseWorkspaceID(workspaceID(""), "")
	}

	for k, ws := range m.workspaces.All() {
		if strings.EqualFold(ws.WorkspaceURL, host) {
			return parseWorkspaceID(ws.WorkspaceID, k)
		}
	}

	return 0, errors.Newf(errors.NotFound, "no workspace at %s", host)
}

// parseWorkspaceID reads the id of the workspace stored under k. A snapshot of
// an older version may hold an id too large for an int64; the id a new
// workspace would get stands in for it.
func parseWorkspaceID(id, k string) (int64, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		n, err = strconv.ParseInt(workspaceID(k), 10, 64)
	}

	return n, err
}
