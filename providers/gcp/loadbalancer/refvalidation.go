package loadbalancer

// A request that refers to another resource is refused when that resource does
// not exist, 400 "Invalid value for field". A regional resource refers to its
// own region, a global one to global resources.

import (
	"context"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	pkgscope "github.com/stackshy/cloudemu/v2/services/scope"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var _ driver.GCPLoadBalancingChecks = (*Mock)(nil)

const (
	fieldService         = "service"
	fieldDefaultService  = "defaultService"
	fieldURLMap          = "urlMap"
	fieldSSLPolicy       = "sslPolicy"
	fieldSSLCertificates = "sslCertificates"
	fieldHealthChecks    = "healthChecks"
	fieldSecurityPolicy  = "securityPolicy"
	fieldTarget          = "target"

	// maxRulePorts is the API limit on ports[].
	maxRulePorts = 5

	pscTargetAllAPIs = "all-apis"
	pscTargetVPCSC   = "vpc-sc"
)

// errOtherProject stands in for the lookup of a resource that has to be in the
// project of the request and is not.
var errOtherProject error = cerrors.New(cerrors.NotFound, "referenced resource is in another project")

// place is a resource as a request addresses it. Scope is a region, a zone or
// "global".
type place struct{ Project, Scope, Collection, Name string }

// namedRef is a reference in a request body and the field it came from.
type namedRef struct{ field, value string }

// serviceFields are the fields of a URL map that name a backend service or a
// backend bucket.
func serviceFields() []string { return []string{fieldService, fieldDefaultService} }

func balancingModes() []string { return []string{"", "UTILIZATION", "RATE", "CONNECTION"} }

func regional(scope string) bool { return scope != "" && scope != backendBucketScope }

func lastPathSegment(ref string) string { return ref[strings.LastIndex(ref, "/")+1:] }

// refInProject reports whether ref names a resource of project. A reference
// without a project is to the same one.
func refInProject(ref, project string) bool {
	p := pkgscope.FromPath(ref)

	return p == "" || project == "" || p == project
}

// refContext addresses the project ref names, else that of ctx.
func refContext(ctx context.Context, ref string) context.Context {
	return pkgscope.WithProject(ctx, pkgscope.FromPath(ref))
}

func (m *Mock) placeOf(ctx context.Context, collection, scope, name string) *place {
	return &place{Project: m.project(ctx), Scope: scope, Collection: collection, Name: name}
}

func stringList(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))

		for _, e := range t {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}

		return out
	}

	return nil
}

// SetBuckets names the buckets a backend bucket can be on. Without them
// bucketName is not looked up.
func (m *Mock) SetBuckets(b BucketLister) { m.buckets = b }

// BucketLister is the part of Cloud Storage that backend buckets are checked
// against.
type BucketLister interface {
	ListBuckets(ctx context.Context) ([]storagedriver.BucketInfo, error)
}

// FindGCPBackendService implements driver.GCPLoadBalancingChecks.
func (m *Mock) FindGCPBackendService(ctx context.Context, scope, name string) (*driver.TargetGroupInfo, error) {
	tgs, err := m.DescribeTargetGroups(ctx, nil)
	if err != nil {
		return nil, err
	}

	key := driver.GCPScopedName(scope, name)
	for i := range tgs {
		if tgs[i].Name == key {
			return &tgs[i], nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "backend service %q not found", name)
}

// FindGCPForwardingRule implements driver.GCPLoadBalancingChecks.
func (m *Mock) FindGCPForwardingRule(ctx context.Context, scope, name string) (*driver.LBInfo, error) {
	lbs, err := m.DescribeLoadBalancers(ctx, nil)
	if err != nil {
		return nil, err
	}

	key := driver.GCPScopedName(scope, name)
	for i := range lbs {
		if lbs[i].Name == key {
			return &lbs[i], nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "forwarding rule %q not found", name)
}

// CheckNewGCPBackendService implements driver.GCPLoadBalancingChecks.
func (m *Mock) CheckNewGCPBackendService(ctx context.Context, scope, name string, refs *driver.GCPBackendServiceRefs) error {
	_, findErr := m.FindGCPBackendService(ctx, scope, name)
	if err := nameIsFree(findErr, "backend service "+name); err != nil {
		return err
	}

	return m.checkBackendServiceRefs(ctx, scope, refs)
}

// CheckGCPBackendServicePatch implements driver.GCPLoadBalancingChecks.
func (m *Mock) CheckGCPBackendServicePatch(ctx context.Context, scope, name string, refs *driver.GCPBackendServiceRefs) error {
	r := *refs

	if tg, err := m.FindGCPBackendService(ctx, scope, name); err == nil && r.Scheme == "" {
		r.Scheme = tg.Tags[driver.GCPServiceSchemeTag]
	}

	return m.checkBackendServiceRefs(ctx, scope, &r)
}

func (m *Mock) checkBackendServiceRefs(ctx context.Context, scope string, refs *driver.GCPBackendServiceRefs) error {
	if err := m.validateHealthCheckRefs(ctx, m.placeOf(ctx, "", scope, ""), refs.Scheme, refs.HealthChecks); err != nil {
		return err
	}

	return m.validateBackendRefs(ctx, refs.Backends)
}

func nameIsFree(findErr error, what string) error {
	switch {
	case findErr == nil:
		return cerrors.New(cerrors.AlreadyExists, what+" already exists")
	case cerrors.IsNotFound(findErr):
		return nil
	}

	return findErr
}

// CheckNewGCPForwardingRule implements driver.GCPLoadBalancingChecks.
func (m *Mock) CheckNewGCPForwardingRule(ctx context.Context, scope, name string, rule *driver.GCPForwardingRuleRefs) error {
	_, findErr := m.FindGCPForwardingRule(ctx, scope, name)
	if err := nameIsFree(findErr, "forwarding rule "+name); err != nil {
		return err
	}

	if rule.AllPorts && (rule.PortRange != "" || rule.Ports > 0) {
		return cerrors.New(cerrors.InvalidArgument,
			"Invalid value for field 'resource.allPorts': 'true'. portRange and ports cannot be used with allPorts.")
	}

	if rule.Ports > maxRulePorts {
		return cerrors.New(cerrors.InvalidArgument,
			"Invalid value for field 'resource.ports': too many ports, at most 5 are allowed.")
	}

	return m.checkRuleTarget(ctx, m.placeOf(ctx, collForwardingRules, scope, name), rule)
}

// CheckGCPRuleTarget implements driver.GCPLoadBalancingChecks.
func (m *Mock) CheckGCPRuleTarget(ctx context.Context, scope, name, target string) error {
	if target == "" {
		return cerrors.NewReason(cerrors.InvalidArgument, "required", "Required field 'target' not specified")
	}

	lb, err := m.FindGCPForwardingRule(ctx, scope, name)
	if err != nil {
		return err
	}

	collection := targetCollectionFor(target)
	if collection == "" || collection != targetCollectionFor(lb.Tags[driver.GCPRuleTargetTag]) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'target.target': '%s'. The new target must be of the same type as the old target.", target)
	}

	return m.checkRuleTarget(ctx, m.placeOf(ctx, collForwardingRules, scope, name), &driver.GCPForwardingRuleRefs{Target: target})
}

// checkRuleTarget refuses a rule whose target does not exist. A target of a
// type the emulator does not have passes.
func (m *Mock) checkRuleTarget(ctx context.Context, rp *place, rule *driver.GCPForwardingRuleRefs) error {
	target := rule.Target
	if target == "" {
		return nil
	}

	if err := validatePSCTarget(rp, rule); err != nil {
		return err
	}

	if err := m.validateAttachmentTarget(ctx, rp, target); err != nil {
		return err
	}

	switch collection := targetCollectionFor(target); collection {
	case "":
		return nil
	case collTargetInstances:
		// A target instance is zonal, so it is looked up in the zone it names.
		zone, name := refZone(target)

		return m.requireGCPResource(ctx, &place{Project: rp.Project, Scope: zone}, collection, name, fieldTarget)
	default:
		return m.requireGCPResource(ctx, rp, collection, target, fieldTarget)
	}
}

// CheckGCPRuleAttachment implements driver.GCPLoadBalancingChecks.
func (m *Mock) CheckGCPRuleAttachment(ctx context.Context, scope, target string) error {
	return m.validateAttachmentTarget(ctx, m.placeOf(ctx, collForwardingRules, scope, ""), target)
}

// CheckRuleBackendGCP implements driver.GCPLoadBalancingChecks. An internal
// passthrough rule uses a backend service of its own project.
func (m *Mock) CheckRuleBackendGCP(ctx context.Context, scope, ref string) (*driver.TargetGroupInfo, error) {
	if !refInProject(ref, m.project(ctx)) {
		return nil, invalidRefErr("backendService", ref, "backend service")
	}

	return m.FindGCPBackendService(ctx, scope, driver.GCPBackendServiceName(ref))
}

// CheckNewGCPResource implements driver.GCPLoadBalancingChecks.
func (m *Mock) CheckNewGCPResource(ctx context.Context, collection, scope string, body map[string]any) error {
	if str(body, fieldName) == "" {
		return cerrors.New(cerrors.InvalidArgument, "name required")
	}

	return m.CheckGCPReferences(ctx, collection, scope, body)
}

// CheckGCPReferences implements driver.GCPLoadBalancingChecks.
func (m *Mock) CheckGCPReferences(ctx context.Context, collection, scope string, body map[string]any) error {
	rp := m.placeOf(ctx, collection, scope, "")

	switch collection {
	case collURLMaps:
		return m.validateURLMapServiceRefs(ctx, rp, body)
	case collTargetHTTPProxies, collTargetHTTPSProxies, collTargetTCPProxies, collTargetSSLProxies, collTargetGRPCProxies:
		return m.validateProxyRefs(ctx, rp, body)
	case collTargetPools:
		return m.validatePoolHealthChecks(ctx, rp, body)
	}

	return nil
}

// CheckGCPPoolBackup implements driver.GCPLoadBalancingChecks.
func (m *Mock) CheckGCPPoolBackup(ctx context.Context, scope, target string, ratio *float64) error {
	if target == "" {
		return nil
	}

	if err := m.requireGCPResource(ctx, m.placeOf(ctx, "", scope, ""), collTargetPools, target, fieldTarget); err != nil {
		return err
	}

	if ratio == nil || *ratio < 0 || *ratio > 1 {
		return cerrors.New(cerrors.InvalidArgument, "Invalid value for field 'failoverRatio'.")
	}

	return nil
}

// CheckGCPSecurityPolicy implements driver.GCPLoadBalancingChecks.
func (m *Mock) CheckGCPSecurityPolicy(ctx context.Context, scope, ref, policyType string) error {
	return m.requireSecurityPolicy(ctx, m.placeOf(ctx, "", scope, ""), ref, policyType)
}

// CheckGCPStorageBucket implements driver.GCPLoadBalancingChecks.
func (m *Mock) CheckGCPStorageBucket(ctx context.Context, name string) error {
	if name == "" || m.buckets == nil {
		return nil
	}

	buckets, err := m.buckets.ListBuckets(ctx)
	if err != nil {
		return err
	}

	for i := range buckets {
		if buckets[i].Name == name {
			return nil
		}
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value for field 'resource.bucketName': '%s'. The referenced Cloud Storage bucket cannot be found.", name)
}

// CheckGCPCachePath implements driver.GCPLoadBalancingChecks.
func (*Mock) CheckGCPCachePath(_ context.Context, path string, cacheTags []string) error {
	if len(cacheTags) == 0 && !strings.HasPrefix(path, "/") {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'resource.path': '%s'. The path must start with '/'.", path)
	}

	return nil
}

// collectRefs walks v (a decoded JSON body) collecting every string value of a
// member whose key is in fields, recursing into maps and slices so a url-map's
// nested pathMatchers[].pathRules[].service is found alongside its top-level
// defaultService.
func collectRefs(v any, fields []string, out *[]namedRef) {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if slices.Contains(fields, k) {
				if s, ok := val.(string); ok && s != "" {
					*out = append(*out, namedRef{field: k, value: s})
				}
			}

			collectRefs(val, fields, out)
		}
	case []any:
		for _, e := range t {
			collectRefs(e, fields, out)
		}
	}
}

// validateURLMapServiceRefs rejects a url-map body whose defaultService, or any
// nested pathMatchers[].defaultService / pathRules[].service, names a backend
// service or backend bucket that does not exist. The same fields name either
// collection: a backendBuckets/{name} self-link (Cloud CDN / static-content
// routing, e.g. google_compute_backend_bucket.self_link) must resolve to an
// existing global backend bucket; a bare name or backendServices reference must
// resolve to a backend service in the url-map's scope. A reference to any other
// collection is left unvalidated, mirroring targetCollectionFor's allowlist for
// forwarding-rule targets.
func (m *Mock) validateURLMapServiceRefs(ctx context.Context, rp *place, body map[string]any) error {
	var refs []namedRef

	collectRefs(body, serviceFields(), &refs)

	for _, ref := range refs {
		var err error

		switch {
		case isBackendBucketRef(ref.value):
			err = m.requireBackendBucket(ctx, ref)
		case isBackendServiceRef(ref.value):
			err = m.requireBackendService(ctx, rp, ref)
		}

		if err != nil {
			return err
		}
	}

	return nil
}

// requireBackendService rejects a url-map reference naming a backend service
// that does not exist in the url-map's scope. The service is looked up in the
// project the reference names: a URL map may use a backend service of another
// project (cross-project service referencing).
func (m *Mock) requireBackendService(ctx context.Context, rp *place, ref namedRef) error {
	_, err := m.FindGCPBackendService(refContext(ctx, ref.value), rp.Scope, driver.GCPBackendServiceName(ref.value))
	if cerrors.IsNotFound(err) {
		return invalidRefErr(ref.field, ref.value, "backend service")
	}

	return err
}

// requireBackendBucket rejects a url-map reference naming a backend bucket that
// does not exist. Backend buckets are global.
func (m *Mock) requireBackendBucket(ctx context.Context, ref namedRef) error {
	_, err := m.GetGCPBackendBucket(ctx, lastPathSegment(ref.value))
	if cerrors.IsNotFound(err) {
		return invalidRefErr(ref.field, ref.value, "backend bucket")
	}

	return err
}

// isBackendServiceRef reports whether ref names the backendServices
// collection: either a bare name (no path separators, the common case for a
// same-scope reference) or a self-link/relative path containing
// "/backendServices/". A backendBuckets self-link is matched first by
// isBackendBucketRef; any other collection is left unvalidated.
func isBackendServiceRef(ref string) bool {
	return !strings.Contains(ref, "/") || strings.Contains(ref, "/backendServices/")
}

// validateProxyRefs rejects a target-proxy body whose urlMap, service,
// sslPolicy or sslCertificates[] names a resource that does not exist in the
// same scope.
func (m *Mock) validateProxyRefs(ctx context.Context, rp *place, body map[string]any) error {
	if ref, ok := body[fieldService].(string); ok && ref != "" {
		if err := m.requireBackendService(ctx, rp, namedRef{field: fieldService, value: ref}); err != nil {
			return err
		}
	}

	for field, collection := range map[string]string{fieldURLMap: collURLMaps, fieldSSLPolicy: collSSLPolicies} {
		if ref, ok := body[field].(string); ok && ref != "" {
			if err := m.requireGCPResource(ctx, rp, collection, ref, field); err != nil {
				return err
			}
		}
	}

	switch rp.Collection {
	case collTargetGRPCProxies:
		return m.validateGRPCProxy(ctx, rp, body)
	case collTargetHTTPSProxies, collTargetSSLProxies:
		return m.validateCertificateRefs(ctx, rp, body)
	}

	return nil
}

func (m *Mock) validateCertificateRefs(ctx context.Context, rp *place, body map[string]any) error {
	for _, ref := range stringList(body[fieldSSLCertificates]) {
		if ref == "" {
			continue
		}

		if err := m.requireGCPResource(ctx, rp, collSSLCertificates, ref, fieldSSLCertificates); err != nil {
			return err
		}
	}

	return nil
}

func (m *Mock) validateGRPCProxy(ctx context.Context, rp *place, body map[string]any) error {
	if ref, ok := body[fieldURLMap].(string); ok && ref != "" {
		return m.requireGRPCServices(ctx, rp, lastPathSegment(ref))
	}

	return nil
}

// requireGRPCServices rejects a URL map that routes to a backend service whose
// protocol is not GRPC.
func (m *Mock) requireGRPCServices(ctx context.Context, rp *place, urlMap string) error {
	res, err := m.GetGCPResource(ctx, collURLMaps, rp.Scope, urlMap)
	if err != nil {
		return err
	}

	var refs []namedRef

	collectRefs(res.Body, serviceFields(), &refs)

	for _, ref := range refs {
		if !isBackendServiceRef(ref.value) {
			continue
		}

		tg, err := m.FindGCPBackendService(refContext(ctx, ref.value), rp.Scope, driver.GCPBackendServiceName(ref.value))
		if err == nil && tg.Protocol != protoGRPC {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for field 'resource.urlMap': '%s'. Its backend services must use protocol GRPC.", urlMap)
		}
	}

	return nil
}

// validatePoolHealthChecks rejects a target pool naming a legacy HTTP health
// check that does not exist. Legacy checks are global.
func (m *Mock) validatePoolHealthChecks(ctx context.Context, rp *place, body map[string]any) error {
	global := &place{Project: rp.Project, Scope: backendBucketScope}

	for _, ref := range stringList(body[fieldHealthChecks]) {
		if !strings.Contains(ref, "/"+collHTTPHealthChecks+"/") {
			continue
		}

		if err := m.requireGCPResource(ctx, global, collHTTPHealthChecks, ref, fieldHealthChecks); err != nil {
			return err
		}
	}

	return nil
}

// requireGCPResource rejects when ref (a self-link or bare name) does not
// resolve to an existing collection resource in rp's scope.
func (m *Mock) requireGCPResource(ctx context.Context, rp *place, collection, ref, field string) error {
	err := errOtherProject
	if refInProject(ref, rp.Project) {
		_, err = m.GetGCPResource(ctx, collection, rp.Scope, lastPathSegment(ref))
	}

	if err == nil {
		return nil
	}

	if cerrors.IsNotFound(err) {
		return invalidRefErr(field, ref, singularOf(collection))
	}

	return err
}

// invalidRefErr renders the GCP "Invalid value for field" InvalidArgument
// rejection for a dangling upstream reference.
func invalidRefErr(field, ref, noun string) error {
	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value for field 'resource.%s': '%s'. The referenced %s resource cannot be found.", field, ref, noun)
}

// targetCollectionFor extracts the collection segment of a forwarding rule's
// target reference, recognizing only the collections the emulator has.
func targetCollectionFor(ref string) string {
	for _, c := range []string{
		collTargetHTTPProxies, collTargetHTTPSProxies, collTargetTCPProxies, collTargetSSLProxies,
		collTargetGRPCProxies, collTargetPools, collTargetInstances,
	} {
		if strings.Contains(ref, "/"+c+"/") {
			return c
		}
	}

	return ""
}

// refZone returns the zone and name of a zonal resource reference.
func refZone(ref string) (zone, name string) {
	parts := strings.Split(ref, "/")

	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "zones" {
			zone = parts[i+1]
		}
	}

	return zone, parts[len(parts)-1]
}

// validateBackendRefs rejects a backend-service create/patch whose backends[]
// names an instance group or network endpoint group that does not exist, or
// sets an unrecognized balancingMode.
func (m *Mock) validateBackendRefs(ctx context.Context, backends []driver.GCPBackendRef) error {
	for i := range backends {
		if !slices.Contains(balancingModes(), backends[i].BalancingMode) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for field 'resource.backends[%d].balancingMode': '%s'.", i, backends[i].BalancingMode)
		}

		if backends[i].Group == "" {
			continue
		}

		collection, location, name := driver.ParseGCPGroupRef(backends[i].Group)
		if collection == "" {
			continue
		}

		err := errOtherProject
		if refInProject(backends[i].Group, pkgscope.ProjectOr(ctx, "")) {
			_, err = m.GetGCPResource(ctx, collection, location, name)
		}

		if err != nil {
			if cerrors.IsNotFound(err) {
				return cerrors.Newf(cerrors.InvalidArgument,
					"Invalid value for field 'resource.backends[%d].group': '%s'. The referenced %s resource cannot be found.",
					i, backends[i].Group, singularOf(collection))
			}

			return err
		}
	}

	return nil
}

// isBackendBucketRef reports whether ref is a backendBuckets self-link or
// relative path (full URL or "projects/{p}/global/backendBuckets/{name}").
func isBackendBucketRef(ref string) bool {
	return strings.Contains(ref, "/"+driver.GCPBackendBucketCollection+"/")
}

// validateHealthCheckRefs rejects a create/patch whose healthChecks[] names a
// health check that does not exist, matching real GCP's "Invalid value for
// field 'resource.healthChecks[N]'" rejection. Each ref is resolved in the scope
// it names: a regional backend service may use a global health check only for
// the INTERNAL scheme.
func (m *Mock) validateHealthCheckRefs(ctx context.Context, rp *place, scheme string, refs []string) error {
	if len(refs) == 0 {
		return nil
	}

	own := rp.Scope

	for i, ref := range refs {
		scope := hcRefScope(ref, own)
		if err := checkHealthCheckScope(i, ref, own, scope, scheme); err != nil {
			return err
		}

		err := errOtherProject
		if refInProject(ref, rp.Project) {
			_, err = m.GetGCPResource(ctx, collHealthChecks, scope, lastPathSegment(ref))
		}

		if err == nil {
			continue
		}

		if cerrors.IsNotFound(err) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for field 'resource.healthChecks[%d]': '%s'. The referenced health check resource cannot be found.", i, ref)
		}

		return err
	}

	return nil
}

// checkHealthCheckScope enforces the health-check scope rules for the i-th ref:
// a global backend service uses global checks only, and a regional one uses
// checks in its own region, or global ones for the INTERNAL scheme. A
// regional backend service with no scheme is INTERNAL, the API default.
func checkHealthCheckScope(i int, ref, own, scope, scheme string) error {
	if scope == own {
		return nil
	}

	if own != backendBucketScope && scope == backendBucketScope {
		if scheme == "" {
			scheme = schemeInternal
		}

		// Only the internal passthrough load balancer takes a global check.
		if scheme == schemeInternal {
			return nil
		}

		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'resource.healthChecks[%d]': '%s'. "+
				"A regional backend service with load balancing scheme %s must use a regional health check.", i, ref, scheme)
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value for field 'resource.healthChecks[%d]': '%s'. "+
			"The health check must be in the same scope as the backend service.", i, ref)
}

// hcRefScope returns the scope a health-check reference names: "global" for a
// .../global/healthChecks/x ref, the region for .../regions/{r}/healthChecks/x,
// and ownScope for a bare name. It accepts full URLs and the relative
// projects/p/... form Terraform uses as a resource id.
func hcRefScope(ref, ownScope string) string {
	parts := strings.Split(ref, "/")

	for i := 1; i < len(parts); i++ {
		if parts[i] != collHealthChecks {
			continue
		}

		if parts[i-1] == backendBucketScope {
			return backendBucketScope
		}

		if i >= 2 && parts[i-2] == "regions" {
			return parts[i-1]
		}
	}

	return ownScope
}

// validateAttachmentTarget checks a PSC consumer rule's service-attachment
// target: the rule must be regional, in the attachment's region, and the
// attachment must exist: GCP refuses an endpoint for an attachment it cannot
// find.
func (m *Mock) validateAttachmentTarget(ctx context.Context, rp *place, target string) error {
	if !strings.Contains(target, driver.GCPAttachmentSegment) {
		return nil
	}

	region, name, parsed := driver.ParseGCPAttachmentRef(target)
	if !parsed || !regional(rp.Scope) || region != rp.Scope {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'resource.target': '%s'. A service attachment target must be in the forwarding rule's region.",
			target)
	}

	if _, err := m.GetGCPServiceAttachment(refContext(ctx, target), region, name); err != nil {
		if cerrors.IsNotFound(err) {
			return invalidRefErr("target", target, "serviceAttachment")
		}

		return err
	}

	return nil
}

// isGoogleAPIsBundle reports whether target names a PSC Google APIs bundle.
func isGoogleAPIsBundle(target string) bool {
	return target == pscTargetAllAPIs || target == pscTargetVPCSC
}

// isPSCTarget reports whether a forwarding rule with this target is a PSC
// consumer rule.
func isPSCTarget(target string) bool {
	return isGoogleAPIsBundle(target) || strings.Contains(target, driver.GCPAttachmentSegment)
}

// validatePSCTarget checks the fields GCP constrains on a Private Service
// Connect consumer rule; a rule whose target is not a PSC target passes:
//
//   - a Google APIs bundle (all-apis / vpc-sc) is only valid on a global rule;
//   - the consumer VPC must be named: the endpoint is an internal address in
//     that network, so a PSC rule without a network is refused;
//   - loadBalancingScheme must be empty: a PSC endpoint is not a load
//     balancer, and GCP refuses any explicit scheme (EXTERNAL, INTERNAL, and so on).
func validatePSCTarget(rp *place, req *driver.GCPForwardingRuleRefs) error {
	if !isPSCTarget(req.Target) {
		return nil
	}

	if isGoogleAPIsBundle(req.Target) && rp.Scope != backendBucketScope {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'resource.target': '%s'. A Google APIs bundle target is only valid on a global forwarding rule.",
			req.Target)
	}

	if req.Network == "" {
		return cerrors.New(cerrors.InvalidArgument,
			"Invalid value for field 'resource.network': ''. A network must be specified for a Private Service Connect forwarding rule.")
	}

	if req.Scheme != "" {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'resource.loadBalancingScheme': '%s'. "+
				"The load balancing scheme must be empty for a Private Service Connect forwarding rule.",
			req.Scheme)
	}

	return nil
}

func (m *Mock) requireSecurityPolicy(ctx context.Context, rp *place, ref, wantType string) error {
	if ref == "" {
		return nil
	}

	res, err := m.GetGCPResource(ctx, collSecurityPolicies, rp.Scope, lastPathSegment(ref))
	if cerrors.IsNotFound(err) || (err == nil && !refInProject(ref, rp.Project)) {
		return invalidRefErr(fieldSecurityPolicy, ref, "security_policy")
	}

	if err != nil {
		return err
	}

	if typ, _ := res.Body["type"].(string); typ != wantType {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'resource.securityPolicy': '%s'. The security policy must be of type %s.", ref, wantType)
	}

	return nil
}
