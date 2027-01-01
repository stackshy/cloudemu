package cloudrun

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

// targetFn finds the resource an IAM call addresses by full name and returns the
// name its policy is stored under. It returns the driver's NotFound error for a
// missing resource, so IAM verbs 404 like real GCP.
type targetFn func(r *http.Request, name string) (key string, err error)

// serveIam routes the IAM verbs (getIamPolicy / setIamPolicy /
// testIamPermissions) for a job or service through the shared resource IAM
// store, so etags follow the real read-modify-write contract. CloudEmu does
// not enforce IAM.
func (h *Handler) serveIam(w http.ResponseWriter, r *http.Request, p *crPath, name string, target targetFn) {
	key, err := target(r, name)
	if err != nil {
		// testIamPermissions on a missing resource answers an empty permission
		// set rather than NOT_FOUND (gcloud calls it before creating).
		if p.action == actionTestIamPerms && cerrors.IsNotFound(err) {
			writeJSON(w, http.StatusOK, map[string]any{})
			return
		}

		writeErr(w, err)
		return
	}

	gcpiam.Serve(w, r, p.action, key, h.iam)
}

// forgetService drops the IAM policy of a deleted service, so a new service of
// the same name does not inherit it. A dry run deletes neither.
func (h *Handler) forgetService(ctx context.Context, s *driver.Service, dryRun bool) {
	if !dryRun {
		gcpiam.DeletePolicies(ctx, h.iam, serviceIAMKey(s))
	}
}

// forgetJob is forgetService for a job.
func (h *Handler) forgetJob(ctx context.Context, j *driver.Job, dryRun bool) {
	if !dryRun {
		gcpiam.DeletePolicies(ctx, h.iam, jobIAMKey(j))
	}
}

func serviceIAMKey(s *driver.Service) string {
	return (&crPath{project: s.Project, location: s.Location}).serviceName(s.Name)
}

func jobIAMKey(j *driver.Job) string {
	return (&crPath{project: j.Project, location: j.Location}).jobName(j.Name)
}
