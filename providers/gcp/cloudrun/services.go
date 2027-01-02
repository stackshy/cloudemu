package cloudrun

import (
	"context"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

const (
	ingressDefault          = "INGRESS_TRAFFIC_ALL"
	trafficTypeLatest       = "TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST"
	trafficTypeRevision     = "TRAFFIC_TARGET_ALLOCATION_TYPE_REVISION"
	condRoutesReady         = "RoutesReady"
	condConfigurationsReady = "ConfigurationsReady"
	revSuffixBytes          = 2  // 4 hex chars, matching Cloud Run's revision id suffix
	uriHashLen              = 10 // length of the uid-derived hash in the *.run.app URL
	fullPercent             = 100
	revisionLogResource     = "cloud_run_revision" // the Cloud Logging resource type of a revision
)

// CreateService stores a service spec, materializes its first revision, and
// returns the reconciled service serving traffic at a stable URL. A config
// without a name gets a generated one.
//
//cloudemu:operation lro
//nolint:gocritic // hugeParam: cfg is passed by value to satisfy the CloudRun driver interface.
func (m *Mock) CreateService(ctx context.Context, cfg driver.ServiceConfig) (*driver.Service, error) {
	ref := m.newRef(ctx, cfg.Name, cfg.Project, cfg.Location)
	if ref.id == "" {
		ref.id = generatedID("service")
	}

	name := ref.id

	if err := validateServiceID(name, cfg.Annotations); err != nil {
		return nil, err
	}

	if err := checkReadable(cfg.Unreadable); err != nil {
		return nil, err
	}

	if err := m.checkManifest(cfg.Manifest, ref.project, name); err != nil {
		return nil, err
	}

	if err := checkServiceEnums(&cfg); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.createServiceLocked(ref, &cfg)
}

func (m *Mock) createServiceLocked(ref resourceRef, cfg *driver.ServiceConfig) (*driver.Service, error) {
	if err := checkWriteLocation(ref.location); err != nil {
		return nil, err
	}

	if m.services.Has(ref.key()) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "Resource '%s' already exists.", ref.id)
	}

	now := m.opts.Clock.Now()
	svc := &driver.Service{
		Name:       ref.id,
		UID:        idgen.UUID(),
		Generation: 1,
		CreateTime: now,
		Location:   ref.location,

		LocationDefaulted: parseRef(cfg.Name, "", cfg.Location).location == "",
		Project:           ref.project,
	}
	applyServiceConfig(svc, cfg)

	if err := validateServiceMetadata(svc, &driver.Service{}, cfg.KnativeAPI); err != nil {
		return nil, err
	}

	if err := finalizeTemplate(svc); err != nil {
		return nil, err
	}

	rev := buildRevision(svc, now)
	if err := m.checkNewRevision(svc, rev); err != nil {
		return nil, err
	}

	if err := m.validateTraffic(svc, rev.Name); err != nil {
		return nil, err
	}

	if cfg.ValidateOnly {
		return svc.Clone(), nil
	}

	m.revisions.Set(revisionKey(rev), rev)
	reconcile(svc, rev, now, svc.Location)

	m.services.Set(ref.key(), svc)

	return svc.Clone(), nil
}

// GetService returns a service by id or fully qualified name.
func (m *Mock) GetService(ctx context.Context, name string) (*driver.Service, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	svc, _, ok := find(ctx, m, m.services, name)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "service %q not found", lastSegment(name))
	}

	return svc.Clone(), nil
}

// ListServices returns every stored service, sorted by project, location and id.
func (m *Mock) ListServices(_ context.Context) ([]driver.Service, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	svcs := m.services.SortedValues()
	out := make([]driver.Service, 0, len(svcs))

	for _, s := range svcs {
		out = append(out, *s.Clone())
	}

	return out, nil
}

// ListServicesIn returns the services of one project and location, sorted by id.
// Unlike the lists below a service, services.list has no "-" wildcard. See
// https://cloud.google.com/run/docs/reference/rest/v2/projects.locations.services/list.
func (m *Mock) ListServicesIn(ctx context.Context, project, location string) ([]driver.Service, error) {
	if location == wildcardID {
		return nil, cerrors.New(cerrors.InvalidArgument,
			`parent: Location must be a valid Google Cloud region, and cannot be the "-" wildcard.`)
	}

	svcs, err := m.ListServices(ctx)
	if err != nil {
		return nil, err
	}

	return slices.DeleteFunc(svcs, func(s driver.Service) bool {
		return s.Project != project || s.Location != location
	}), nil
}

// UpdateService applies an in-place update, materializes a new revision, bumps
// the generation, and returns the reconciled service.
//
//cloudemu:operation lro
//nolint:gocritic // hugeParam: cfg is passed by value to satisfy the CloudRun driver interface.
func (m *Mock) UpdateService(ctx context.Context, cfg driver.ServiceConfig) (*driver.Service, error) {
	name := lastSegment(cfg.Name)
	if name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "service name is required")
	}

	// The target is chosen once, so the manifest is checked against the project
	// of the very service the update writes.
	ref := m.updateTarget(ctx, parseRef(cfg.Name, cfg.Project, cfg.Location))

	if err := checkReadable(cfg.Unreadable); err != nil {
		return nil, err
	}

	if err := m.checkManifest(cfg.Manifest, ref.project, name); err != nil {
		return nil, err
	}

	if err := checkServiceEnums(&cfg); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	svc, ok := m.services.Get(ref.key())
	if !ok {
		if cfg.AllowMissing {
			if err := validateServiceID(name, cfg.Annotations); err != nil {
				return nil, err
			}

			return m.createServiceLocked(m.newRef(ctx, cfg.Name, ref.project, cfg.Location), &cfg)
		}

		return nil, notFound("service", name)
	}

	if err := checkEtag(cfg.Etag, svc.Etag); err != nil {
		return nil, err
	}

	return m.updateServiceLocked(svc, &cfg)
}

// updateTarget is the full key of the service an update addresses, or of the one
// it would create.
func (m *Mock) updateTarget(ctx context.Context, ref resourceRef) resourceRef {
	m.mu.Lock()
	defer m.mu.Unlock()

	return splitKey(m.resolve(ctx, m.services.Keys(), ref))
}

// updateServiceLocked applies cfg to a copy of stored, so a rejected or
// validate-only update persists nothing.
func (m *Mock) updateServiceLocked(stored *driver.Service, cfg *driver.ServiceConfig) (*driver.Service, error) {
	svc := stored.Clone()

	created, uid, gen := svc.CreateTime, svc.UID, svc.Generation+1
	// stored shares no message with svc, which the merge below writes into.
	before := snapshotTemplate(stored)

	if err := applyUpdate(svc, cfg); err != nil {
		return nil, err
	}

	if cfg.KnativeAPI {
		keepBeyondV1(svc, stored)
	}

	keepFunctionAnnotation(svc, stored)

	if err := validateServiceMetadata(svc, stored, cfg.KnativeAPI); err != nil {
		return nil, err
	}

	if err := finalizeTemplate(svc); err != nil {
		return nil, err
	}

	svc.CreateTime, svc.UID = created, uid
	now := m.opts.Clock.Now()
	after := snapshotTemplate(svc)

	cut := cfg.ForceNewRevision || !templatesEqual(&before, &after)

	rev, err := m.nextRevision(svc, cut, gen, now)
	if err != nil {
		return nil, err
	}

	if cfg.ValidateOnly {
		return svc, nil
	}

	svc.Generation = gen

	if rev == nil {
		reconcileStatus(svc, now, svc.Location)
	} else {
		m.revisions.Set(revisionKey(rev), rev)
		reconcile(svc, rev, now, svc.Location)
	}

	m.services.Set(serviceKey(svc), svc)

	return svc.Clone(), nil
}

// keepFunctionAnnotation carries the system-managed annotation that ties a
// service to its Cloud Function across an update that does not send it.
func keepFunctionAnnotation(svc, stored *driver.Service) {
	function := stored.Annotations[driver.AnnotationFunctionID]
	if function == "" {
		return
	}

	if svc.Annotations == nil {
		svc.Annotations = map[string]string{}
	}

	svc.Annotations[driver.AnnotationFunctionID] = function
}

// nextRevision returns the unstored revision this update cuts (nil when cut is
// false) and validates the traffic split against it. Real Cloud Run cuts a
// revision for a template change or on forceNewRevision, never for a traffic-,
// label- or annotation-only update.
func (m *Mock) nextRevision(svc *driver.Service, cut bool, gen int64, now time.Time) (*driver.Revision, error) {
	if !cut {
		return nil, m.validateTraffic(svc, "")
	}

	svc.Generation = gen
	rev := buildRevision(svc, now)

	if err := m.checkNewRevision(svc, rev); err != nil {
		return nil, err
	}

	return rev, m.validateTraffic(svc, rev.Name)
}

const (
	defaultTimeout           = "300s"
	defaultConcurrency       = 80
	lowCPUConcurrency        = 1
	maxConcurrency           = 1000
	defaultMaxInstanceCount  = 100
	millisPerCPU             = 1000
	defaultContainerCPUMilli = millisPerCPU
)

// finalizeTemplate validates the revision template and fills in the defaults
// Cloud Run applies: a 300s request timeout, a 100-instance scaling cap, and,
// when maxInstanceRequestConcurrency is unset, 80 for a container with at least
// 1 vCPU and 1 otherwise.
func finalizeTemplate(svc *driver.Service) error {
	if svc.MaxInstanceRequestConcurrency < 0 || svc.MaxInstanceRequestConcurrency > maxConcurrency {
		return cerrors.Newf(cerrors.InvalidArgument,
			"template.maxInstanceRequestConcurrency must be between 0 and %d, got %d",
			maxConcurrency, svc.MaxInstanceRequestConcurrency)
	}

	defaultProbePorts(svc.Containers)

	if err := validateContainers("template.containers", svc.Containers); err != nil {
		return err
	}

	if err := validateServiceTemplate(svc); err != nil {
		return err
	}

	if svc.Timeout == "" {
		svc.Timeout = defaultTimeout
	}

	if svc.Scaling == nil {
		svc.Scaling = &driver.ServiceScaling{MaxInstanceCount: defaultMaxInstanceCount}
	} else if svc.Scaling.MaxInstanceCount == 0 {
		svc.Scaling.MaxInstanceCount = defaultMaxInstanceCount
	}

	if svc.MaxInstanceRequestConcurrency == 0 {
		svc.MaxInstanceRequestConcurrency = defaultConcurrencyFor(svc.Containers)
	}

	return validateFractionalCPU(svc)
}

func defaultConcurrencyFor(containers []driver.Container) int {
	if len(containers) == 0 {
		return defaultConcurrency
	}

	if totalCPUMilli(containers) >= millisPerCPU {
		return defaultConcurrency
	}

	return lowCPUConcurrency
}

// parseCPUMilli parses a Kubernetes-style CPU quantity ("2", "0.5", "500m")
// into millicores.
func parseCPUMilli(v string) (milli int, ok bool) {
	if n, found := strings.CutSuffix(v, "m"); found {
		milli, err := strconv.Atoi(n)

		return milli, err == nil
	}

	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0 || f > maxCPU {
		return 0, false
	}

	return int(f * millisPerCPU), true
}

// DeleteService removes a service, all of its revisions, and any Go handler
// registered for it (see RegisterHandler). Otherwise a redeployed service
// reusing the same id would silently inherit the old deployment's handler
// instead of the documented no-handler echo stub.
func (m *Mock) DeleteService(ctx context.Context, name string) error {
	_, err := m.DeleteServiceWithOptions(ctx, name, driver.DeleteOptions{})

	return err
}

// DeleteServiceWithOptions is DeleteService with an etag precondition and
// validateOnly.
//
//cloudemu:operation lro
func (m *Mock) DeleteServiceWithOptions(
	ctx context.Context, name string, opts driver.DeleteOptions,
) (*driver.Service, error) {
	id := lastSegment(name)

	m.mu.Lock()

	svc, key, ok := find(ctx, m, m.services, name)
	if !ok {
		m.mu.Unlock()

		return nil, notFound("service", id)
	}

	if err := checkEtag(opts.Etag, svc.Etag); err != nil {
		m.mu.Unlock()

		return nil, err
	}

	removed := svc.Clone()

	if opts.ValidateOnly {
		m.mu.Unlock()

		return removed, nil
	}

	removed.DeleteTime, removed.ExpireTime = m.deletionTimes()

	m.services.Delete(key)

	for _, rev := range m.revisions.All() {
		if revisionServiceKey(rev) == key {
			m.revisions.Delete(revisionKey(rev))
		}
	}

	lastOfID := !m.services.Any(func(_ string, s *driver.Service) bool { return s.Name == id })

	m.mu.Unlock()

	m.handlersMu.Lock()
	defer m.handlersMu.Unlock()

	delete(m.handlers, key)

	// A handler registered by bare id serves every service of that id.
	if lastOfID {
		delete(m.handlers, id)
	}

	return removed, nil
}

// ListRevisions returns every stored revision of the named service, sorted by id.
// A "-" segment in place of the location or service name lists across that scope.
func (m *Mock) ListRevisions(ctx context.Context, serviceName string) ([]driver.Revision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return listChildren(ctx, m, "service", m.services, parseRef(serviceName, "", ""),
		m.revisions, revisionServiceKey, (*driver.Revision).Clone)
}

// GetRevision returns a revision by id or fully qualified name.
func (m *Mock) GetRevision(ctx context.Context, name string) (*driver.Revision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rev, _, ok := find(ctx, m, m.revisions, name)
	if !ok || !parentMatchesName(name, parentKindServices, rev.Service) {
		return nil, cerrors.Newf(cerrors.NotFound, "revision %q not found", lastSegment(name))
	}

	return rev.Clone(), nil
}

// DeleteRevision removes a single revision of a service. Real Cloud Run
// refuses to delete a revision that is able to receive traffic, is the only
// revision of its service, or is the service's latest revision: deleting any
// of those would leave the service's own revision/traffic pointers dangling
// at a revision that no longer exists. See
// https://docs.cloud.google.com/run/docs/managing/revisions.
func (m *Mock) DeleteRevision(ctx context.Context, name string) error {
	_, err := m.DeleteRevisionWithOptions(ctx, name, driver.DeleteOptions{})

	return err
}

// DeleteRevisionWithOptions is DeleteRevision with an etag precondition and
// validateOnly.
//
//cloudemu:operation lro
func (m *Mock) DeleteRevisionWithOptions(
	ctx context.Context, name string, opts driver.DeleteOptions,
) (*driver.Revision, error) {
	id := lastSegment(name)

	m.mu.Lock()
	defer m.mu.Unlock()

	rev, key, ok := find(ctx, m, m.revisions, name)
	if !ok || !parentMatchesName(name, parentKindServices, rev.Service) {
		return nil, cerrors.Newf(cerrors.NotFound, "revision %q not found", id)
	}

	if err := checkEtag(opts.Etag, rev.Etag); err != nil {
		return nil, err
	}

	if svc, ok := m.services.Get(revisionServiceKey(rev)); ok {
		siblings := 0

		for _, r := range m.revisions.SortedValues() {
			if revisionServiceKey(r) == revisionServiceKey(rev) {
				siblings++
			}
		}

		if err := checkRevisionDeletable(svc, id, siblings); err != nil {
			return nil, err
		}
	}

	removed := rev.Clone()

	if !opts.ValidateOnly {
		removed.DeleteTime, removed.ExpireTime = m.deletionTimes()
		m.revisions.Delete(key)
	}

	return removed, nil
}

// checkRevisionDeletable returns a FailedPrecondition error naming why id
// cannot be deleted from svc (it is the service's only revision, its latest
// revision, or it is currently allocated traffic), or nil when the delete may
// proceed. siblingCount is the number of revisions svc currently has,
// including id itself.
func checkRevisionDeletable(svc *driver.Service, id string, siblingCount int) error {
	if siblingCount <= 1 {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"revision %q is the only revision of service %q and cannot be deleted", id, svc.Name)
	}

	if id == svc.LatestReadyRevision || id == svc.LatestCreatedRevision {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"revision %q is the latest revision of service %q and cannot be deleted", id, svc.Name)
	}

	for _, t := range svc.TrafficStatuses {
		if t.Revision == id && t.Tag != "" && t.Percent == 0 {
			return cerrors.Newf(cerrors.FailedPrecondition,
				"revision %q is tagged %q on service %q and cannot be deleted", id, t.Tag, svc.Name)
		}

		if t.Revision == id && t.Percent > 0 {
			return cerrors.Newf(cerrors.FailedPrecondition,
				"revision %q is serving %d%% of traffic on service %q and cannot be deleted", id, t.Percent, svc.Name)
		}
	}

	return nil
}

// applyServiceConfig overlays cfg's mutable fields onto svc, defaulting ingress
// and launch stage when the caller omitted them.
func applyServiceConfig(svc *driver.Service, cfg *driver.ServiceConfig) {
	svc.Description = cfg.Description
	svc.Ingress = orDefault(cfg.Ingress, ingressDefault)
	svc.LaunchStage = orDefault(cfg.LaunchStage, launchStageGA)
	svc.Containers = configContainers(cfg.Containers)
	svc.ServiceAccount = cfg.ServiceAccount
	svc.Timeout = cfg.Timeout
	svc.ExecutionEnvironment = cfg.ExecutionEnvironment
	svc.MaxInstanceRequestConcurrency = cfg.MaxInstanceRequestConcurrency
	svc.SessionAffinity = cfg.SessionAffinity
	svc.VPCAccess = cloneVPCAccess(cfg.VPCAccess)
	svc.Scaling = cloneScaling(cfg.Scaling)
	svc.Traffic = slices.Clone(cfg.Traffic)
	svc.Labels = cloneMap(cfg.Labels)
	svc.Annotations = cloneMap(cfg.Annotations)
	svc.TemplateLabels = cloneMap(cfg.TemplateLabels)
	svc.TemplateAnnotations = cloneMap(cfg.TemplateAnnotations)
	svc.Revision = cfg.Revision
	svc.InvokerIAMDisabled = cfg.InvokerIAMDisabled
	svc.CustomAudiences = append([]string(nil), cfg.CustomAudiences...)
	svc.Client = cfg.Client
	svc.ClientVersion = cfg.ClientVersion
	svc.MinInstances = cfg.MinInstances
	svc.MaxInstances = cfg.MaxInstances
	svc.ScalingMode = cfg.ScalingMode
	svc.ManualInstances = clonePtr(cfg.ManualInstances)
	svc.Settings = cloneServiceSettings(cfg.Settings)
	svc.Template = cloneRevisionSettings(cfg.Template)
}

// templateSnapshot captures the revision-defining fields of a service so an
// update can tell whether the template changed (and thus a revision is due).
type templateSnapshot struct {
	Containers           []driver.Container
	ServiceAccount       string
	Timeout              string
	ExecutionEnvironment string
	Concurrency          int
	SessionAffinity      bool
	VPCAccess            *driver.VpcAccess
	Scaling              *driver.ServiceScaling
	Labels               map[string]string
	Annotations          map[string]string
	Revision             string
	Settings             driver.RevisionSettings
}

func snapshotTemplate(svc *driver.Service) templateSnapshot {
	return templateSnapshot{
		Containers:           svc.Containers,
		ServiceAccount:       svc.ServiceAccount,
		Timeout:              svc.Timeout,
		ExecutionEnvironment: svc.ExecutionEnvironment,
		Concurrency:          svc.MaxInstanceRequestConcurrency,
		SessionAffinity:      svc.SessionAffinity,
		VPCAccess:            svc.VPCAccess,
		Scaling:              svc.Scaling,
		Labels:               svc.TemplateLabels,
		Annotations:          revisionAnnotations(svc.TemplateAnnotations),
		Revision:             svc.Revision,
		Settings:             svc.Template,
	}
}

// revisionAnnotations are the template annotations that can make a new revision.
// The v1 secrets annotation only names aliases, and the secrets they stand for
// are compared where the volumes and variables name them.
func revisionAnnotations(in map[string]string) map[string]string {
	out := map[string]string{}

	for k, v := range in {
		if k != "run.googleapis.com/secrets" {
			out[k] = v
		}
	}

	return out
}

func templatesEqual(a, b *templateSnapshot) bool {
	return reflect.DeepEqual(a, b)
}

// buildRevision builds (without storing) a revision from svc's current
// template, named template.revision when set, else
// {service}-{generation:05d}-{suffix}.
func buildRevision(svc *driver.Service, now time.Time) *driver.Revision {
	revName := svc.Revision
	if revName == "" {
		revName = fmt.Sprintf("%s-%05d-%s", svc.Name, svc.Generation, newID(revSuffixBytes))
	}

	rev := &driver.Revision{
		Name:                 revName,
		UID:                  idgen.UUID(),
		Generation:           svc.Generation,
		Service:              svc.Name,
		Project:              svc.Project,
		Location:             svc.Location,
		CreateTime:           now,
		UpdateTime:           now,
		LaunchStage:          svc.LaunchStage,
		Containers:           cloneContainers(svc.Containers),
		ServiceAccount:       svc.ServiceAccount,
		Timeout:              svc.Timeout,
		ExecutionEnvironment: svc.ExecutionEnvironment,
		VPCAccess:            cloneVPCAccess(svc.VPCAccess),

		MaxInstanceRequestConcurrency: svc.MaxInstanceRequestConcurrency,
		SessionAffinity:               svc.SessionAffinity,

		Scaling:    cloneScaling(svc.Scaling),
		Template:   cloneRevisionSettings(svc.Template),
		Conditions: []driver.Condition{{Type: condReady, State: stateSucceeded}},
		Etag:       newEtag(now, svc.Generation),

		Labels:      cloneMap(svc.TemplateLabels),
		Annotations: cloneMap(svc.TemplateAnnotations),
	}
	observeRevision(rev)

	return rev
}

// observeRevision sets the status fields that follow from what rev is.
func observeRevision(rev *driver.Revision) {
	rev.ObservedGeneration = rev.Generation
	rev.LogURI = revisionLogURI(rev)
}

// revisionLogURI is the Logs Explorer page that shows only the logs of rev.
func revisionLogURI(rev *driver.Revision) string {
	filter := fmt.Sprintf("resource.type=%q\nresource.labels.location=%q\n"+
		"resource.labels.service_name=%q\nresource.labels.revision_name=%q",
		revisionLogResource, rev.Location, rev.Service, rev.Name)

	return "https://console.cloud.google.com/logs/viewer?project=" + rev.Project +
		"&resource=" + revisionLogResource + "/service_name/" + rev.Service + "/revision_name/" + rev.Name +
		"&advancedFilter=" + url.QueryEscape(filter)
}

// reconcile rolls the newly materialized revision up onto svc: revision
// pointers, URL, traffic status, terminal condition, generation echoes, and
// etag, the observed state a real reconcile would report.
func reconcile(svc *driver.Service, rev *driver.Revision, now time.Time, region string) {
	svc.LatestCreatedRevision = rev.Name
	svc.LatestReadyRevision = rev.Name
	reconcileStatus(svc, now, region)
}

// reconcileStatus rolls the observed status a real reconcile would report onto
// svc without touching the revision pointers, so a template-unchanged update
// (e.g. traffic-only) can update traffic status and etag without cutting a
// spurious revision.
func reconcileStatus(svc *driver.Service, now time.Time, region string) {
	svc.UpdateTime = now
	svc.ObservedGeneration = svc.Generation
	svc.Reconciling = false
	svc.Etag = newEtag(now, svc.Generation)

	if svc.URI == "" {
		svc.URI = serviceURI(svc, region)
	}

	if len(svc.Traffic) == 0 {
		svc.Traffic = []driver.TrafficTarget{{Type: trafficTypeLatest, Percent: fullPercent}}
	}

	svc.TrafficStatuses = trafficStatuses(svc)
	svc.TerminalCondition = &driver.Condition{Type: condReady, State: stateSucceeded}
	svc.Conditions = []driver.Condition{
		{Type: condRoutesReady, State: stateSucceeded},
		{Type: condConfigurationsReady, State: stateSucceeded},
	}
}

// regionOrDefault falls back to a canonical region when the path carried none.
func regionOrDefault(region string) string {
	if region == "" {
		return "us-central1"
	}

	return region
}

// serviceURI returns the stable *.run.app URL Cloud Run assigns a service.
func serviceURI(svc *driver.Service, region string) string {
	hash := strings.ReplaceAll(svc.UID, "-", "")
	if len(hash) > uriHashLen {
		hash = hash[:uriHashLen]
	}

	return fmt.Sprintf("https://%s-%s.%s.run.app", svc.Name, hash, region)
}

// trafficStatuses resolves a service's requested traffic split into observed
// statuses, pinning LATEST targets to the latest ready revision and attaching
// each tagged target's per-tag URL.
func trafficStatuses(svc *driver.Service) []driver.TrafficTarget {
	out := make([]driver.TrafficTarget, 0, len(svc.Traffic))

	for _, t := range svc.Traffic {
		st := driver.TrafficTarget{Type: t.Type, Percent: t.Percent, Tag: t.Tag}

		if t.Type == trafficTypeLatest || t.Revision == "" {
			st.Type = trafficTypeLatest
			st.Revision = svc.LatestReadyRevision
		} else {
			st.Type = trafficTypeRevision
			st.Revision = t.Revision
		}

		if t.Tag != "" {
			st.URI = taggedURI(svc.URI, t.Tag)
		}

		out = append(out, st)
	}

	return out
}

// taggedURI derives a per-tag revision URL from a service URL.
func taggedURI(serviceURL, tag string) string {
	const scheme = "https://"
	if len(serviceURL) > len(scheme) && serviceURL[:len(scheme)] == scheme {
		return scheme + tag + "---" + serviceURL[len(scheme):]
	}

	return serviceURL
}

func cloneScaling(in *driver.ServiceScaling) *driver.ServiceScaling {
	out := clonePtr(in)
	if out != nil {
		out.CPUUtilization = clonePtr(out.CPUUtilization)
		out.ConcurrencyUtilization = clonePtr(out.ConcurrencyUtilization)
	}

	return out
}

const (
	fieldTemplateScaling      = "template.scaling"
	fieldTemplateVPCAccess    = "template.vpcAccess"
	fieldBinaryAuthorization  = "binaryAuthorization"
	fieldBuildConfig          = "buildConfig"
	fieldMultiRegionSettings  = "multiRegionSettings"
	fieldTemplateNodeSelector = "template.nodeSelector"
	fieldTemplateServiceMesh  = "template.serviceMesh"
)

// maskMerger copies one masked field of an update onto the service.
type maskMerger func(svc *driver.Service, cfg *driver.ServiceConfig)

// applyUpdate overlays cfg onto svc: a maskless config (Terraform's full PUT)
// replaces every mutable field; a masked config merges only the named paths,
// preserving everything the caller did not send. A path that names no field of
// Service is rejected before anything changes.
func applyUpdate(svc *driver.Service, cfg *driver.ServiceConfig) error {
	if len(cfg.UpdateMask) == 0 || slices.Contains(cfg.UpdateMask, "*") {
		applyServiceConfig(svc, cfg)

		return nil
	}

	paths := make([]string, 0, len(cfg.UpdateMask))

	for _, raw := range cfg.UpdateMask {
		path := lowerCamel(raw)
		if !isServiceField(path) {
			return cerrors.Newf(cerrors.InvalidArgument, "updateMask: %q is not a field of Service.", raw)
		}

		paths = append(paths, path)
	}

	for _, mergers := range []map[string]maskMerger{maskMergers(), settingMergers(), templateMergers()} {
		for field, merge := range mergers {
			if maskCovers(paths, field) {
				merge(svc, cfg)
			}
		}
	}

	return nil
}

// maskCovers reports whether a path names field or a message that holds it.
func maskCovers(paths []string, field string) bool {
	for _, p := range paths {
		if p == field || strings.HasPrefix(field, p+".") {
			return true
		}
	}

	return false
}

// lowerCamel converts a mask path to the JSON field names. A FieldMask may
// spell a field in either form (service_account or serviceAccount).
func lowerCamel(path string) string {
	var b strings.Builder

	upper := false

	for _, r := range path {
		switch {
		case r == '_':
			upper = true
		case upper:
			b.WriteRune(unicode.ToUpper(r))

			upper = false
		default:
			b.WriteRune(r)
		}
	}

	return b.String()
}

// isServiceField reports whether path names a field of
// google.cloud.run.v2.Service. A path may enter a message, but not a list or a
// map, which a FieldMask can name only as a whole.
func isServiceField(path string) bool {
	parent, field := "", path
	if i := strings.LastIndex(path, "."); i >= 0 {
		parent, field = path[:i], path[i+1:]
	}

	for _, f := range strings.Fields(serviceMessages()[parent]) {
		if f == field {
			return true
		}
	}

	return false
}

// serviceMessages lists the fields of Service ("") and of each message inside
// it, including those the emulator does not store: a mask naming one is valid.
// See https://cloud.google.com/run/docs/reference/rest/v2/projects.locations.services.
func serviceMessages() map[string]string {
	const condition = "type state message lastTransitionTime severity reason revisionReason executionReason instanceReason"

	return map[string]string{
		"": "name description uid generation labels annotations createTime updateTime deleteTime expireTime " +
			"creator lastModifier client clientVersion ingress launchStage binaryAuthorization template traffic " +
			"scaling invokerIamDisabled defaultUriDisabled urls iapEnabled multiRegionSettings customAudiences " +
			"observedGeneration terminalCondition conditions latestReadyRevision latestCreatedRevision " +
			"trafficStatuses uri satisfiesPzs threatDetectionEnabled sshEnabled buildConfig reconciling etag functionalType",
		fieldBinaryAuthorization: "useDefault policy breakglassJustification",
		fieldBuildConfig: "name sourceLocation functionTarget imageUri baseImage enableAutomaticUpdates workerPool " +
			"environmentVariables serviceAccount",
		fieldMultiRegionSettings: "regions multiRegionId",
		"scaling":                "minInstanceCount scalingMode maxInstanceCount manualInstanceCount",
		"terminalCondition":      condition,
		"template": "revision labels annotations scaling vpcAccess timeout serviceAccount containers volumes " +
			"executionEnvironment encryptionKey maxInstanceRequestConcurrency serviceMesh " +
			"encryptionKeyRevocationAction encryptionKeyShutdownDuration sessionAffinity healthCheckDisabled " +
			"nodeSelector gpuZonalRedundancyDisabled client clientVersion sandboxes workloadIdentityConfig " +
			"ambientNetworking",
		fieldTemplateNodeSelector: "accelerator",
		fieldTemplateScaling:      "minInstanceCount maxInstanceCount cpuUtilization concurrencyUtilization",
		fieldTemplateServiceMesh:  "mesh",
		fieldTemplateVPCAccess:    "connector egress networkInterfaces",
	}
}

// maskMergers copies each stored field an update mask can select.
func maskMergers() map[string]maskMerger {
	return map[string]maskMerger{
		"description": func(s *driver.Service, c *driver.ServiceConfig) { s.Description = c.Description },
		"ingress":     func(s *driver.Service, c *driver.ServiceConfig) { s.Ingress = orDefault(c.Ingress, ingressDefault) },
		"launchStage": func(s *driver.Service, c *driver.ServiceConfig) {
			s.LaunchStage = orDefault(c.LaunchStage, launchStageGA)
		},
		"labels":             func(s *driver.Service, c *driver.ServiceConfig) { s.Labels = cloneMap(c.Labels) },
		"annotations":        func(s *driver.Service, c *driver.ServiceConfig) { s.Annotations = cloneMap(c.Annotations) },
		"traffic":            func(s *driver.Service, c *driver.ServiceConfig) { s.Traffic = slices.Clone(c.Traffic) },
		"invokerIamDisabled": func(s *driver.Service, c *driver.ServiceConfig) { s.InvokerIAMDisabled = c.InvokerIAMDisabled },
		"customAudiences": func(s *driver.Service, c *driver.ServiceConfig) {
			s.CustomAudiences = append([]string(nil), c.CustomAudiences...)
		},
		"client":                   func(s *driver.Service, c *driver.ServiceConfig) { s.Client = c.Client },
		"clientVersion":            func(s *driver.Service, c *driver.ServiceConfig) { s.ClientVersion = c.ClientVersion },
		"scaling.minInstanceCount": func(s *driver.Service, c *driver.ServiceConfig) { s.MinInstances = c.MinInstances },

		"template.revision":       func(s *driver.Service, c *driver.ServiceConfig) { s.Revision = c.Revision },
		"template.containers":     func(s *driver.Service, c *driver.ServiceConfig) { s.Containers = configContainers(c.Containers) },
		"template.serviceAccount": func(s *driver.Service, c *driver.ServiceConfig) { s.ServiceAccount = c.ServiceAccount },
		"template.timeout":        func(s *driver.Service, c *driver.ServiceConfig) { s.Timeout = c.Timeout },
		"template.executionEnvironment": func(s *driver.Service, c *driver.ServiceConfig) {
			s.ExecutionEnvironment = c.ExecutionEnvironment
		},
		"template.maxInstanceRequestConcurrency": func(s *driver.Service, c *driver.ServiceConfig) {
			s.MaxInstanceRequestConcurrency = c.MaxInstanceRequestConcurrency
		},
		"template.sessionAffinity": func(s *driver.Service, c *driver.ServiceConfig) { s.SessionAffinity = c.SessionAffinity },
		fieldTemplateLabels:        func(s *driver.Service, c *driver.ServiceConfig) { s.TemplateLabels = cloneMap(c.TemplateLabels) },
		fieldTemplateAnnotations: func(s *driver.Service, c *driver.ServiceConfig) {
			s.TemplateAnnotations = cloneMap(c.TemplateAnnotations)
		},
		fieldTemplateScaling:   func(s *driver.Service, c *driver.ServiceConfig) { s.Scaling = cloneScaling(c.Scaling) },
		fieldTemplateVPCAccess: func(s *driver.Service, c *driver.ServiceConfig) { s.VPCAccess = cloneVPCAccess(c.VPCAccess) },
		"template.scaling.minInstanceCount": mergeScaling(func(dst, src *driver.ServiceScaling) {
			dst.MinInstanceCount = src.MinInstanceCount
		}),
		"template.scaling.maxInstanceCount": mergeScaling(func(dst, src *driver.ServiceScaling) {
			dst.MaxInstanceCount = src.MaxInstanceCount
		}),
		"template.vpcAccess.connector": mergeVPCAccess(func(dst, src *driver.VpcAccess) { dst.Connector = src.Connector }),
		"template.vpcAccess.egress":    mergeVPCAccess(func(dst, src *driver.VpcAccess) { dst.Egress = src.Egress }),
		"template.vpcAccess.networkInterfaces": mergeVPCAccess(func(dst, src *driver.VpcAccess) {
			dst.NetworkInterfaces = cloneVPCAccess(src).NetworkInterfaces
		}),
	}
}

// mergeScaling applies set to the template scaling.
func mergeScaling(set func(dst, src *driver.ServiceScaling)) maskMerger {
	return func(s *driver.Service, c *driver.ServiceConfig) { mergeMessage(&s.Scaling, c.Scaling, set) }
}

// mergeVPCAccess is mergeScaling for the template VPC access.
func mergeVPCAccess(set func(dst, src *driver.VpcAccess)) maskMerger {
	return func(s *driver.Service, c *driver.ServiceConfig) { mergeMessage(&s.VPCAccess, c.VPCAccess, set) }
}

func orEmpty[T any](v *T) *T {
	if v == nil {
		return new(T)
	}

	return v
}

func orDefault[T comparable](v, def T) T {
	var unset T
	if v == unset {
		return def
	}

	return v
}
