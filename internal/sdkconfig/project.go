package sdkconfig

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	crm "google.golang.org/api/cloudresourcemanager/v3"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

const (
	projectStateActive = "ACTIVE"
	operationPoll      = 20 * time.Millisecond
)

// ErrProjectNotActive means the project exists but is not ACTIVE, for
// example DELETE_REQUESTED after a delete. Real GCP rejects resource calls in
// such a project, so a test must not use it.
var ErrProjectNotActive = errors.New("sdkconfig: GCP project is not ACTIVE")

// ErrOperationFailed means the project create operation finished with an
// error.
var ErrOperationFailed = errors.New("sdkconfig: GCP project create failed")

// EnsureGCPProject makes sure project id exists and is ACTIVE, creating it
// through Cloud Resource Manager v3 and polling the create operation. opts
// point at the GCP listener root (see GCP). An existing ACTIVE project is
// fine; a project in any other state, such as DELETE_REQUESTED, is an error
// naming that state. This is the one shared project helper every GCP test
// uses.
func EnsureGCPProject(ctx context.Context, opts []option.ClientOption, id string) error {
	svc, err := crm.NewService(ctx, opts...)
	if err != nil {
		return fmt.Errorf("sdkconfig: resource manager client: %w", err)
	}

	name := "projects/" + id

	p, err := svc.Projects.Get(name).Context(ctx).Do()

	switch {
	case err == nil:
		return checkActive(id, p)
	case !projectMissing(err):
		return fmt.Errorf("sdkconfig: get project %s: %w", id, err)
	}

	op, err := svc.Projects.Create(&crm.Project{ProjectId: id, DisplayName: id}).Context(ctx).Do()

	switch {
	case apiCode(err) == http.StatusConflict:
		// created by someone else in the meantime: check its state
	case err != nil:
		return fmt.Errorf("sdkconfig: create project %s: %w", id, err)
	default:
		if opErr := waitOperation(ctx, svc, op); opErr != nil {
			return fmt.Errorf("sdkconfig: create project %s: %w", id, opErr)
		}
	}

	p, err = svc.Projects.Get(name).Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("sdkconfig: get project %s after create: %w", id, err)
	}

	return checkActive(id, p)
}

func waitOperation(ctx context.Context, svc *crm.Service, op *crm.Operation) error {
	for !op.Done {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(operationPoll):
		}

		next, err := svc.Operations.Get(op.Name).Context(ctx).Do()
		if err != nil {
			return fmt.Errorf("poll %s: %w", op.Name, err)
		}

		op = next
	}

	if op.Error != nil {
		return fmt.Errorf("%w: %s (code %d)", ErrOperationFailed, op.Error.Message, op.Error.Code)
	}

	return nil
}

func checkActive(id string, p *crm.Project) error {
	if p.State != projectStateActive {
		return fmt.Errorf("%w: project %s is %s", ErrProjectNotActive, id, p.State)
	}

	return nil
}

// projectMissing reports a Get error that means the project does not exist.
// Real GCP answers 403 for a project the caller cannot see, which includes one
// that does not exist; the emulator answers 404.
func projectMissing(err error) bool {
	code := apiCode(err)

	return code == http.StatusNotFound || code == http.StatusForbidden
}

func apiCode(err error) int {
	var ge *googleapi.Error
	if errors.As(err, &ge) {
		return ge.Code
	}

	return 0
}
