package cloudfunctions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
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

	maxServiceIDLen      = 63
	scopedServiceHashLen = 4 // bytes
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

// scopedRunServiceID is the service name of a function whose own name is taken in
// another region or project: the name with a hash of the function's resource name.
func scopedRunServiceID(p v2Path) string {
	sum := sha256.Sum256([]byte(p.fullName()))
	suffix := "-" + hex.EncodeToString(sum[:scopedServiceHashLen])

	id := runServiceID(p.name)
	id = id[:min(len(id), maxServiceIDLen-len(suffix))]

	return strings.TrimRight(id, "-") + suffix
}

// backingService is what Cloud Run holds under a function's service name.
type backingService struct {
	id string
	// svc is nil when the name is free.
	svc *rundrv.Service
	// owned reports the service Cloud Functions deployed for this function.
	owned bool
}

// lookupRunService finds the service of a function, or the name a new one gets,
// and decides whose it is. Only an owned service is ever updated or deleted.
//
// Real service names are unique per region, but Cloud Run here keys them by name
// alone. When a service of another region or project has the function's name, the
// function gets a name of its own instead.
func (h *Handler) lookupRunService(ctx context.Context, p v2Path) (backingService, error) {
	scoped := scopedRunServiceID(p)

	svc, err := h.runService(ctx, scoped)
	if err != nil {
		return backingService{}, err
	}

	if svc != nil && ownsRunService(p, svc) {
		return backingService{id: scoped, svc: svc, owned: true}, nil
	}

	id := runServiceID(p.name)

	svc, err = h.runService(ctx, id)
	if err != nil {
		return backingService{}, err
	}

	if svc != nil && !inScope(p, svc) {
		return backingService{id: scoped}, nil
	}

	return backingService{id: id, svc: svc, owned: svc != nil && ownsRunService(p, svc)}, nil
}

// runService returns the service named id, nil when there is none.
func (h *Handler) runService(ctx context.Context, id string) (*rundrv.Service, error) {
	svc, err := h.run.GetService(ctx, id)
	if cerrors.IsNotFound(err) {
		return nil, nil
	}

	return svc, err
}

func inScope(p v2Path, svc *rundrv.Service) bool {
	return svc.Location == p.location && (svc.Project == "" || svc.Project == p.project)
}

func ownsRunService(p v2Path, svc *rundrv.Service) bool {
	return inScope(p, svc) && svc.Annotations[rundrv.AnnotationFunctionID] == p.name
}

// deployRunService creates or redeploys the service of a function and records
// it on fn. A service the function already owns, left over from an earlier
// deploy, is adopted. Another owner's service of the same name in the same
// region fails the deploy untouched.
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
		svc, err = h.createRunService(ctx, p, fn, &found)
	case found.owned:
		// The etag keeps a concurrent replacement of the service safe.
		fn.revisionSeq = max(fn.revisionSeq, int(found.svc.Generation)+1)
		cfg := runServiceConfig(p, fn, found.id)
		cfg.Etag = found.svc.Etag
		svc, err = h.run.UpdateService(ctx, cfg)
	default:
		return runNameTaken(found.id)
	}

	if cerrors.IsAlreadyExists(err) {
		return runNameTaken(found.id)
	}

	if err != nil {
		return err
	}

	bindRunService(p, fn, svc)

	return nil
}

// createRunService retries once under the scoped name if a concurrent deploy
// in another project or region took the plain name after lookupRunService.
func (h *Handler) createRunService(ctx context.Context, p v2Path, fn *gen2Function, found *backingService) (*rundrv.Service, error) {
	svc, err := h.run.CreateService(ctx, runServiceConfig(p, fn, found.id))
	if !cerrors.IsAlreadyExists(err) || found.id != runServiceID(p.name) {
		return svc, err
	}

	other, lookupErr := h.runService(ctx, found.id)
	if lookupErr != nil {
		return nil, lookupErr
	}

	if other == nil || inScope(p, other) {
		return nil, err
	}

	found.id = scopedRunServiceID(p)

	return h.run.CreateService(ctx, runServiceConfig(p, fn, found.id))
}

func runNameTaken(id string) error {
	return cerrors.Newf(cerrors.AlreadyExists,
		"Could not create Cloud Run service %s. A Cloud Run service with this name already exists. "+
			"Please redeploy the function with a different name.", id)
}

// deleteRunService removes the service of a deleted function and its IAM
// bindings, leaving alone a same-named service the function does not own.
func (h *Handler) deleteRunService(ctx context.Context, p v2Path) error {
	if h.run == nil {
		return nil
	}

	found, err := h.lookupRunService(ctx, p)
	if err != nil || (found.svc != nil && !found.owned) {
		return err
	}

	if found.owned {
		if err := h.run.DeleteService(ctx, found.id); err != nil {
			return err
		}
	}

	h.iam.Delete("projects/" + p.project + "/locations/" + p.location + "/services/" + found.id)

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
// deploys for it under id. The image tag carries the deploy generation, so every
// redeploy cuts a new revision.
func runServiceConfig(p v2Path, fn *gen2Function, id string) rundrv.ServiceConfig {
	sc := fn.ServiceConfig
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
		Timeout:                       strconv.Itoa(int(sc.TimeoutSeconds)) + "s",
		MaxInstanceRequestConcurrency: int(sc.MaxInstanceRequestConcurrency),
		Scaling: &rundrv.ServiceScaling{
			MinInstanceCount: int(sc.MinInstanceCount),
			MaxInstanceCount: int(sc.MaxInstanceCount),
		},
		Labels:      labels,
		Annotations: map[string]string{rundrv.AnnotationFunctionID: p.name},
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
