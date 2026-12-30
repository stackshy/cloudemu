//go:build unix

package main

import (
	"fmt"
	"testing"

	"github.com/databricks/databricks-sdk-go/service/pipelines"
	dbserving "github.com/databricks/databricks-sdk-go/service/serving"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// dbxPipelineScope is S37 across workspaces: a pipeline of one workspace is
// not in another.
func dbxPipelineScope(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	one, two, err := dbxPair(ctx, inst, "s37")
	if err != nil {
		return err
	}

	made, err := one.Pipelines.Create(ctx, pipelines.CreatePipeline{Name: "s37"})
	if err != nil {
		return fmt.Errorf("create a pipeline: %w", err)
	}

	list, err := two.Pipelines.ListPipelinesAll(ctx, pipelines.ListPipelinesRequest{})

	return dbxHidden("pipeline", len(list), err, func() error {
		_, err := two.Pipelines.GetByPipelineId(ctx, made.PipelineId)
		return err
	})
}

// dbxServingScope is S38 across workspaces: a serving endpoint of one
// workspace is not in another, which can have one of the same name.
func dbxServingScope(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	one, two, err := dbxPair(ctx, inst, "s38")
	if err != nil {
		return err
	}

	if _, err := one.ServingEndpoints.Create(ctx, dbserving.CreateServingEndpoint{Name: "s38", Config: dbxServingConfig()}); err != nil {
		return fmt.Errorf("create a serving endpoint: %w", err)
	}

	list, err := two.ServingEndpoints.ListAll(ctx)
	if err := dbxHidden("serving endpoint", len(list), err, func() error {
		_, err := two.ServingEndpoints.GetByName(ctx, "s38")
		return err
	}); err != nil {
		return err
	}

	if _, err := two.ServingEndpoints.Create(ctx, dbserving.CreateServingEndpoint{Name: "s38", Config: dbxServingConfig()}); err != nil {
		return fmt.Errorf("create the same endpoint in the other workspace: %w", err)
	}

	return nil
}
