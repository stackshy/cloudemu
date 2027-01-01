package oci_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/identity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
)

// sdkMeta turns the SDK's retries off, so an expected error returns at once.
var sdkMeta = common.RequestMetadata{RetryPolicy: &noRetry}

// missingOCID names no resource of any kind.
const missingOCID = "ocid1.missing.oc1..none"

// newSDKHost starts a full OCI server and returns its URL.
func newSDKHost(t *testing.T) string {
	t.Helper()

	ts := httptest.NewServer(ociserver.New(ociserver.DriversFrom(ociprovider.New())))
	t.Cleanup(ts.Close)

	return ts.URL
}

func newSDKIdentity(t *testing.T, host string) identity.IdentityClient {
	t.Helper()

	iam, err := identity.NewIdentityClientWithConfigurationProvider(sdkConfig(t))
	require.NoError(t, err)

	iam.Host = host

	return iam
}

// createSDKCompartment creates a compartment under parent.
func createSDKCompartment(t *testing.T, iam identity.IdentityClient, parent, name string) identity.Compartment {
	t.Helper()

	created, err := iam.CreateCompartment(context.Background(), identity.CreateCompartmentRequest{
		CreateCompartmentDetails: identity.CreateCompartmentDetails{
			CompartmentId: common.String(parent),
			Name:          common.String(name),
			Description:   common.String(name + " description"),
			FreeformTags:  map[string]string{"env": "sdk"},
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	require.NotNil(t, created.Id)

	return created.Compartment
}

// assertRecent checks that the SDK parsed a creation time, and that it is now.
func assertRecent(t *testing.T, got *common.SDKTime) {
	t.Helper()

	require.NotNil(t, got)
	assert.WithinDuration(t, time.Now(), got.Time, time.Minute)
}

// assertServiceError checks that err is the SDK's typed service error.
func assertServiceError(t *testing.T, err error, status int, code string) {
	t.Helper()

	svcErr, ok := common.IsServiceError(err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, status, svcErr.GetHTTPStatusCode())
	assert.Equal(t, code, svcErr.GetCode())
	assert.NotEmpty(t, svcErr.GetMessage())
	assert.NotEmpty(t, svcErr.GetOpcRequestID())
}

func assertSDKNotFound(t *testing.T, err error) {
	t.Helper()

	assertServiceError(t, err, http.StatusNotFound, "NotAuthorizedOrNotFound")
}

// collectPages follows opc-next-page until the last page and returns the ids
// in order. Every page must hold at most limit items.
func collectPages(t *testing.T, limit int, fetch func(page *string) (ids []string, next *string, err error)) []string {
	t.Helper()

	const maxPages = 20

	var (
		all  []string
		page *string
	)

	for range maxPages {
		ids, next, err := fetch(page)
		require.NoError(t, err)
		require.LessOrEqual(t, len(ids), limit)

		all = append(all, ids...)

		if next == nil {
			return all
		}

		page = next
	}

	require.Fail(t, "pagination did not end")

	return nil
}

func TestIdentitySDKCompartmentRoundTrip(t *testing.T) {
	iam := newSDKIdentity(t, newSDKHost(t))
	ctx := context.Background()

	parent := createSDKCompartment(t, iam, config.DefaultTenancyOCID, "sdk-parent")
	assert.Equal(t, config.DefaultTenancyOCID, *parent.CompartmentId)
	assert.Equal(t, "sdk-parent", *parent.Name)
	assert.Equal(t, "sdk-parent description", *parent.Description)
	assert.Equal(t, identity.CompartmentLifecycleStateActive, parent.LifecycleState)
	assert.Equal(t, map[string]string{"env": "sdk"}, parent.FreeformTags)
	assert.NotNil(t, parent.DefinedTags)
	assertRecent(t, parent.TimeCreated)

	child := createSDKCompartment(t, iam, *parent.Id, "sdk-child")
	grandchild := createSDKCompartment(t, iam, *child.Id, "sdk-grandchild")

	list := func(req identity.ListCompartmentsRequest) []string {
		req.CompartmentId, req.RequestMetadata = parent.Id, sdkMeta

		listed, err := iam.ListCompartments(ctx, req)
		require.NoError(t, err)

		ids := make([]string, 0, len(listed.Items))
		for i := range listed.Items {
			ids = append(ids, *listed.Items[i].Id)
		}

		return ids
	}

	assert.Equal(t, []string{*child.Id}, list(identity.ListCompartmentsRequest{}))
	assert.ElementsMatch(t, []string{*child.Id, *grandchild.Id},
		list(identity.ListCompartmentsRequest{CompartmentIdInSubtree: common.Bool(true)}))
	assert.Empty(t, list(identity.ListCompartmentsRequest{Name: common.String("other")}))
	assert.Equal(t, []string{*child.Id},
		list(identity.ListCompartmentsRequest{LifecycleState: identity.CompartmentLifecycleStateActive}))

	updated, err := iam.UpdateCompartment(ctx, identity.UpdateCompartmentRequest{
		CompartmentId: child.Id,
		UpdateCompartmentDetails: identity.UpdateCompartmentDetails{
			Name: common.String("sdk-renamed"), Description: common.String("moved on"),
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Equal(t, "sdk-renamed", *updated.Name)

	got, err := iam.GetCompartment(ctx, identity.GetCompartmentRequest{CompartmentId: child.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)
	assert.Equal(t, "sdk-renamed", *got.Name)
	assert.Equal(t, "moved on", *got.Description)
	assert.Equal(t, map[string]string{"env": "sdk"}, got.FreeformTags, "an update without tags keeps them")
	assert.Equal(t, child.TimeCreated.Time, got.TimeCreated.Time)

	remove := func(id *string) error {
		resp, err := iam.DeleteCompartment(ctx, identity.DeleteCompartmentRequest{CompartmentId: id, RequestMetadata: sdkMeta})
		if err == nil {
			assert.NotNil(t, resp.OpcWorkRequestId)
		}

		return err
	}

	stateOf := func(id *string) identity.CompartmentLifecycleStateEnum {
		c, err := iam.GetCompartment(ctx, identity.GetCompartmentRequest{CompartmentId: id, RequestMetadata: sdkMeta})
		require.NoError(t, err)

		return c.LifecycleState
	}

	require.NoError(t, remove(child.Id), "the delete of a compartment with a child is accepted and fails later")
	assert.Equal(t, identity.CompartmentLifecycleStateActive, stateOf(child.Id))

	require.NoError(t, remove(grandchild.Id))
	require.NoError(t, remove(child.Id))
	assert.Equal(t, identity.CompartmentLifecycleStateDeleted, stateOf(child.Id))
	assertServiceError(t, remove(child.Id), http.StatusConflict, "IncorrectState")
}

func TestIdentitySDKPrincipalsRoundTrip(t *testing.T) {
	iam := newSDKIdentity(t, newSDKHost(t))
	ctx := context.Background()
	home := createSDKCompartment(t, iam, config.DefaultTenancyOCID, "sdk-principals").Id

	user, err := iam.CreateUser(ctx, identity.CreateUserRequest{
		CreateUserDetails: identity.CreateUserDetails{
			CompartmentId: home, Name: common.String("ana"), Description: common.String("engineer"),
			FreeformTags: map[string]string{"team": "core"},
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Equal(t, *home, *user.CompartmentId)
	assert.Equal(t, identity.UserLifecycleStateActive, user.LifecycleState)
	assert.Equal(t, map[string]string{"team": "core"}, user.FreeformTags)
	assertRecent(t, user.TimeCreated)

	group, err := iam.CreateGroup(ctx, identity.CreateGroupRequest{
		CreateGroupDetails: identity.CreateGroupDetails{
			CompartmentId: home, Name: common.String("admins"), Description: common.String("operators"),
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Equal(t, identity.GroupLifecycleStateActive, group.LifecycleState)
	assertRecent(t, group.TimeCreated)

	membership, err := iam.AddUserToGroup(ctx, identity.AddUserToGroupRequest{
		AddUserToGroupDetails: identity.AddUserToGroupDetails{UserId: user.Id, GroupId: group.Id},
		RequestMetadata:       sdkMeta,
	})
	require.NoError(t, err)
	assert.Equal(t, *user.Id, *membership.UserId)
	assert.Equal(t, *group.Id, *membership.GroupId)
	assert.Equal(t, identity.UserGroupMembershipLifecycleStateActive, membership.LifecycleState)
	assertRecent(t, membership.TimeCreated)

	members, err := iam.ListUserGroupMemberships(ctx, identity.ListUserGroupMembershipsRequest{
		CompartmentId: home, GroupId: group.Id, RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	require.Len(t, members.Items, 1)
	assert.Equal(t, *membership.Id, *members.Items[0].Id)

	gotMember, err := iam.GetUserGroupMembership(ctx, identity.GetUserGroupMembershipRequest{
		UserGroupMembershipId: membership.Id, RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Equal(t, *user.Id, *gotMember.UserId)

	updatedUser, err := iam.UpdateUser(ctx, identity.UpdateUserRequest{
		UserId: user.Id, UpdateUserDetails: identity.UpdateUserDetails{Description: common.String("lead")},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Equal(t, "lead", *updatedUser.Description)

	updatedGroup, err := iam.UpdateGroup(ctx, identity.UpdateGroupRequest{
		GroupId: group.Id, UpdateGroupDetails: identity.UpdateGroupDetails{Description: common.String("on call")},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Equal(t, "on call", *updatedGroup.Description)

	gotUser, err := iam.GetUser(ctx, identity.GetUserRequest{UserId: user.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)
	assert.Equal(t, "ana", *gotUser.Name)
	assert.Equal(t, "lead", *gotUser.Description)

	gotGroup, err := iam.GetGroup(ctx, identity.GetGroupRequest{GroupId: group.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)
	assert.Equal(t, "on call", *gotGroup.Description)

	// A user in a group and a group with a member cannot be deleted.
	_, err = iam.DeleteUser(ctx, identity.DeleteUserRequest{UserId: user.Id, RequestMetadata: sdkMeta})
	assertServiceError(t, err, http.StatusConflict, "IncorrectState")

	_, err = iam.DeleteGroup(ctx, identity.DeleteGroupRequest{GroupId: group.Id, RequestMetadata: sdkMeta})
	assertServiceError(t, err, http.StatusConflict, "IncorrectState")

	_, err = iam.RemoveUserFromGroup(ctx, identity.RemoveUserFromGroupRequest{
		UserGroupMembershipId: membership.Id, RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)

	_, err = iam.DeleteUser(ctx, identity.DeleteUserRequest{UserId: user.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)

	_, err = iam.DeleteGroup(ctx, identity.DeleteGroupRequest{GroupId: group.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)

	_, err = iam.GetUser(ctx, identity.GetUserRequest{UserId: user.Id, RequestMetadata: sdkMeta})
	assertSDKNotFound(t, err)
}

func TestIdentitySDKDynamicGroupRoundTrip(t *testing.T) {
	iam := newSDKIdentity(t, newSDKHost(t))
	ctx := context.Background()
	home := createSDKCompartment(t, iam, config.DefaultTenancyOCID, "sdk-dynamic").Id
	rule := "ANY {instance.compartment.id = '" + *home + "'}"

	created, err := iam.CreateDynamicGroup(ctx, identity.CreateDynamicGroupRequest{
		CreateDynamicGroupDetails: identity.CreateDynamicGroupDetails{
			CompartmentId: home, Name: common.String("workers"),
			Description: common.String("instances"), MatchingRule: common.String(rule),
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Equal(t, rule, *created.MatchingRule)
	assert.Equal(t, identity.DynamicGroupLifecycleStateActive, created.LifecycleState)
	assertRecent(t, created.TimeCreated)

	listed, err := iam.ListDynamicGroups(ctx, identity.ListDynamicGroupsRequest{
		CompartmentId: home, Name: common.String("workers"), RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	require.Len(t, listed.Items, 1)
	assert.Equal(t, *created.Id, *listed.Items[0].Id)

	newRule := "ALL {resource.type = 'fnfunc'}"

	_, err = iam.UpdateDynamicGroup(ctx, identity.UpdateDynamicGroupRequest{
		DynamicGroupId:            created.Id,
		UpdateDynamicGroupDetails: identity.UpdateDynamicGroupDetails{MatchingRule: common.String(newRule)},
		RequestMetadata:           sdkMeta,
	})
	require.NoError(t, err)

	got, err := iam.GetDynamicGroup(ctx, identity.GetDynamicGroupRequest{DynamicGroupId: created.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)
	assert.Equal(t, newRule, *got.MatchingRule)
	assert.Equal(t, "instances", *got.Description)

	_, err = iam.DeleteDynamicGroup(ctx, identity.DeleteDynamicGroupRequest{DynamicGroupId: created.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)

	_, err = iam.GetDynamicGroup(ctx, identity.GetDynamicGroupRequest{DynamicGroupId: created.Id, RequestMetadata: sdkMeta})
	assertSDKNotFound(t, err)
}

// An empty list must decode to an empty slice: the SDK leaves Items nil when
// the body is null.
func TestIdentitySDKEmptyLists(t *testing.T) {
	iam := newSDKIdentity(t, newSDKHost(t))
	ctx := context.Background()
	home := createSDKCompartment(t, iam, config.DefaultTenancyOCID, "sdk-empty").Id

	for name, list := range map[string]func() (any, error){
		"compartments": func() (any, error) {
			r, err := iam.ListCompartments(ctx, identity.ListCompartmentsRequest{CompartmentId: home, RequestMetadata: sdkMeta})
			return r.Items, err
		},
		"users": func() (any, error) {
			r, err := iam.ListUsers(ctx, identity.ListUsersRequest{CompartmentId: home, RequestMetadata: sdkMeta})
			return r.Items, err
		},
		"groups": func() (any, error) {
			r, err := iam.ListGroups(ctx, identity.ListGroupsRequest{CompartmentId: home, RequestMetadata: sdkMeta})
			return r.Items, err
		},
		"memberships": func() (any, error) {
			r, err := iam.ListUserGroupMemberships(ctx,
				identity.ListUserGroupMembershipsRequest{CompartmentId: home, RequestMetadata: sdkMeta})
			return r.Items, err
		},
		"dynamicGroups": func() (any, error) {
			r, err := iam.ListDynamicGroups(ctx, identity.ListDynamicGroupsRequest{CompartmentId: home, RequestMetadata: sdkMeta})
			return r.Items, err
		},
		"policies": func() (any, error) {
			r, err := iam.ListPolicies(ctx, identity.ListPoliciesRequest{CompartmentId: home, RequestMetadata: sdkMeta})
			return r.Items, err
		},
	} {
		t.Run(name, func(t *testing.T) {
			items, err := list()
			require.NoError(t, err)
			assert.NotNil(t, items, "the wire body must be [], not null")
			assert.Empty(t, items)
		})
	}
}

func TestIdentitySDKPagination(t *testing.T) {
	iam := newSDKIdentity(t, newSDKHost(t))
	ctx := context.Background()
	home := createSDKCompartment(t, iam, config.DefaultTenancyOCID, "sdk-pages").Id

	want := make([]string, 0, 5)

	for _, name := range []string{"u1", "u2", "u3", "u4", "u5"} {
		user, err := iam.CreateUser(ctx, identity.CreateUserRequest{
			CreateUserDetails: identity.CreateUserDetails{
				CompartmentId: home, Name: common.String(name), Description: common.String(name),
			},
			RequestMetadata: sdkMeta,
		})
		require.NoError(t, err)

		want = append(want, *user.Id)
	}

	got := collectPages(t, 2, func(page *string) ([]string, *string, error) {
		listed, err := iam.ListUsers(ctx, identity.ListUsersRequest{
			CompartmentId: home, Limit: common.Int(2), Page: page, RequestMetadata: sdkMeta,
		})

		ids := make([]string, 0, len(listed.Items))
		for i := range listed.Items {
			ids = append(ids, *listed.Items[i].Id)
		}

		return ids, listed.OpcNextPage, err
	})
	assert.ElementsMatch(t, want, got)
}

func TestIdentitySDKServiceErrors(t *testing.T) {
	iam := newSDKIdentity(t, newSDKHost(t))
	ctx := context.Background()
	missing := common.String(missingOCID)

	for name, get := range map[string]func() error{
		"compartment": func() error {
			_, err := iam.GetCompartment(ctx, identity.GetCompartmentRequest{CompartmentId: missing, RequestMetadata: sdkMeta})
			return err
		},
		"user": func() error {
			_, err := iam.GetUser(ctx, identity.GetUserRequest{UserId: missing, RequestMetadata: sdkMeta})
			return err
		},
		"group": func() error {
			_, err := iam.GetGroup(ctx, identity.GetGroupRequest{GroupId: missing, RequestMetadata: sdkMeta})
			return err
		},
		"membership": func() error {
			_, err := iam.GetUserGroupMembership(ctx,
				identity.GetUserGroupMembershipRequest{UserGroupMembershipId: missing, RequestMetadata: sdkMeta})
			return err
		},
		"dynamicGroup": func() error {
			_, err := iam.GetDynamicGroup(ctx, identity.GetDynamicGroupRequest{DynamicGroupId: missing, RequestMetadata: sdkMeta})
			return err
		},
		"policy": func() error {
			_, err := iam.GetPolicy(ctx, identity.GetPolicyRequest{PolicyId: missing, RequestMetadata: sdkMeta})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) { assertSDKNotFound(t, get()) })
	}

	createSDKCompartment(t, iam, config.DefaultTenancyOCID, "sdk-twice")

	_, err := iam.CreateCompartment(ctx, identity.CreateCompartmentRequest{
		CreateCompartmentDetails: identity.CreateCompartmentDetails{
			CompartmentId: common.String(config.DefaultTenancyOCID),
			Name:          common.String("sdk-twice"), Description: common.String("again"),
		},
		RequestMetadata: sdkMeta,
	})
	svcErr, ok := common.IsServiceError(err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, http.StatusConflict, svcErr.GetHTTPStatusCode())
}
