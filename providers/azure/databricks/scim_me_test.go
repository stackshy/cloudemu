package databricks

import (
	"context"
	"strconv"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

func TestCurrentUserPerWorkspace(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	seen := map[int64]bool{}

	for _, name := range []string{"ws-one", "ws-two"} {
		cfg := validConfig()
		cfg.Name = name

		ws, err := m.CreateWorkspace(ctx, cfg)
		requireNoError(t, err)

		u, err := m.CurrentUser(ctx, ws.WorkspaceURL+":443")
		requireNoError(t, err)

		assertEqual(t, ws.WorkspaceID, strconv.FormatInt(u.WorkspaceID, 10))
		assertEqual(t, adminEmail, u.UserName)
		assertEqual(t, true, u.Active)

		seen[u.WorkspaceID] = true
	}

	local, err := m.CurrentUser(ctx, "127.0.0.1:4568")
	requireNoError(t, err)

	seen[local.WorkspaceID] = true

	assertEqual(t, 3, len(seen))

	_, err = m.CurrentUser(ctx, "adb-1.1.azuredatabricks.net")
	assertEqual(t, true, errors.IsNotFound(err))
}

func TestCurrentUserIsTheCaller(t *testing.T) {
	m := newTestMock()

	principal, err := m.CurrentUser(driver.WithCaller(context.Background(), driver.Caller{ObjectID: "oid-1", AppID: "app-1"}), "localhost")
	requireNoError(t, err)
	assertEqual(t, "app-1", principal.UserName)

	user, err := m.CurrentUser(driver.WithCaller(context.Background(), driver.Caller{ObjectID: "oid-1"}), "localhost")
	requireNoError(t, err)
	assertEqual(t, "oid-1", user.UserName)
	assertEqual(t, principal.ID, user.ID)
	assertEqual(t, "", user.Email)
}

// TestCurrentUserOfAnOlderSnapshot reads a workspace whose id is too large
// for the int64 the SDK parses, which older versions could make.
func TestCurrentUserOfAnOlderSnapshot(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	host := "adb-18446744073709551615.7.azuredatabricks.net"

	m.workspaces.Set("rg/old", &driver.Workspace{WorkspaceID: "18446744073709551615", WorkspaceURL: host})

	u, err := m.CurrentUser(ctx, host)
	requireNoError(t, err)
	assertEqual(t, workspaceID("rg/old"), strconv.FormatInt(u.WorkspaceID, 10))
}
