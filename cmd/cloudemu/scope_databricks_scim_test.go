//go:build unix

package main

import (
	"context"
	"fmt"
	"testing"

	databricks "github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/service/iam"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// dbxPair creates two workspaces in one region and returns a client for each.
func dbxPair(ctx context.Context, inst *servetest.Instance, prefix string) (one, two *databricks.WorkspaceClient, err error) {
	var ws [2]*databricks.WorkspaceClient

	for i := range ws {
		host, err := dbxWorkspaceHost(ctx, inst, fmt.Sprintf("%s-%d", prefix, i))
		if err != nil {
			return nil, nil, err
		}

		if ws[i], err = databricksClient(inst, host); err != nil {
			return nil, nil, err
		}
	}

	return ws[0], ws[1], nil
}

// dbxIdentityScope is S32: a user, a group and a service principal of one
// workspace are not in another, which can have a user of the same name.
func dbxIdentityScope(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	one, two, err := dbxPair(ctx, inst, "s32")
	if err != nil {
		return err
	}

	user, err := one.Users.Create(ctx, iam.User{UserName: "s32@example.com"})
	if err != nil {
		return fmt.Errorf("create a user: %w", err)
	}

	users, err := two.Users.ListAll(ctx, iam.ListUsersRequest{})
	if err := dbxHidden("user", len(users), err, func() error {
		_, err := two.Users.GetById(ctx, user.Id)
		return err
	}); err != nil {
		return err
	}

	if _, err := two.Users.Create(ctx, iam.User{UserName: "s32@example.com"}); err != nil {
		return fmt.Errorf("create the same user in the other workspace: %w", err)
	}

	group, err := one.Groups.Create(ctx, iam.Group{DisplayName: "s32"})
	if err != nil {
		return fmt.Errorf("create a group: %w", err)
	}

	groups, err := two.Groups.ListAll(ctx, iam.ListGroupsRequest{})
	if err := dbxHidden("group", len(groups), err, func() error {
		_, err := two.Groups.GetById(ctx, group.Id)
		return err
	}); err != nil {
		return err
	}

	sp, err := one.ServicePrincipals.Create(ctx, iam.ServicePrincipal{DisplayName: "s32"})
	if err != nil {
		return fmt.Errorf("create a service principal: %w", err)
	}

	sps, err := two.ServicePrincipals.ListAll(ctx, iam.ListServicePrincipalsRequest{})

	return dbxHidden("service principal", len(sps), err, func() error {
		_, err := two.ServicePrincipals.GetById(ctx, sp.Id)
		return err
	})
}
