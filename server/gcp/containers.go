package gcp

import (
	"context"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	crmdriver "github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	pubsubService = "pubsub"
	crmService    = "cloudresourcemanager"
)

// containerChecker refuses a call in a project that does not exist or is
// pending deletion, before any service looks at the resource.
type containerChecker struct {
	projects scope.Containers // nil accepts every project id
}

func newContainerChecker(d *Drivers) containerChecker {
	projects, _ := d.ResourceManager.(scope.Containers)

	return containerChecker{projects: projects}
}

// Check implements server.ContainerChecker.
func (k containerChecker) Check(ctx context.Context, c *server.Call) error {
	project := c.Scope.Project
	if k.projects == nil || project == "" || project == "-" || project == "_" || answersForProject(c.Resource) {
		return nil
	}

	err := crmdriver.CheckProject(ctx, k.projects, project)
	if err == nil {
		return nil
	}

	return projectError(auditService(c.Handler, c.Resource), project, k.number(ctx, project), err)
}

// answersForProject reports whether path is a Resource Manager call that answers
// for a missing or deleted project itself, such as get and undelete.
func answersForProject(path string) bool {
	segs := pathSegments(path)
	_, rest, ok := pathProject(segs)

	return ok && len(rest) == 0 && segs[0] != computeService && !isPolicyVerb(customVerb(path))
}

func pathSegments(path string) []string { return strings.Split(strings.Trim(path, "/"), "/") }

// pathProject splits the segments of an API path at projects/{p}, which follows
// the version: "/v1/projects/{p}/topics", "/compute/v1/projects/{p}/zones". An
// object name that holds "projects" is not one.
func pathProject(segs []string) (project string, rest []string, ok bool) {
	i := slices.Index(segs, projectsSegment)
	if i < 1 || i+1 >= len(segs) || !isAPIVersion(segs[i-1]) {
		return "", nil, false
	}

	project, rest = segs[i+1], segs[i+2:]
	// "{p}:{verb}" ends a Resource Manager path. A domain-scoped project id
	// ("example.com:id") has a dot before its colon.
	if name, _, found := strings.Cut(project, ":"); found && len(rest) == 0 && !strings.Contains(name, ".") {
		project = name
	}

	return project, rest, project != ""
}

func isAPIVersion(seg string) bool {
	return seg == "beta" || seg == "alpha" || (len(seg) > 1 && seg[0] == 'v' && seg[1] >= '0' && seg[1] <= '9')
}

// isPolicyVerb reports whether a verb on a project works on its IAM policy,
// which only an active project has.
func isPolicyVerb(verb string) bool {
	return verb == "getIamPolicy" || verb == "setIamPolicy" || verb == "testIamPermissions"
}

// number is the number of project, or its id when it does not exist.
func (k containerChecker) number(ctx context.Context, project string) string {
	if crm, ok := k.projects.(crmdriver.ResourceManager); ok {
		if p, err := crm.GetProject(ctx, project); err == nil {
			return p.Number
		}
	}

	return project
}

// projectError is the refusal of a project as the API of service words it. The
// codec of the route writes it.
//
//   - Compute Engine: 404 notFound
//     https://cloud.google.com/compute/docs/reference/rest/v1/errors
//   - Cloud Storage: 400 invalid
//     https://cloud.google.com/storage/docs/json_api/v1/status-codes
//   - Pub/Sub: 404 NOT_FOUND
//     https://cloud.google.com/pubsub/docs/reference/error-codes
//   - every other API: 403 PERMISSION_DENIED, which does not tell a missing
//     project from one the caller may not see, with an ErrorInfo
//     https://cloud.google.com/iam/docs/permission-error-messages
//
// A project pending deletion is a 403 for every API but Pub/Sub, whose 404 covers
// it.
func projectError(service, project, number string, err error) error {
	if cerrors.ReasonOf(err) == crmdriver.ReasonProjectPendingDeletion && service != pubsubService {
		return projectDenied(service, project, "Project #"+number+" has been deleted.")
	}

	switch service {
	case computeService:
		return cerrors.New(cerrors.NotFound, "The resource 'projects/"+project+"' was not found")
	case storageService:
		return cerrors.New(cerrors.InvalidArgument, "Unknown project id: "+project)
	case pubsubService:
		return cerrors.New(cerrors.NotFound, "Requested project not found or user does not have access to it (project="+
			project+"). Make sure to specify the unique project identifier and not the Google Cloud Console display name.")
	case crmService:
		return cerrors.New(cerrors.PermissionDenied, "The caller does not have permission")
	default:
		return projectDenied(service, project, "Permission denied on resource project "+project+".")
	}
}

func projectDenied(service, project, msg string) error {
	return cerrors.New(cerrors.PermissionDenied, msg).WithDetails(gcprest.DeniedConsumer{Project: project, Service: service})
}
