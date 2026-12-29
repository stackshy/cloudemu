package iam_test

import (
	"context"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/authorization/armauthorization/v3"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestSDKAzureIAMRoleDefinitionPreservesCreatedOn confirms that updating a role
// definition (a second PUT to the same id) preserves the original createdOn
// while advancing updatedOn: the real-Azure timestamp contract. A regression
// here (resetting createdOn on every PUT) would surface immediately.
func TestSDKAzureIAMRoleDefinitionPreservesCreatedOn(t *testing.T) {
	roleDefs, _ := newSDKClients(t)
	ctx := context.Background()

	const roleID = "77777777-8888-9999-aaaa-bbbbbbbbbbbb"

	def := armauthorization.RoleDefinition{
		Properties: &armauthorization.RoleDefinitionProperties{
			RoleName: to.Ptr("v1"),
			RoleType: to.Ptr("CustomRole"),
		},
	}

	created, err := roleDefs.CreateOrUpdate(ctx, testScope, roleID, def, nil)
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if created.Properties == nil || created.Properties.CreatedOn == nil {
		t.Fatalf("create did not return createdOn: %+v", created.Properties)
	}

	firstCreatedOn := *created.Properties.CreatedOn

	def.Properties.RoleName = to.Ptr("v2")

	updated, err := roleDefs.CreateOrUpdate(ctx, testScope, roleID, def, nil)
	if err != nil {
		t.Fatalf("update: %v", err)
	}

	if updated.Properties == nil || updated.Properties.CreatedOn == nil {
		t.Fatalf("update did not return createdOn: %+v", updated.Properties)
	}

	if !updated.Properties.CreatedOn.Equal(firstCreatedOn) {
		t.Fatalf("createdOn changed on update: first %v, after update %v",
			firstCreatedOn, *updated.Properties.CreatedOn)
	}
}

// TestRoleDefinitionTimeFollowsClock: createdOn and updatedOn are the provider
// clock's write times; an update an hour later moves only updatedOn.
func TestRoleDefinitionTimeFollowsClock(t *testing.T) {
	start := time.Date(2021, 4, 5, 6, 7, 8, 0, time.UTC)
	fc := config.NewFakeClock(start)
	cloudP := cloudemu.NewAzure(config.WithClock(fc))
	cf, _ := newClientFactoryFor(t, azureserver.New(azureserver.Drivers{IAM: cloudP.IAM}))
	roleDefs := cf.NewRoleDefinitionsClient()
	ctx := context.Background()

	const roleID = "12121212-3434-5656-7878-909090909090"

	def := armauthorization.RoleDefinition{Properties: &armauthorization.RoleDefinitionProperties{
		RoleName: to.Ptr("clocked"), RoleType: to.Ptr("CustomRole"),
	}}

	created, err := roleDefs.CreateOrUpdate(ctx, testScope, roleID, def, nil)
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if !created.Properties.CreatedOn.Equal(start) || !created.Properties.UpdatedOn.Equal(start) {
		t.Fatalf("create times = %v / %v, want %v", created.Properties.CreatedOn, created.Properties.UpdatedOn, start)
	}

	fc.Advance(time.Hour)

	def.Properties.RoleName = to.Ptr("clocked-v2")
	if _, err = roleDefs.CreateOrUpdate(ctx, testScope, roleID, def, nil); err != nil {
		t.Fatalf("update: %v", err)
	}

	got, err := roleDefs.Get(ctx, testScope, roleID, nil)
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if !got.Properties.CreatedOn.Equal(start) {
		t.Fatalf("createdOn after update = %v, want %v", got.Properties.CreatedOn, start)
	}

	if want := start.Add(time.Hour); !got.Properties.UpdatedOn.Equal(want) {
		t.Fatalf("updatedOn after update = %v, want %v", got.Properties.UpdatedOn, want)
	}
}
