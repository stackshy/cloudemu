package databricks

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

func newPrincipal(t *testing.T, m *Mock, ws string, p driver.Principal) *driver.Principal {
	t.Helper()

	out, err := m.CreatePrincipal(context.Background(), ws, p)
	requireNoError(t, err)

	return out
}

func member(id string) []driver.PrincipalValue { return []driver.PrincipalValue{{Value: id}} }

func TestPrincipalsPerWorkspace(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	one, two := workspaceIn(t, m, "one", "eastus"), workspaceIn(t, m, "two", "eastus")

	for kind, p := range map[driver.PrincipalKind]driver.Principal{
		driver.PrincipalUser:             {Kind: driver.PrincipalUser, UserName: "ada@example.com"},
		driver.PrincipalGroup:            {Kind: driver.PrincipalGroup, DisplayName: "engineers"},
		driver.PrincipalServicePrincipal: {Kind: driver.PrincipalServicePrincipal, DisplayName: "ci", ApplicationID: "app"},
	} {
		t.Run(string(kind), func(t *testing.T) {
			made := newPrincipal(t, m, one, p)

			_, err := m.GetPrincipal(ctx, two, kind, made.ID)
			assertEqual(t, true, errors.IsNotFound(err))

			list, err := m.ListPrincipals(ctx, two, kind)
			requireNoError(t, err)
			assertEqual(t, 0, len(list))

			// The name is taken in this workspace only.
			_, err = m.CreatePrincipal(ctx, one, p)
			assertEqual(t, true, errors.IsAlreadyExists(err))
			newPrincipal(t, m, two, p)
		})
	}

	requireNoError(t, m.DeleteWorkspace(ctx, validConfig().ResourceGroup, "one"))
	assertEqual(t, 3, m.principals.Len())
}

func TestCreatePrincipalNeedsName(t *testing.T) {
	m := newTestMock()

	for _, kind := range []driver.PrincipalKind{driver.PrincipalUser, driver.PrincipalGroup} {
		_, err := m.CreatePrincipal(context.Background(), "", driver.Principal{Kind: kind})
		assertEqual(t, true, errors.IsInvalidArgument(err))
	}

	sp := newPrincipal(t, m, "", driver.Principal{Kind: driver.PrincipalServicePrincipal, DisplayName: "ci"})
	assertEqual(t, 36, len(sp.ApplicationID))
}

func TestGroupMembership(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	ada := newPrincipal(t, m, "", driver.Principal{Kind: driver.PrincipalUser, UserName: "ada@example.com"})
	g := newPrincipal(t, m, "", driver.Principal{Kind: driver.PrincipalGroup, DisplayName: "engineers"})

	patch := func(op driver.PrincipalOp, values []driver.PrincipalValue) *driver.Principal {
		t.Helper()

		out, err := m.PatchPrincipal(ctx, "", driver.PrincipalGroup, g.ID, []driver.PrincipalChange{
			{Op: op, Attribute: "members", Values: values},
		})
		requireNoError(t, err)

		return out
	}

	got := patch(driver.PrincipalAdd, member(ada.ID))
	assertEqual(t, 1, len(got.Members))
	assertEqual(t, driver.PrincipalValue{Value: ada.ID, Display: "ada@example.com", Kind: driver.PrincipalUser}, got.Members[0])
	assertEqual(t, 1, len(patch(driver.PrincipalAdd, member(ada.ID)).Members))

	ada, err := m.GetPrincipal(ctx, "", driver.PrincipalUser, ada.ID)
	requireNoError(t, err)
	assertEqual(t, 1, len(ada.Groups))
	assertEqual(t, "engineers", ada.Groups[0].Display)

	assertEqual(t, 0, len(patch(driver.PrincipalRemove, member(ada.ID)).Members))
	assertEqual(t, 1, len(patch(driver.PrincipalReplace, member(ada.ID)).Members))
	assertEqual(t, 0, len(patch(driver.PrincipalRemove, nil).Members))
	patch(driver.PrincipalAdd, member(ada.ID))

	// A deleted user leaves its groups.
	requireNoError(t, m.DeletePrincipal(ctx, "", driver.PrincipalUser, ada.ID))

	g, err = m.GetPrincipal(ctx, "", driver.PrincipalGroup, g.ID)
	requireNoError(t, err)
	assertEqual(t, 0, len(g.Members))
}

func TestPatchPrincipalAttributes(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	u := newPrincipal(t, m, "", driver.Principal{Kind: driver.PrincipalUser, UserName: "ada@example.com", Active: true})

	got, err := m.PatchPrincipal(ctx, "", u.Kind, u.ID, []driver.PrincipalChange{
		{Op: driver.PrincipalReplace, Attribute: "displayName", Text: "Ada"},
		{Op: driver.PrincipalReplace, Attribute: "active", Text: "false"},
		{Op: driver.PrincipalAdd, Attribute: "name.givenName", Text: "Ada"},
		{Op: driver.PrincipalAdd, Attribute: "name.familyName", Text: "L"},
		{Op: driver.PrincipalAdd, Attribute: "externalId", Text: "x"},
		{Op: driver.PrincipalAdd, Attribute: "emails", Values: member("ada@example.com")},
		{Op: driver.PrincipalAdd, Attribute: "roles", Values: member("r")},
		{Op: driver.PrincipalAdd, Attribute: "entitlements", Values: []driver.PrincipalValue{{Value: "allow-cluster-create"}, {}}},
	})
	requireNoError(t, err)
	assertEqual(t, "Ada", got.DisplayName)
	assertEqual(t, false, got.Active)
	assertEqual(t, "Ada L", got.GivenName+" "+got.FamilyName)
	assertEqual(t, "x", got.ExternalID)

	got, err = m.GetPrincipal(ctx, "", u.Kind, u.ID)
	requireNoError(t, err)
	assertEqual(t, 1, len(got.Entitlements))

	// One bad change undoes all.
	for _, bad := range []driver.PrincipalChange{
		{Op: driver.PrincipalAdd, Attribute: "members", Values: member("1")},
		{Op: driver.PrincipalAdd, Attribute: "color", Text: "red"},
		{Op: driver.PrincipalRemove, Attribute: "userName"},
	} {
		_, err = m.PatchPrincipal(ctx, "", u.Kind, u.ID, []driver.PrincipalChange{
			{Op: driver.PrincipalReplace, Attribute: "displayName", Text: "lost"}, bad,
		})
		assertEqual(t, true, errors.IsInvalidArgument(err))
	}

	got, err = m.GetPrincipal(ctx, "", u.Kind, u.ID)
	requireNoError(t, err)
	assertEqual(t, "Ada", got.DisplayName)
}

func TestReplacePrincipal(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	sp := newPrincipal(t, m, "", driver.Principal{
		Kind: driver.PrincipalServicePrincipal, DisplayName: "ci", Active: true, Entitlements: member("allow-cluster-create"),
	})

	got, err := m.ReplacePrincipal(ctx, "", driver.Principal{Kind: sp.Kind, ID: sp.ID, DisplayName: "ci2"})
	requireNoError(t, err)
	assertEqual(t, "ci2", got.DisplayName)
	assertEqual(t, sp.ApplicationID, got.ApplicationID)
	assertEqual(t, 0, len(got.Entitlements))

	_, err = m.ReplacePrincipal(ctx, "", driver.Principal{Kind: driver.PrincipalUser, ID: sp.ID, UserName: "u"})
	assertEqual(t, true, errors.IsNotFound(err))

	_, err = m.ReplacePrincipal(ctx, "1", driver.Principal{Kind: sp.Kind, ID: sp.ID})
	assertEqual(t, true, errors.IsNotFound(err))
}

// TestPrincipalsSurviveRestore restores users with ids of one and two digits
// and creates another, whose id must be new.
func TestPrincipalsSurviveRestore(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	for i := range 11 {
		newPrincipal(t, m, "", driver.Principal{Kind: driver.PrincipalUser, UserName: fmt.Sprintf("u%d", i)})
	}

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := newTestMock()
	requireNoError(t, restored.Restore(ctx, seg))

	made := newPrincipal(t, restored, "", driver.Principal{Kind: driver.PrincipalUser, UserName: "u11"})
	assertEqual(t, "12", made.ID)

	list, err := restored.ListPrincipals(ctx, "", driver.PrincipalUser)
	requireNoError(t, err)
	assertEqual(t, 12, len(list))

	for i := range list {
		assertEqual(t, fmt.Sprintf("u%d", i), list[i].UserName)
	}
}

// TestPrincipalsConcurrent adds members to one group from many requests. Run
// with -race.
func TestPrincipalsConcurrent(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	g := newPrincipal(t, m, "", driver.Principal{Kind: driver.PrincipalGroup, DisplayName: "g"})

	var wg sync.WaitGroup

	for i := range 16 {
		wg.Go(func() {
			u, err := m.CreatePrincipal(ctx, "", driver.Principal{Kind: driver.PrincipalUser, UserName: fmt.Sprintf("u%d", i)})
			if err != nil {
				t.Error(err)

				return
			}

			if _, err := m.PatchPrincipal(ctx, "", driver.PrincipalGroup, g.ID, []driver.PrincipalChange{
				{Op: driver.PrincipalAdd, Attribute: "members", Values: member(u.ID)},
			}); err != nil {
				t.Error(err)
			}

			if _, err := m.ListPrincipals(ctx, "", driver.PrincipalUser); err != nil {
				t.Error(err)
			}
		})
	}

	wg.Wait()

	g, err := m.GetPrincipal(ctx, "", driver.PrincipalGroup, g.ID)
	requireNoError(t, err)
	assertEqual(t, 16, len(g.Members))
}
