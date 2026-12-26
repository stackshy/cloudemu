package cloudfunctions

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	rundrv "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

// A 2nd gen function is a Cloud Run service that Cloud Functions builds and
// manages. The service is named after the function and serviceConfig reports
// its name, uri and latest revision.

const (
	labelManagedBy   = "goog-managed-by"
	managedByFuncs   = "cloudfunctions"
	runIngressAll    = "INGRESS_TRAFFIC_ALL"
	runIngressVPC    = "INGRESS_TRAFFIC_INTERNAL_ONLY"
	runIngressLB     = "INGRESS_TRAFFIC_INTERNAL_LOAD_BALANCER"
	ingressInternal  = "ALLOW_INTERNAL_ONLY"
	ingressGCLB      = "ALLOW_INTERNAL_AND_GCLB"
	gcfArtifactsRepo = "gcf-artifacts"
)

// RunServices is the part of Cloud Run a 2nd gen deploy needs.
type RunServices interface {
	CreateService(ctx context.Context, cfg rundrv.ServiceConfig) (*rundrv.Service, error)
	UpdateService(ctx context.Context, cfg rundrv.ServiceConfig) (*rundrv.Service, error)
	GetService(ctx context.Context, name string) (*rundrv.Service, error)
	DeleteService(ctx context.Context, name string) error
}

// SetRunServices makes gen2 deploys create, update and delete the Cloud Run
// service behind each function.
func (h *Handler) SetRunServices(r RunServices) { h.run = r }

// runServiceID is the Cloud Run service name of a function: service names are
// lowercase and take no underscores.
func runServiceID(function string) string {
	return strings.ReplaceAll(strings.ToLower(function), "_", "-")
}

// backingService is what Cloud Run holds under a function's service name.
type backingService struct {
	// svc is nil when the name is free.
	svc *rundrv.Service
	// owned reports the service Cloud Functions deployed for this function.
	owned bool
	// elsewhere reports a service of the same name in another region or
	// project.
	elsewhere bool
}

// lookupRunService finds the service of p's name and decides whose it is. Only
// an owned service is ever updated or deleted.
func (h *Handler) lookupRunService(ctx context.Context, p v2Path) (backingService, error) {
	svc, err := h.run.GetService(ctx, runServiceID(p.name))
	if cerrors.IsNotFound(err) {
		return backingService{}, nil
	}

	if err != nil {
		return backingService{}, err
	}

	here := svc.Location == p.location && (svc.Project == "" || svc.Project == p.project)
	owned := here && svc.Annotations[rundrv.AnnotationFunctionID] == p.name

	return backingService{svc: svc, owned: owned, elsewhere: !here}, nil
}

// deployRunService creates or redeploys the service of a function and records
// it on fn. A service the function already owns, left over from an earlier
// deploy, is adopted. Another owner's service of the same name in the same
// region fails the deploy untouched.
//
// Real service names are unique per region, but Cloud Run here keys them by
// name alone, so a same-named service in another region fails the deploy too:
// the function must not resolve to it.
func (h *Handler) deployRunService(ctx context.Context, p v2Path, fn *gen2Function) error {
	if h.run == nil {
		return nil
	}

	found, err := h.lookupRunService(ctx, p)
	if err != nil {
		return err
	}

	var svc *rundrv.Service

	switch {
	case found.svc == nil:
		svc, err = h.run.CreateService(ctx, runServiceConfig(p, fn))
	case found.owned:
		// The etag keeps a concurrent replacement of the service safe.
		fn.revisionSeq = max(fn.revisionSeq, int(found.svc.Generation)+1)
		cfg := runServiceConfig(p, fn)
		cfg.Etag = found.svc.Etag
		svc, err = h.run.UpdateService(ctx, cfg)
	default:
		return runNameTaken(p)
	}

	if cerrors.IsAlreadyExists(err) {
		return runNameTaken(p)
	}

	if err != nil {
		return err
	}

	bindRunService(p, fn, svc)

	return nil
}

func runNameTaken(p v2Path) error {
	return cerrors.Newf(cerrors.AlreadyExists,
		"Could not create Cloud Run service %s. A Cloud Run service with this name already exists. "+
			"Please redeploy the function with a different name.", runServiceID(p.name))
}

// deleteRunService removes the service of a deleted function and its IAM
// bindings, leaving alone a same-named service the function does not own.
func (h *Handler) deleteRunService(ctx context.Context, p v2Path) error {
	if h.run == nil {
		return nil
	}

	found, err := h.lookupRunService(ctx, p)
	if err != nil || (found.svc != nil && !found.owned && !found.elsewhere) {
		return err
	}

	id := runServiceID(p.name)

	if found.owned {
		if err := h.run.DeleteService(ctx, id); err != nil {
			return err
		}
	}

	gcpiam.DeletePolicies(ctx, h.iam, "projects/"+p.project+"/locations/"+p.location+"/services/"+id)

	return nil
}

// writeDeployErr reports a failed Cloud Run deploy. A precondition failure,
// such as a concurrent change to the service, is a 400 like other Google APIs.
func writeDeployErr(w http.ResponseWriter, err error) {
	if cerrors.IsFailedPrecondition(err) {
		writeError(w, http.StatusBadRequest, "FAILED_PRECONDITION", cerrors.Message(err))
		return
	}

	writeErr(w, err)
}

func bindRunService(p v2Path, fn *gen2Function, svc *rundrv.Service) {
	sc := fn.ServiceConfig
	sc.Service = "projects/" + p.project + "/locations/" + p.location + "/services/" + svc.Name
	sc.Revision = lastSegment(svc.LatestReadyRevision)
	sc.URI = svc.URI
	fn.URL = svc.URI
}

// runServiceConfig translates a function into the service Cloud Functions
// deploys for it. The image tag carries the deploy generation, so every
// redeploy cuts a new revision.
func runServiceConfig(p v2Path, fn *gen2Function) rundrv.ServiceConfig {
	sc := fn.ServiceConfig
	id := runServiceID(p.name)
	image := p.location + "-docker.pkg.dev/" + p.project + "/" + gcfArtifactsRepo + "/" + id +
		":version_" + strconv.Itoa(fn.revisionSeq)

	labels := maps.Clone(fn.Labels)
	if labels == nil {
		labels = map[string]string{}
	}

	labels[labelManagedBy] = managedByFuncs

	return rundrv.ServiceConfig{
		Name:     id,
		Location: p.location,
		Project:  p.project,
		Ingress:  runIngress(sc.IngressSettings),
		Containers: []rundrv.Container{{
			Image: image,
			Env:   runEnv(fn),
			Resources: &rundrv.ResourceRequirements{
				Limits: map[string]string{"cpu": sc.AvailableCPU, "memory": sc.AvailableMemory},
			},
		}},
		ServiceAccount:                sc.ServiceAccountEmail,
		Timeout:                       strconv.Itoa(sc.TimeoutSeconds) + "s",
		MaxInstanceRequestConcurrency: sc.MaxInstanceRequestConcurrency,
		Scaling: &rundrv.ServiceScaling{
			MinInstanceCount: sc.MinInstanceCount,
			MaxInstanceCount: sc.MaxInstanceCount,
		},
		Labels:      labels,
		Annotations: map[string]string{rundrv.AnnotationFunctionID: p.name},

		FunctionDeploy: true,
	}
}

func runEnv(fn *gen2Function) []rundrv.EnvVar {
	sc := fn.ServiceConfig
	env := make([]rundrv.EnvVar, 0, len(sc.EnvironmentVariables)+len(sc.SecretEnvironmentVariables))

	for _, k := range slices.Sorted(maps.Keys(sc.EnvironmentVariables)) {
		env = append(env, rundrv.EnvVar{Name: k, Value: sc.EnvironmentVariables[k]})
	}

	for _, s := range sc.SecretEnvironmentVariables {
		env = append(env, rundrv.EnvVar{Name: s.Key, Secret: s.Secret, SecretVersion: s.Version})
	}

	return env
}

func runIngress(setting string) string {
	switch setting {
	case ingressInternal:
		return runIngressVPC
	case ingressGCLB:
		return runIngressLB
	}

	return runIngressAll
}
