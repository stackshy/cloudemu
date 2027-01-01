package frontdoor

import (
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

// Origin and route property keys, enum values, defaults and ranges, taken from
// the Microsoft.Cdn 2024-02-01 schema (Microsoft.Cdn/stable/2024-02-01/afdx.json:
// AFDOriginProperties, AFDOriginUpdatePropertiesParameters, RouteProperties,
// RouteUpdatePropertiesParameters).
const (
	hostNameKey             = "hostName"
	httpPortKey             = "httpPort"
	httpsPortKey            = "httpsPort"
	priorityKey             = "priority"
	weightKey               = "weight"
	enabledStateKey         = "enabledState"
	enforceCertNameCheckKey = "enforceCertificateNameCheck"

	forwardingProtocolKey  = "forwardingProtocol"
	httpsRedirectKey       = "httpsRedirect"
	linkToDefaultDomainKey = "linkToDefaultDomain"
	supportedProtocolsKey  = "supportedProtocols"
	patternsToMatchKey     = "patternsToMatch"
	customDomainsKey       = "customDomains"
	ruleSetsKey            = "ruleSets"
	originGroupKey         = "originGroup"

	// Read-only values. The server fills them in on a read.
	provisioningStateKey = "provisioningState"
	deploymentStatusKey  = "deploymentStatus"
	endpointNameKey      = "endpointName"
	originGroupNameKey   = "originGroupName"

	stateEnabled  = "Enabled"
	stateDisabled = "Disabled"
	protocolHTTP  = "Http"
	protocolHTTPS = "Https"

	forwardMatchRequest = "MatchRequest"

	// httpPort.default and httpsPort.default.
	defaultHTTPPort  = 80
	defaultHTTPSPort = 443

	// httpPort/httpsPort 1-65535, priority 1-5, weight 1-1000.
	minPort     = 1
	maxPort     = 65535
	minPriority = 1
	maxPriority = 5
	minWeight   = 1
	maxWeight   = 1000
)

// Azure's messages for the two dependency refusals, reproduced so a client
// matching on them behaves the same against cloudemu.
const (
	// hashicorp/terraform-provider-azurerm#27652 (AFDOriginsClient#Delete: StatusCode=400).
	lastOriginMsg = "Cannot disable or delete the last origin when the origin group is still associated with " +
		"a route or a rule. Please disassociate the origin group and try again."
	// Azure/bicep#13502.
	routeConflictMsg = "The route domains, paths and protocols configuration has a conflict."
)

// grandchildKey keys the origin and route stores by
// (resourceGroup, profile, parent, name), where parent is the origin group (for
// an origin) or the endpoint (for a route).
func grandchildKey(rg, profile, parent, name string) string {
	return childKey(rg, profile, parent) + "/" + strings.ToLower(name)
}

// dropKeys removes the values of props that are computed or kept elsewhere.
func dropKeys(props map[string]any, keys ...string) {
	for _, k := range keys {
		delete(props, k)
	}
}

// sameParent reports whether a grandchild's (rg, profile, parent) matches the
// wanted triple, case-insensitively (ARM names are case-insensitive).
func sameParent(rg, profile, parent, wantRG, wantProfile, wantParent string) bool {
	return strings.EqualFold(rg, wantRG) && strings.EqualFold(profile, wantProfile) &&
		strings.EqualFold(parent, wantParent)
}

// checkRange rejects a numeric property outside [lo, hi] or not an integer. An
// absent key passes.
func checkRange(props map[string]any, key string, lo, hi int64) error {
	v, ok := props[key]
	if !ok || v == nil {
		return nil
	}

	n, isNum := toFloat(v)
	if !isNum || n < float64(lo) || n > float64(hi) || n != float64(int64(n)) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"front door origin properties.%s must be an integer between %d and %d", key, lo, hi)
	}

	return nil
}

// toFloat reads a JSON-decoded (float64) or Go-typed integer value.
func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

// checkEnum rejects a string property that is not one of allowed. An absent key
// passes.
func checkEnum(props map[string]any, kind, key string, allowed []string) error {
	v, ok := props[key]
	if !ok || v == nil {
		return nil
	}

	if s, isStr := v.(string); isStr && containsFold(allowed, s) {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"front door %s properties.%s must be one of %s", kind, key, strings.Join(allowed, ", "))
}

// eachString requires props[key], when present, to be a list of strings that
// all satisfy ok.
func eachString(props map[string]any, key string, ok func(string) bool, msg string) error {
	v, present := props[key]
	if !present || v == nil {
		return nil
	}

	list, isList := v.([]any)
	if !isList {
		return cerrors.New(cerrors.InvalidArgument, msg)
	}

	for _, item := range list {
		if s, isStr := item.(string); !isStr || !ok(s) {
			return cerrors.New(cerrors.InvalidArgument, msg)
		}
	}

	return nil
}

// stringList returns the string entries of a []any value.
func stringList(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))

	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}

	return out
}

func containsFold(list []string, s string) bool {
	for _, v := range list {
		if strings.EqualFold(v, s) {
			return true
		}
	}

	return false
}

// setDefault stores v under key when the key is absent or null.
func setDefault(props map[string]any, key string, v any) {
	if cur, ok := props[key]; !ok || cur == nil {
		props[key] = v
	}
}

func cloneTree(props map[string]any) map[string]any {
	out, _ := memstore.CloneTree(props).(map[string]any)

	return out
}

// overlay deep-copies base and replaces each top-level key patch supplies (ARM
// PATCH merge semantics).
func overlay(base, patch map[string]any) map[string]any {
	out := cloneTree(base)
	if out == nil {
		out = make(map[string]any, len(patch))
	}

	for k, v := range patch {
		out[k] = memstore.CloneTree(v)
	}

	return out
}
