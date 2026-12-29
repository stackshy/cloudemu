package identity

import (
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// An update edits a clone of the stored record, so a concurrent reader never
// sees it half written; a torn read of p.parsed during Evaluate would
// misevaluate authorization.

const raceGoroutines = 16

const readBucketsInDev = "Allow group Admins to read buckets in compartment dev"

func TestPolicyUpdateConcurrentWithEvaluate(t *testing.T) {
	t.Parallel()

	m := newMock(t)
	ctx := t.Context()
	dev := newCompartment(t, m, tenancy, devName)

	pol, err := m.CreateStatementPolicy(ctx, &driver.OCIPolicySpec{
		CompartmentID: tenancy, Name: "admins", Statements: []string{manageAllInDev},
	})
	require.NoError(t, err)

	var wg sync.WaitGroup

	for i := range raceGoroutines {
		wg.Add(3)

		go func() {
			defer wg.Done()

			text := manageAllInDev
			if i%2 == 1 {
				text = readBucketsInDev
			}

			if _, err := m.UpdateStatementPolicy(ctx, pol.ID, driver.OCIPolicyUpdate{
				Statements: []string{text},
			}); err != nil {
				t.Errorf("UpdateStatementPolicy: %v", err)
			}
		}()

		go func() {
			defer wg.Done()

			if _, err := m.Evaluate(ctx, &driver.OCIAccessRequest{
				Groups:        []string{adminName},
				Verb:          verbRead,
				ResourceType:  "buckets",
				CompartmentID: dev,
			}); err != nil {
				t.Errorf("Evaluate: %v", err)
			}
		}()

		go func() {
			defer wg.Done()

			if _, err := m.ListPolicyVersions(ctx, pol.ID); err != nil {
				t.Errorf("ListPolicyVersions: %v", err)
			}
		}()
	}

	wg.Wait()
}

func TestPolicyVersionWritesConcurrentWithReads(t *testing.T) {
	t.Parallel()

	m := newMock(t)
	ctx := t.Context()

	pol, err := m.CreateStatementPolicy(ctx, &driver.OCIPolicySpec{
		CompartmentID: tenancy, Name: "admins", Statements: []string{manageAllInDev},
	})
	require.NoError(t, err)

	var wg sync.WaitGroup

	for range raceGoroutines {
		wg.Add(2)

		go func() {
			defer wg.Done()

			if _, err := m.CreatePolicyVersion(ctx, driver.PolicyVersionConfig{
				PolicyARN: pol.ID, PolicyDocument: readBucketsInDev, SetAsDefault: true,
			}); err != nil {
				t.Errorf("CreatePolicyVersion: %v", err)
			}
		}()

		go func() {
			defer wg.Done()

			if _, err := m.GetPolicy(ctx, pol.ID); err != nil {
				t.Errorf("GetPolicy: %v", err)
			}
		}()
	}

	wg.Wait()
}

func TestPrincipalAndCompartmentUpdatesConcurrentWithReads(t *testing.T) {
	t.Parallel()

	m := newMock(t)
	ctx := t.Context()
	dev := newCompartment(t, m, tenancy, devName)

	user, err := m.CreateOCIUser(ctx, driver.OCIPrincipalSpec{CompartmentID: dev, Name: "alice"})
	require.NoError(t, err)

	var wg sync.WaitGroup

	for i := range raceGoroutines {
		wg.Add(4)

		go func() {
			defer wg.Done()

			if _, err := m.UpdateOCIUser(ctx, user.ID, driver.OCIUpdate{
				Description:  "rev",
				FreeformTags: map[string]string{"env": devName},
			}); err != nil {
				t.Errorf("UpdateOCIUser: %v", err)
			}
		}()

		go func() {
			defer wg.Done()

			if _, err := m.ListOCIUsers(ctx, dev); err != nil {
				t.Errorf("ListOCIUsers: %v", err)
			}
		}()

		go func() {
			defer wg.Done()

			name := devName
			if i%2 == 1 {
				name = "development"
			}

			if _, err := m.UpdateCompartment(ctx, dev, driver.OCIUpdate{Name: name}); err != nil {
				t.Errorf("UpdateCompartment: %v", err)
			}
		}()

		go func() {
			defer wg.Done()

			if _, err := m.ListCompartments(ctx, tenancy, true); err != nil {
				t.Errorf("ListCompartments: %v", err)
			}
		}()
	}

	wg.Wait()
}

func TestDynamicGroupUpdatesConcurrentWithReads(t *testing.T) {
	t.Parallel()

	m := newMock(t)
	ctx := t.Context()
	dg := newDynamicGroup(t, m)

	var wg sync.WaitGroup

	for i := range raceGoroutines {
		wg.Add(3)

		go func() {
			defer wg.Done()

			rule := fleetRule
			if i%2 == 1 {
				rule = "ANY {resource.type = 'fnfunc'}"
			}

			if _, err := m.UpdateOCIDynamicGroup(ctx, dg.ID, driver.OCIDynamicGroupUpdate{
				MatchingRule: &rule,
				FreeformTags: map[string]string{"env": devName},
			}); err != nil {
				t.Errorf("UpdateOCIDynamicGroup: %v", err)
			}
		}()

		go func() {
			defer wg.Done()

			if _, err := m.ListOCIDynamicGroups(ctx, tenancy); err != nil {
				t.Errorf("ListOCIDynamicGroups: %v", err)
			}
		}()

		go func() {
			defer wg.Done()

			if _, err := m.GetRole(ctx, fleetName); err != nil {
				t.Errorf("GetRole: %v", err)
			}
		}()
	}

	wg.Wait()
}

// TestConcurrentUpdatesAndSnapshots edits one user, compartment and policy from
// many goroutines while others save the state: every record a save writes is
// whole, and the last of each edit reads back.
func TestConcurrentUpdatesAndSnapshots(t *testing.T) {
	t.Parallel()

	m := newMock(t)
	ctx := t.Context()
	dev := newCompartment(t, m, tenancy, devName)

	user, err := m.CreateOCIUser(ctx, driver.OCIPrincipalSpec{CompartmentID: tenancy, Name: "alice"})
	require.NoError(t, err)

	pol, err := m.CreateStatementPolicy(ctx, &driver.OCIPolicySpec{
		CompartmentID: tenancy, Name: "admins", Statements: []string{manageAllInDev},
	})
	require.NoError(t, err)

	edit := func(desc string) error {
		tags := map[string]string{"by": desc}
		if _, err := m.UpdateOCIUser(ctx, user.ID, driver.OCIUpdate{Description: desc, FreeformTags: tags}); err != nil {
			return err
		}

		if _, err := m.UpdateCompartment(ctx, dev, driver.OCIUpdate{Description: desc, FreeformTags: tags}); err != nil {
			return err
		}

		_, err := m.UpdateStatementPolicy(ctx, pol.ID, driver.OCIPolicyUpdate{Description: desc, FreeformTags: tags})

		return err
	}

	var wg sync.WaitGroup

	for i := range raceGoroutines {
		wg.Add(2)

		go func() {
			defer wg.Done()

			if err := edit(fmt.Sprintf("edit %d", i)); err != nil {
				t.Errorf("edit: %v", err)
			}
		}()

		go func() {
			defer wg.Done()

			if _, err := m.Snapshot(ctx, snapshot.Options{}); err != nil {
				t.Errorf("Snapshot: %v", err)
			}

			got, err := m.GetOCIUser(ctx, user.ID)
			if err != nil {
				t.Errorf("GetOCIUser: %v", err)
				return
			}

			if got.Description != got.FreeformTags["by"] {
				t.Errorf("half an edit: description %q with tags %v", got.Description, got.FreeformTags)
			}
		}()
	}

	wg.Wait()

	require.NoError(t, edit("last"))

	got, err := m.GetStatementPolicy(ctx, pol.ID)
	require.NoError(t, err)
	require.Equal(t, "last", got.Description)
	require.Equal(t, []string{manageAllInDev}, got.Statements)
}
