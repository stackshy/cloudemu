package cloudfunctions

import (
	"context"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rundrv "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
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

// SetRun makes the deploys of 2nd gen functions create, update and delete the
// Cloud Run service behind each one.
func (m *Mock) SetRun(r RunServices) { m.run = r }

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

// lookupRun finds the service of the function's name and decides whose it is.
// Only an owned service is ever updated or deleted.
func (m *Mock) lookupRun(ctx context.Context, id functionID) (backingService, error) {
	svc, err := m.run.GetService(ctx, runServiceID(id.function))
	if cerrors.IsNotFound(err) {
		return backingService{}, nil
	}

	if err != nil {
		return backingService{}, err
	}

	here := svc.Location == id.location && (svc.Project == "" || svc.Project == id.project)
	owned := here && svc.Annotations[rundrv.AnnotationFunctionID] == id.function

	return backingService{svc: svc, owned: owned, elsewhere: !here}, nil
}

// deployRun creates or redeploys the service of a function and records it on
// fn. A service the function already owns, left over from an earlier deploy, is
// adopted. Another owner's service of the same name in the same region fails
// the deploy untouched. The caller holds the function's deploy key and no lock.
//
// Real service names are unique per region, but Cloud Run here keys them by
// name alone, so a same-named service in another region fails the deploy too:
// the function must not resolve to it.
func (m *Mock) deployRun(ctx context.Context, id functionID, fn *driver.Gen2Function) error {
	if m.run == nil {
		return nil
	}

	found, err := m.lookupRun(ctx, id)
	if err != nil {
		return err
	}

	var svc *rundrv.Service

	switch {
	case found.svc == nil:
		svc, err = m.run.CreateService(ctx, runConfig(id, fn))
	case found.owned:
		// The etag keeps a concurrent replacement of the service safe.
		fn.Revision = max(fn.Revision, int(found.svc.Generation)+1)
		cfg := runConfig(id, fn)
		cfg.Etag = found.svc.Etag
		svc, err = m.run.UpdateService(ctx, cfg)
	default:
		return runNameTaken(id)
	}

	if cerrors.IsAlreadyExists(err) {
		return runNameTaken(id)
	}

	if err != nil {
		return err
	}

	bindRun(id, fn, svc)

	return nil
}

func runNameTaken(id functionID) error {
	return cerrors.Newf(cerrors.AlreadyExists,
		"Could not create Cloud Run service %s. A Cloud Run service with this name already exists. "+
			"Please redeploy the function with a different name.", runServiceID(id.function))
}

// deleteRun removes the service of a deleted function. ours is false, and
// nothing is removed, when the name belongs to a service in the same region
// that the function does not own.
func (m *Mock) deleteRun(ctx context.Context, id functionID) (ours bool, err error) {
	if m.run == nil {
		return true, nil
	}

	found, err := m.lookupRun(ctx, id)
	if err != nil {
		return false, err
	}

	if found.owned {
		return true, m.run.DeleteService(ctx, runServiceID(id.function))
	}

	return found.svc == nil || found.elsewhere, nil
}

func bindRun(id functionID, fn *driver.Gen2Function, svc *rundrv.Service) {
	sc := fn.ServiceConfig
	sc.Service = id.parent() + "/services/" + svc.Name
	sc.Revision = path.Base(svc.LatestReadyRevision)
	sc.URI = svc.URI
	fn.URL = svc.URI
}

// runConfig translates a function into the service Cloud Functions deploys for
// it. The image tag carries the deploy count, so every redeploy cuts a new
// revision.
func runConfig(id functionID, fn *driver.Gen2Function) rundrv.ServiceConfig {
	sc := fn.ServiceConfig
	service := runServiceID(id.function)
	image := id.location + "-docker.pkg.dev/" + id.project + "/" + gcfArtifactsRepo + "/" + service +
		":version_" + strconv.Itoa(fn.Revision)

	labels := maps.Clone(fn.Labels)
	if labels == nil {
		labels = map[string]string{}
	}

	labels[labelManagedBy] = managedByFuncs

	return rundrv.ServiceConfig{
		Name:     service,
		Location: id.location,
		Project:  id.project,
		Ingress:  runIngress(sc.IngressSettings),
		Containers: []rundrv.Container{{
			Image: image,
			Env:   runEnv(sc),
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
		Annotations: map[string]string{rundrv.AnnotationFunctionID: id.function},

		FunctionDeploy: true,
	}
}

func runEnv(sc *driver.Gen2ServiceConfig) []rundrv.EnvVar {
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
