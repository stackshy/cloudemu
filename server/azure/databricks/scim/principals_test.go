package scim_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/databricks/databricks-sdk-go/apierr"
	"github.com/databricks/databricks-sdk-go/listing"
	"github.com/databricks/databricks-sdk-go/service/iam"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/scim"
)

// TestGroupMembersByPatch adds and removes a member as the Terraform provider
// does.
func TestGroupMembersByPatch(t *testing.T) {
	w := newWorkspace(t)
	ctx := context.Background()

	u, err := w.Users.Create(ctx, iam.User{UserName: "ada@example.com", DisplayName: "Ada"})
	require.NoError(t, err)

	g, err := w.Groups.Create(ctx, iam.Group{DisplayName: "engineers"})
	require.NoError(t, err)

	require.NoError(t, w.Groups.Patch(ctx, iam.PartialUpdate{Id: g.Id, Operations: []iam.Patch{
		{Op: iam.PatchOpAdd, Path: "members", Value: []iam.ComplexValue{{Value: u.Id}}},
	}}))

	g, err = w.Groups.GetById(ctx, g.Id)
	require.NoError(t, err)
	require.Equal(t, "engineers", g.DisplayName)
	require.Equal(t, []iam.ComplexValue{{Value: u.Id, Display: "Ada", Ref: "Users/" + u.Id}}, withoutForced(g.Members))

	u, err = w.Users.GetById(ctx, u.Id)
	require.NoError(t, err)
	require.Len(t, u.Groups, 1)
	require.Equal(t, "Groups/"+g.Id, u.Groups[0].Ref)

	require.NoError(t, w.Groups.Patch(ctx, iam.PartialUpdate{Id: g.Id, Operations: []iam.Patch{
		{Op: iam.PatchOpRemove, Path: `members[value eq "` + u.Id + `"]`},
		{Op: iam.PatchOpReplace, Value: map[string]any{"displayName": "eng"}},
	}}))

	g, err = w.Groups.GetById(ctx, g.Id)
	require.NoError(t, err)
	require.Empty(t, g.Members)
	require.Equal(t, "eng", g.DisplayName)
}

func withoutForced(in []iam.ComplexValue) []iam.ComplexValue {
	for i := range in {
		in[i].ForceSendFields = nil
	}

	return in
}

func TestListFilterAndPages(t *testing.T) {
	w := newWorkspace(t)
	ctx := context.Background()

	for _, n := range []string{"ada@example.com", "bob@example.com", "eve@other.com"} {
		_, err := w.Users.Create(ctx, iam.User{UserName: n})
		require.NoError(t, err)
	}

	_, err := w.Users.Create(ctx, iam.User{UserName: "ADA@example.com"})
	require.ErrorIs(t, err, apierr.ErrResourceConflict)
	require.ErrorContains(t, err, "User with username ADA@example.com already exists.")

	for filter, want := range map[string]int{
		`userName eq "ADA@example.com"`: 1,
		`userName co "example"`:         2,
		`userName sw eve`:               1,
		`userName ne 'ada@example.com'`: 2,
		`displayName eq "nobody"`:       0,
		`active eq "true"`:              3,
	} {
		got, err := listing.ToSlice(ctx, w.Users.List(ctx, iam.ListUsersRequest{Filter: filter, Count: 1, Attributes: "userName"}))
		require.NoError(t, err, filter)
		require.Len(t, got, want, filter)
	}

	_, err = w.Users.ListAll(ctx, iam.ListUsersRequest{Filter: "userName eq"})
	require.ErrorIs(t, err, apierr.ErrBadRequest)
}

func TestPatchBody(t *testing.T) {
	h := scim.New(cloudemu.NewAzure().Databricks)

	send := func(method, path, body string) (int, string) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, "/api/2.0/preview/scim/v2/"+path, strings.NewReader(body)))

		return rec.Code, rec.Body.String()
	}

	status, _ := send(http.MethodPost, "Users", `{"userName":"ada@example.com"}`)
	require.Equal(t, http.StatusOK, status)

	for _, tc := range []struct {
		op, want string
		status   int
	}{
		{`{"op":"Replace","path":"active","value":false}`, `"active":false`, http.StatusOK},
		{`{"op":"replace","path":"active","value":"True"}`, `"active":true`, http.StatusOK},
		{`{"op":"add","path":"name","value":{"givenName":"Ada","familyName":"L"}}`, `"givenName":"Ada"`, http.StatusOK},
		{`{"op":"add","path":"roles","value":{"value":"r"}}`, `"roles":[{"value":"r"}]`, http.StatusOK},
		{`{"op":"remove","path":"roles"}`, `"userName"`, http.StatusOK},
		{`{"op":"move","path":"roles"}`, "unsupported patch operation", http.StatusBadRequest},
		{`{"op":"add","path":"roles"}`, "unsupported patch operation", http.StatusBadRequest},
		{`{"op":"add","path":"roles","value":[1]}`, "unsupported patch operation", http.StatusBadRequest},
		{`{"op":"add","value":"x"}`, "unsupported patch operation", http.StatusBadRequest},
		{`{"op":"add","value":{"name":{"givenName":1}}}`, "unsupported patch operation", http.StatusBadRequest},
		{`{"op":"add","value":{"emails":{"value":1}}}`, "unsupported patch operation", http.StatusBadRequest},
		{`{"op":"add","path":"color","value":"red"}`, "color", http.StatusBadRequest},
	} {
		status, body := send(http.MethodPatch, "Users/1", `{"Operations":[`+tc.op+`]}`)
		require.Equal(t, tc.status, status, tc.op)
		require.Contains(t, body, tc.want, tc.op)
	}
}
