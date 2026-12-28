package iam_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/authorization/armauthorization/v3"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// slowClock takes a few milliseconds to tell the time. The provider reads it
// inside every role write, so a write that is not one step leaves a window a
// reader hits.
type slowClock struct{ config.RealClock }

func (c slowClock) Now() time.Time {
	time.Sleep(3 * time.Millisecond)

	return c.RealClock.Now()
}

// TestRoleDefinitionUpdateNeverMissing reads a role definition in a loop
// while another client updates it: ARM replaces a definition in one step, so
// no Get answers 404 and no List leaves the role out.
func TestRoleDefinitionUpdateNeverMissing(t *testing.T) {
	cloudP := cloudemu.NewAzure(config.WithClock(slowClock{}))
	cf, _ := newClientFactoryFor(t, azureserver.New(azureserver.Drivers{IAM: cloudP.IAM}))
	roleDefs := cf.NewRoleDefinitionsClient()
	ctx := context.Background()

	const (
		roleID  = "a70a70a7-0000-0000-0000-000000000001"
		updates = 100
	)

	def := armauthorization.RoleDefinition{Properties: &armauthorization.RoleDefinitionProperties{
		RoleName: to.Ptr("always there"), RoleType: to.Ptr("CustomRole"),
		Permissions: []*armauthorization.Permission{{Actions: []*string{to.Ptr("*/read")}}},
	}}

	if _, err := roleDefs.CreateOrUpdate(ctx, testScope, roleID, def, nil); err != nil {
		t.Fatalf("create: %v", err)
	}

	done := make(chan error, 1)

	go func() {
		defer close(done)

		for i := range updates {
			upd := def
			props := *def.Properties
			props.Description = to.Ptr(fmt.Sprintf("update %d", i))
			upd.Properties = &props

			if _, err := roleDefs.CreateOrUpdate(ctx, testScope, roleID, upd, nil); err != nil {
				done <- fmt.Errorf("update %d: %w", i, err)

				return
			}
		}
	}()

	for reads := 0; ; reads++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}

			if reads == 0 {
				t.Fatal("the updates ended before the first read")
			}

			return
		default:
		}

		if _, err := roleDefs.Get(ctx, testScope, roleID, nil); err != nil {
			t.Fatalf("get during an update (read %d): %v", reads, err)
		}

		if names := listRoleNames(t, roleDefs, testScope); !names[roleID] {
			t.Fatalf("list during an update (read %d) leaves the role out", reads)
		}
	}
}
