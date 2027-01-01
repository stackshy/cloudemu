package eventarc

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	eaprov "github.com/stackshy/cloudemu/v2/providers/gcp/eventarc"
	crdriver "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	wfdriver "github.com/stackshy/cloudemu/v2/services/workflows/driver"
)

// FunctionResolver checks whether a Cloud Function destination exists, so
// Create/Patch can reject a trigger before it is stored as a dead route.
// sdrv.Serverless satisfies this via GetFunction.
type FunctionResolver interface {
	GetFunction(ctx context.Context, name string) (*sdrv.FunctionInfo, error)
}

// CloudRunResolver is the Cloud Run analog of FunctionResolver.
// crdriver.CloudRun satisfies this via GetService.
type CloudRunResolver interface {
	GetService(ctx context.Context, name string) (*crdriver.Service, error)
	OwnsService(project, location, id string) bool
}

// WorkflowResolver checks whether a Workflows destination exists.
// wfdriver.Workflows satisfies this via GetWorkflow.
type WorkflowResolver interface {
	GetWorkflow(ctx context.Context, project, location, id string) (*wfdriver.Resource, error)
}

// validateDestination checks that dest of a trigger in project names an
// existing Cloud Run service, Cloud Function or workflow, as Eventarc does when a trigger is created or
// updated. A resolver left unwired (a standalone package server without the
// peer service) skips its half of the check.
func (h *Handler) validateDestination(ctx context.Context, project string, dest *destinationJSON) error {
	switch {
	case dest.CloudFunction != "":
		if h.functions == nil {
			return nil
		}

		name := lastSegment(dest.CloudFunction)

		if _, err := h.functions.GetFunction(ctx, name); err != nil {
			return cerrors.Newf(cerrors.NotFound, "destination cloud function %q not found", dest.CloudFunction)
		}
	case dest.CloudRun != nil && dest.CloudRun.Service != "":
		if h.cloudRun == nil {
			return nil
		}

		region, service := dest.CloudRun.Region, dest.CloudRun.Service

		// A service made without a region answers a trigger of any region.
		_, err := h.cloudRun.GetService(ctx, eaprov.CloudRunServiceName(project, region, service))
		if err != nil && !h.cloudRun.OwnsService(project, region, service) {
			return cerrors.Newf(cerrors.NotFound, "destination cloud run service %q not found", dest.CloudRun.Service)
		}
	case dest.Workflow != "":
		return h.validateWorkflow(ctx, dest.Workflow)
	}

	return nil
}

func (h *Handler) validateWorkflow(ctx context.Context, name string) error {
	if h.workflows == nil {
		return nil
	}

	// projects/{p}/locations/{l}/workflows/{id}, which the provider has checked.
	parts := strings.Split(name, "/")

	if _, err := h.workflows.GetWorkflow(ctx, parts[1], parts[3], parts[5]); err != nil {
		return cerrors.Newf(cerrors.NotFound, "destination workflow %q not found", name)
	}

	return nil
}

// lastSegment returns the trailing path segment of a resource name (or the
// input itself when it has no "/"). Mirrors providers/gcp/eventarc's helper
// of the same name. The two packages can't share it (provider must not
// import server).
func lastSegment(name string) string {
	trimmed := strings.TrimRight(name, "/")
	if i := strings.LastIndex(trimmed, "/"); i >= 0 {
		return trimmed[i+1:]
	}

	return trimmed
}
