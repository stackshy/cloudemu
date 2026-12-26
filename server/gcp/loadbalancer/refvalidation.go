package loadbalancer

// Upstream reference validation for the L7 front-end chain. Real GCP rejects a
// create/patch/set-action whose reference names a resource that does not exist
// in the same scope (400 invalid, "Invalid value for field ..."). This file
// centralizes those checks alongside the reference-integrity delete guards in
// l7frontend.go so no create/update in the chain can point at a resource that
// isn't there:
//
//	urlMap.defaultService / pathMatchers[].defaultService / pathRules[].service → backendService / backendBucket
//	targetHttp(s)Proxy.urlMap                                                   → urlMap
//	targetHttpsProxy.sslCertificates[]                                          → sslCertificate
//	forwardingRule.target                                                      → targetHttp(s)Proxy / targetPool
//	backendService.backends[].group                                            → instanceGroup / regionInstanceGroup
import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// validGCPBalancingModes are the GCP-recognized backendService.backends[].balancingMode
// values; an omitted mode defaults to UTILIZATION in real GCP and is accepted here too.
//
//nolint:gochecknoglobals // immutable lookup table, not mutable state
var validGCPBalancingModes = map[string]bool{
	"":            true,
	"UTILIZATION": true,
	"RATE":        true,
	"CONNECTION":  true,
}

// validateGCPResourceRefs rejects an opaque-resource create/patch body whose
// upstream reference names a resource that does not exist in the same scope.
// It is a no-op for collections without a validated upstream reference (a
// health check, target pool, ssl certificate, or instance group has none).
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) validateGCPResourceRefs(ctx context.Context, rp gcprest.ResourcePath, body map[string]any) error {
	switch rp.ResourceType {
	case resourceURLMaps:
		return h.validateURLMapServiceRefs(ctx, rp, body)
	case resourceTargetHTTPProxies, resourceTargetHTTPSProxies, resourceTargetTCPProxies,
		resourceTargetSSLProxies, resourceTargetGRPCProxies:
		return h.validateProxyRefs(ctx, rp, body)
	case resourceTargetPools:
		return h.validatePoolHealthChecks(ctx, rp, body)
	default:
		return nil
	}
}

// namedRef is one upstream reference found while walking a request body: the
// JSON field it came from (for the error message) and the reference value.
type namedRef struct {
	field string
	value string
}

// collectRefs walks v (a decoded JSON body) collecting every string value of a
// member whose key is in fields, recursing into maps and slices so a url-map's
// nested pathMatchers[].pathRules[].service is found alongside its top-level
// defaultService.
func collectRefs(v any, fields map[string]bool, out *[]namedRef) {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if fields[k] {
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
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) validateURLMapServiceRefs(ctx context.Context, rp gcprest.ResourcePath, body map[string]any) error {
	var refs []namedRef

	collectRefs(body, urlMapServiceFields, &refs)

	for _, ref := range refs {
		var err error

		switch {
		case isBackendBucketRef(ref.value):
			err = h.requireBackendBucket(ctx, ref)
		case isBackendServiceRef(ref.value):
			err = h.requireBackendService(ctx, rp, ref)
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
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) requireBackendService(ctx context.Context, rp gcprest.ResourcePath, ref namedRef) error {
	_, err := h.findTGByName(refContext(ctx, ref.value), rp, backendServiceName(ref.value))
	if cerrors.IsNotFound(err) {
		return invalidRefErr(ref.field, ref.value, "backend service")
	}

	return err
}

// requireBackendBucket rejects a url-map reference naming a backend bucket that
// does not exist. Backend buckets are global. A driver without the
// backend-bucket capability leaves the reference unvalidated.
func (h *Handler) requireBackendBucket(ctx context.Context, ref namedRef) error {
	store, ok := h.backendBucketStore()
	if !ok {
		return nil
	}

	_, err := store.GetGCPBackendBucket(ctx, lastPathSegment(ref.value))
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
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) validateProxyRefs(ctx context.Context, rp gcprest.ResourcePath, body map[string]any) error {
	if ref, ok := body[fieldService].(string); ok && ref != "" {
		if err := h.requireBackendService(ctx, rp, namedRef{field: fieldService, value: ref}); err != nil {
			return err
		}
	}

	for field, collection := range map[string]string{fieldURLMap: resourceURLMaps, fieldSslPolicy: resourceSslPolicies} {
		if ref, ok := body[field].(string); ok && ref != "" {
			if err := h.requireGCPResource(ctx, rp, collection, ref, field); err != nil {
				return err
			}
		}
	}

	switch rp.ResourceType {
	case resourceTargetGRPCProxies:
		return h.validateGRPCProxy(ctx, rp, body)
	case resourceTargetHTTPSProxies, resourceTargetSSLProxies:
		return h.validateCertificateRefs(ctx, rp, body)
	}

	return nil
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) validateCertificateRefs(ctx context.Context, rp gcprest.ResourcePath, body map[string]any) error {
	for _, ref := range stringList(body[fieldSslCertificates]) {
		if ref == "" {
			continue
		}

		if err := h.requireGCPResource(ctx, rp, resourceSslCertificates, ref, fieldSslCertificates); err != nil {
			return err
		}
	}

	return nil
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) validateGRPCProxy(ctx context.Context, rp gcprest.ResourcePath, body map[string]any) error {
	if ref, ok := body[fieldURLMap].(string); ok && ref != "" {
		return h.requireGRPCServices(ctx, rp, lastPathSegment(ref))
	}

	return nil
}

// requireGRPCServices rejects a URL map that routes to a backend service whose
// protocol is not GRPC.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) requireGRPCServices(ctx context.Context, rp gcprest.ResourcePath, urlMap string) error {
	store, ok := h.gcpStore()
	if !ok {
		return nil
	}

	res, err := store.GetGCPResource(ctx, resourceURLMaps, scopeKeyOf(rp), urlMap)
	if err != nil {
		return err
	}

	var refs []namedRef

	collectRefs(res.Body, urlMapServiceFields, &refs)

	for _, ref := range refs {
		if !isBackendServiceRef(ref.value) {
			continue
		}

		tg, err := h.findTGByName(refContext(ctx, ref.value), rp, backendServiceName(ref.value))
		if err == nil && tg.Protocol != "GRPC" {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for field 'resource.urlMap': '%s'. Its backend services must use protocol GRPC.", urlMap)
		}
	}

	return nil
}

// validatePoolHealthChecks rejects a target pool naming a legacy HTTP health
// check that does not exist. Legacy checks are global.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) validatePoolHealthChecks(ctx context.Context, rp gcprest.ResourcePath, body map[string]any) error {
	global := gcprest.ResourcePath{Project: rp.Project, Scope: gcprest.ScopeGlobal}

	for _, ref := range stringList(body[fieldHealthChecks]) {
		if !strings.Contains(ref, "/"+resourceHTTPHealthChecks+"/") {
			continue
		}

		if err := h.requireGCPResource(ctx, global, resourceHTTPHealthChecks, ref, fieldHealthChecks); err != nil {
			return err
		}
	}

	return nil
}

// requireGCPResource rejects when ref (a self-link or bare name) does not
// resolve to an existing collection resource in rp's scope. A driver with no
// GCP resource store leaves the reference unvalidated rather than blocking
// every create.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) requireGCPResource(ctx context.Context, rp gcprest.ResourcePath, collection, ref, field string) error {
	store, ok := h.gcpStore()
	if !ok {
		return nil
	}

	err := errOtherProject
	if refInProject(ref, rp.Project) {
		_, err = store.GetGCPResource(ctx, collection, scopeKeyOf(rp), lastPathSegment(ref))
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

// validateForwardingRuleInsert runs the port and target checks a forwarding
// rule insert must pass.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) validateForwardingRuleInsert(ctx context.Context, rp gcprest.ResourcePath,
	req *forwardingRuleRequest,
) error {
	if err := validateForwardingRulePorts(req); err != nil {
		return err
	}

	return h.validateForwardingRuleTarget(ctx, rp, req)
}

// validateForwardingRuleTarget rejects a forwarding rule whose target names a
// target-proxy or target-pool resource that does not exist in the same scope.
// Only the collections this handler implements are recognized; a reference to
// an unimplemented target type (targetSslProxies, targetTcpProxies, …) is left
// unvalidated rather than falsely rejected.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) validateForwardingRuleTarget(ctx context.Context, rp gcprest.ResourcePath,
	req *forwardingRuleRequest,
) error {
	target := req.Target
	if target == "" {
		return nil
	}

	// A PSC consumer rule has its own field rules (validatePSCTarget);
	// targetCollectionFor does not recognize a PSC target.
	if err := validatePSCTarget(rp, req); err != nil {
		return err
	}

	if err := h.validateAttachmentTarget(ctx, rp, target); err != nil {
		return err
	}

	collection := targetCollectionFor(target)
	switch collection {
	case "":
		return nil
	case resourceTargetInstances:
		// A target instance is zonal, so it is looked up in the zone it names.
		zone, name := refZone(target)
		zonal := gcprest.ResourcePath{Project: rp.Project, Scope: gcprest.ScopeZones, ScopeName: zone}

		return h.requireGCPResource(ctx, zonal, collection, name, "target")
	}

	return h.requireGCPResource(ctx, rp, collection, target, "target")
}

// targetCollectionFor extracts the collection segment of a forwarding rule's
// target reference, recognizing only the collections this handler implements.
func targetCollectionFor(ref string) string {
	for _, c := range []string{
		resourceTargetHTTPProxies, resourceTargetHTTPSProxies, resourceTargetTCPProxies, resourceTargetSSLProxies,
		resourceTargetGRPCProxies, resourceTargetPools, resourceTargetInstances,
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
		if parts[i] == gcprest.ScopeZones {
			zone = parts[i+1]
		}
	}

	return zone, parts[len(parts)-1]
}

// validateBackendRefs rejects a backend-service create/patch whose backends[]
// names an instance group or network endpoint group that does not exist, or
// sets an unrecognized balancingMode. The provider checks the groups again under
// its lock when it stores the backend service.
func (h *Handler) validateBackendRefs(ctx context.Context, backends []backend) error {
	store, ok := h.gcpStore()

	for i := range backends {
		if !validGCPBalancingModes[backends[i].BalancingMode] {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for field 'resource.backends[%d].balancingMode': '%s'.", i, backends[i].BalancingMode)
		}

		if !ok || backends[i].Group == "" {
			continue
		}

		collection, scope, name := lbdriver.ParseGCPBackendGroup(backends[i].Group)
		if collection == "" {
			continue
		}

		if err := h.lookupBackendGroup(ctx, store, backends[i].Group, collection, scope, name); err != nil {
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

func (h *Handler) lookupBackendGroup(
	ctx context.Context, store lbdriver.GCPComputeResourceStore, group, collection, scope, name string,
) error {
	if !refInProject(group, projectctx.ProjectOr(ctx, "")) {
		return errOtherProject
	}

	_, err := store.GetGCPResource(ctx, collection, scope, name)
	if cerrors.IsNotFound(err) && h.managedInstanceGroupExists(ctx, collection, scope, name) {
		return nil
	}

	return err
}

// errOtherProject stands in for a lookup of a reference to another project
// where GCP requires the referenced resource to be in the referrer's project,
// so the caller reports it the way it reports a missing resource.
var errOtherProject error = cerrors.New(cerrors.NotFound, "referenced resource is in another project")

// refInProject reports whether ref names a resource of project: it carries
// that project, or none (a bare name or a scope-relative path). An empty
// project accepts every reference.
func refInProject(ref, project string) bool {
	p := projectctx.FromPath(ref)

	return p == "" || project == "" || p == project
}

// refContext addresses the project ref names, or keeps ctx's project when ref
// carries none.
func refContext(ctx context.Context, ref string) context.Context {
	return projectctx.WithProject(ctx, projectctx.FromPath(ref))
}
