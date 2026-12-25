package cloudrun

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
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
)

// CreateService stores a service spec, materializes its first revision, and
// returns the reconciled service serving traffic at a stable URL.
//
//nolint:gocritic // hugeParam: cfg is passed by value to satisfy the CloudRun driver interface.
func (m *Mock) CreateService(_ context.Context, cfg driver.ServiceConfig) (*driver.Service, error) {
	name := lastSegment(cfg.Name)
	if name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "service name is required")
	}

	if err := validateServiceID(name, cfg.Annotations); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.createServiceLocked(name, &cfg)
}

func (m *Mock) createServiceLocked(name string, cfg *driver.ServiceConfig) (*driver.Service, error) {
	if m.services.Has(name) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "Resource '%s' already exists.", name)
	}

	now := m.opts.Clock.Now()
	svc := &driver.Service{
		Name:       name,
		UID:        newID(uidBytes),
		Generation: 1,
		CreateTime: now,
		Location:   regionOrDefault(cfg.Location),

		LocationDefaulted: cfg.Location == "",
		Project:           cfg.Project,
	}
	applyServiceConfig(svc, cfg)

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
		return cloneService(svc), nil
	}

	m.revisions.Set(rev.Name, rev)
	reconcile(svc, rev, now, svc.Location)

	m.services.Set(name, svc)

	return cloneService(svc), nil
}

// GetService returns a service by id or fully qualified name.
func (m *Mock) GetService(_ context.Context, name string) (*driver.Service, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	svc, ok := m.services.Get(lastSegment(name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "service %q not found", lastSegment(name))
	}

	return cloneService(svc), nil
}

// ListServices returns every stored service, sorted by id.
func (m *Mock) ListServices(_ context.Context) ([]driver.Service, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	svcs := m.services.SortedValues()
	out := make([]driver.Service, 0, len(svcs))

	for _, s := range svcs {
		out = append(out, *cloneService(s))
	}

	return out, nil
}

// UpdateService applies an in-place update, materializes a new revision, bumps
// the generation, and returns the reconciled service.
//
//nolint:gocritic // hugeParam: cfg is passed by value to satisfy the CloudRun driver interface.
func (m *Mock) UpdateService(_ context.Context, cfg driver.ServiceConfig) (*driver.Service, error) {
	name := lastSegment(cfg.Name)
	if name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "service name is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	svc, ok := m.services.Get(name)
	if !ok {
		if cfg.AllowMissing {
			if err := validateServiceID(name, cfg.Annotations); err != nil {
				return nil, err
			}

			return m.createServiceLocked(name, &cfg)
		}

		return nil, notFound("service", name)
	}

	if err := checkEtag(cfg.Etag, svc.Etag); err != nil {
		return nil, err
	}

	return m.updateServiceLocked(svc, &cfg)
}

// updateServiceLocked applies cfg to a copy of stored, so a rejected or
// validate-only update persists nothing.
func (m *Mock) updateServiceLocked(stored *driver.Service, cfg *driver.ServiceConfig) (*driver.Service, error) {
	svc := cloneService(stored)

	created, uid, gen := svc.CreateTime, svc.UID, svc.Generation+1
	before := snapshotTemplate(svc)

	applyUpdate(svc, cfg)
	keepFunctionAnnotation(svc, stored)

	if err := finalizeTemplate(svc); err != nil {
		return nil, err
	}

	svc.CreateTime, svc.UID = created, uid
	now := m.opts.Clock.Now()
	after := snapshotTemplate(svc)

	rev, err := m.nextRevision(svc, &before, &after, gen, now)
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
		m.revisions.Set(rev.Name, rev)
		reconcile(svc, rev, now, svc.Location)
	}

	m.services.Set(svc.Name, svc)

	return cloneService(svc), nil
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

// nextRevision returns the unstored revision this update cuts (nil when the
// template is unchanged) and validates the traffic split against it. Real Cloud
// Run cuts a revision only for a template change, never for a traffic-, label-
// or annotation-only update.
func (m *Mock) nextRevision(
	svc *driver.Service, before, after *templateSnapshot, gen int64, now time.Time,
) (*driver.Revision, error) {
	if templatesEqual(before, after) {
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
	millisPerCPU             = 1000
	defaultContainerCPUMilli = millisPerCPU
)

// finalizeTemplate validates the revision template and fills in the defaults
// Cloud Run applies: a 300s request timeout and, when maxInstanceRequestConcurrency
// is unset, 80 for a container with at least 1 vCPU and 1 otherwise.
func finalizeTemplate(svc *driver.Service) error {
	if svc.MaxInstanceRequestConcurrency < 0 || svc.MaxInstanceRequestConcurrency > maxConcurrency {
		return cerrors.Newf(cerrors.InvalidArgument,
			"template.maxInstanceRequestConcurrency must be between 0 and %d, got %d",
			maxConcurrency, svc.MaxInstanceRequestConcurrency)
	}

	if err := validateContainers("template.containers", svc.Containers); err != nil {
		return err
	}

	if err := validateServiceTemplate(svc); err != nil {
		return err
	}

	if svc.Timeout == "" {
		svc.Timeout = defaultTimeout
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

// cpuIntTolerance guards against float rounding drift when checking whether a
// CPU quantity >= 1 is a whole number.
const cpuIntTolerance = 1e-9

// parseCPUMilliChecked parses a Kubernetes-style CPU quantity ("2", "0.5", "500m")
// into millicores, returning false for empty, non-positive, non-finite, or
// unparseable values, or fractional values >= 1 vCPU.
func parseCPUMilliChecked(v string) (int, bool) {
	if v == "" || strings.TrimSpace(v) != v || strings.ContainsAny(v, "xX_eE") {
		return 0, false
	}

	if raw, ok := strings.CutSuffix(v, "m"); ok {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return 0, false
		}

		return n, true
	}

	return parseFloatCPUMilli(v)
}

func parseFloatCPUMilli(v string) (int, bool) {
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
		return 0, false
	}

	// Round down: rounding up would lift 0.0796 to the 0.08 minimum and 0.9996 to
	// a whole vCPU.
	scaled := f * millisPerCPU
	milli := math.Floor(scaled + cpuIntTolerance)

	if milli >= millisPerCPU && scaled-milli > cpuIntTolerance {
		return 0, false
	}

	return int(milli), true
}

// parseCPUMilli parses a Kubernetes-style CPU quantity ("2", "0.5", "500m")
// into millicores, returning the 1 vCPU default for anything unparseable.
func parseCPUMilli(v string) int {
	if n, ok := parseCPUMilliChecked(v); ok {
		return n
	}

	return defaultContainerCPUMilli
}

// applyUpdate overlays cfg onto svc: a maskless config (Terraform's full PUT)
// replaces every mutable field; a masked config merges only the named paths,
// preserving everything the caller did not send.
func applyUpdate(svc *driver.Service, cfg *driver.ServiceConfig) {
	if len(cfg.UpdateMask) == 0 {
		applyServiceConfig(svc, cfg)
		return
	}

	mergeServiceConfig(svc, cfg, newFieldMask(cfg.UpdateMask))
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
func (m *Mock) DeleteServiceWithOptions(
	_ context.Context, name string, opts driver.DeleteOptions,
) (*driver.Service, error) {
	id := lastSegment(name)

	m.mu.Lock()

	svc, ok := m.services.Get(id)
	if !ok {
		m.mu.Unlock()

		return nil, notFound("service", id)
	}

	if err := checkEtag(opts.Etag, svc.Etag); err != nil {
		m.mu.Unlock()

		return nil, err
	}

	removed := cloneService(svc)

	if opts.ValidateOnly {
		m.mu.Unlock()

		return removed, nil
	}

	m.services.Delete(id)

	for _, key := range m.revisions.Keys() {
		if rev, ok := m.revisions.Get(key); ok && rev.Service == id {
			m.revisions.Delete(key)
		}
	}

	m.mu.Unlock()

	m.handlersMu.Lock()
	delete(m.handlers, id)
	m.handlersMu.Unlock()

	return removed, nil
}

// ListRevisions returns every stored revision of the named service, sorted by id.
func (m *Mock) ListRevisions(_ context.Context, serviceName string) ([]driver.Revision, error) {
	id := lastSegment(serviceName)

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.services.Has(id) {
		return nil, cerrors.Newf(cerrors.NotFound, "service %q not found", id)
	}

	return collectByParent(m.revisions.SortedValues(), id,
		func(r *driver.Revision) string { return r.Service }, cloneRevision), nil
}

// GetRevision returns a revision by id or fully qualified name.
func (m *Mock) GetRevision(_ context.Context, name string) (*driver.Revision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rev, ok := m.revisions.Get(lastSegment(name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "revision %q not found", lastSegment(name))
	}

	return cloneRevision(rev), nil
}

// DeleteRevision removes a single revision of a service. Real Cloud Run
// refuses to delete a revision that is able to receive traffic, is the only
// revision of its service, or is the service's latest revision: deleting any
// of those would leave the service's own revision/traffic pointers dangling
// at a revision that no longer exists. See
// https://docs.cloud.google.com/run/docs/managing/revisions.
func (m *Mock) DeleteRevision(_ context.Context, name string) error {
	id := lastSegment(name)

	m.mu.Lock()
	defer m.mu.Unlock()

	rev, ok := m.revisions.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "revision %q not found", id)
	}

	if svc, ok := m.services.Get(rev.Service); ok {
		siblings := 0

		for _, r := range m.revisions.SortedValues() {
			if r.Service == rev.Service {
				siblings++
			}
		}

		if err := checkRevisionDeletable(svc, id, siblings); err != nil {
			return err
		}
	}

	m.revisions.Delete(id)

	return nil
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
	ingress := cfg.Ingress
	if ingress == "" {
		ingress = ingressDefault
	}

	launchStage := cfg.LaunchStage
	if launchStage == "" {
		launchStage = launchStageGA
	}

	svc.Description = cfg.Description
	svc.Ingress = ingress
	svc.LaunchStage = launchStage
	svc.Containers = cloneContainers(cfg.Containers)
	svc.ServiceAccount = cfg.ServiceAccount
	svc.Timeout = cfg.Timeout
	svc.ExecutionEnvironment = cfg.ExecutionEnvironment
	svc.MaxInstanceRequestConcurrency = cfg.MaxInstanceRequestConcurrency
	svc.SessionAffinity = cfg.SessionAffinity
	svc.VPCAccess = cloneVPCAccess(cfg.VPCAccess)
	svc.Scaling = cloneScaling(cfg.Scaling)
	svc.Traffic = cloneTraffic(cfg.Traffic)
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
}

// fieldMask is a parsed FieldMask over a Service PATCH body. A top-level path
// (e.g. "traffic") gates its field; a "template" (or "template.<sub>") path
// gates a revision-template field.
type fieldMask map[string]bool

func newFieldMask(paths []string) fieldMask {
	m := make(fieldMask, len(paths))
	for _, p := range paths {
		m[p] = true
	}

	return m
}

func (m fieldMask) has(field string) bool { return m[field] }

// hasTemplate reports whether the template as a whole ("template") or the named
// template subfield ("template.<sub>") is masked.
func (m fieldMask) hasTemplate(sub string) bool {
	return m["template"] || m["template."+sub]
}

// mergeServiceConfig overlays only the masked paths of cfg onto svc, leaving
// every unmasked field (containers, scaling, description, …) untouched.
func mergeServiceConfig(svc *driver.Service, cfg *driver.ServiceConfig, mask fieldMask) {
	mergeServiceLevel(svc, cfg, mask)
	mergeServiceExtras(svc, cfg, mask)
	mergeTemplateLevel(svc, cfg, mask)
}

func mergeServiceLevel(svc *driver.Service, cfg *driver.ServiceConfig, mask fieldMask) {
	if mask.has("description") {
		svc.Description = cfg.Description
	}

	if mask.has("ingress") {
		if cfg.Ingress != "" {
			svc.Ingress = cfg.Ingress
		} else {
			svc.Ingress = ingressDefault
		}
	}

	if mask.has("labels") {
		svc.Labels = cloneMap(cfg.Labels)
	}

	if mask.has("annotations") {
		svc.Annotations = cloneMap(cfg.Annotations)
	}

	if mask.has("traffic") {
		svc.Traffic = cloneTraffic(cfg.Traffic)
	}
}

func mergeServiceExtras(svc *driver.Service, cfg *driver.ServiceConfig, mask fieldMask) {
	if mask.has("invokerIamDisabled") {
		svc.InvokerIAMDisabled = cfg.InvokerIAMDisabled
	}

	if mask.has("customAudiences") {
		svc.CustomAudiences = append([]string(nil), cfg.CustomAudiences...)
	}

	if mask.has("client") {
		svc.Client = cfg.Client
	}

	if mask.has("clientVersion") {
		svc.ClientVersion = cfg.ClientVersion
	}

	if mask.has("scaling") || mask.has("scaling.minInstanceCount") {
		svc.MinInstances = cfg.MinInstances
	}
}

func mergeTemplateLevel(svc *driver.Service, cfg *driver.ServiceConfig, mask fieldMask) {
	for field, apply := range templateMergers() {
		if mask.hasTemplate(field) {
			apply(svc, cfg)
		}
	}
}

type templateMerger func(svc *driver.Service, cfg *driver.ServiceConfig)

// templateMergers copies each revision-template field a PATCH mask can name.
func templateMergers() map[string]templateMerger {
	return map[string]templateMerger{
		"revision":       func(s *driver.Service, c *driver.ServiceConfig) { s.Revision = c.Revision },
		"containers":     func(s *driver.Service, c *driver.ServiceConfig) { s.Containers = cloneContainers(c.Containers) },
		"scaling":        func(s *driver.Service, c *driver.ServiceConfig) { s.Scaling = cloneScaling(c.Scaling) },
		"vpcAccess":      func(s *driver.Service, c *driver.ServiceConfig) { s.VPCAccess = cloneVPCAccess(c.VPCAccess) },
		"serviceAccount": func(s *driver.Service, c *driver.ServiceConfig) { s.ServiceAccount = c.ServiceAccount },
		"timeout":        func(s *driver.Service, c *driver.ServiceConfig) { s.Timeout = c.Timeout },
		"executionEnvironment": func(s *driver.Service, c *driver.ServiceConfig) {
			s.ExecutionEnvironment = c.ExecutionEnvironment
		},
		"maxInstanceRequestConcurrency": func(s *driver.Service, c *driver.ServiceConfig) {
			s.MaxInstanceRequestConcurrency = c.MaxInstanceRequestConcurrency
		},
		"sessionAffinity": func(s *driver.Service, c *driver.ServiceConfig) { s.SessionAffinity = c.SessionAffinity },
		"labels":          func(s *driver.Service, c *driver.ServiceConfig) { s.TemplateLabels = cloneMap(c.TemplateLabels) },
		"annotations": func(s *driver.Service, c *driver.ServiceConfig) {
			s.TemplateAnnotations = cloneMap(c.TemplateAnnotations)
		},
	}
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
		Annotations:          svc.TemplateAnnotations,
		Revision:             svc.Revision,
	}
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
		UID:                  newID(uidBytes),
		Generation:           svc.Generation,
		Service:              svc.Name,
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
		Conditions: []driver.Condition{{Type: condReady, State: stateSucceeded}},
		Etag:       newEtag(now, svc.Generation),

		Labels:      cloneMap(svc.TemplateLabels),
		Annotations: cloneMap(svc.TemplateAnnotations),
	}

	return rev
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
	hash := svc.UID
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

func cloneService(s *driver.Service) *driver.Service {
	cp := *s
	cp.Containers = cloneContainers(s.Containers)
	cp.Labels = cloneMap(s.Labels)
	cp.Annotations = cloneMap(s.Annotations)
	cp.TemplateLabels = cloneMap(s.TemplateLabels)
	cp.TemplateAnnotations = cloneMap(s.TemplateAnnotations)
	cp.Conditions = append([]driver.Condition(nil), s.Conditions...)
	cp.Traffic = cloneTraffic(s.Traffic)
	cp.TrafficStatuses = cloneTraffic(s.TrafficStatuses)
	cp.VPCAccess = cloneVPCAccess(s.VPCAccess)
	cp.Scaling = cloneScaling(s.Scaling)
	cp.CustomAudiences = append([]string(nil), s.CustomAudiences...)

	if s.TerminalCondition != nil {
		tc := *s.TerminalCondition
		cp.TerminalCondition = &tc
	}

	return &cp
}

func cloneRevision(r *driver.Revision) *driver.Revision {
	cp := *r
	cp.Containers = cloneContainers(r.Containers)
	cp.Conditions = append([]driver.Condition(nil), r.Conditions...)
	cp.VPCAccess = cloneVPCAccess(r.VPCAccess)
	cp.Scaling = cloneScaling(r.Scaling)
	cp.Labels = cloneMap(r.Labels)
	cp.Annotations = cloneMap(r.Annotations)

	return &cp
}

func cloneTraffic(in []driver.TrafficTarget) []driver.TrafficTarget {
	if in == nil {
		return nil
	}

	return append([]driver.TrafficTarget(nil), in...)
}

func cloneScaling(in *driver.ServiceScaling) *driver.ServiceScaling {
	if in == nil {
		return nil
	}

	cp := *in

	return &cp
}
