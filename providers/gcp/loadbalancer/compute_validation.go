package loadbalancer

// Field rules for the compute load-balancing resources: names, enum values and
// the defaults compute.googleapis.com fills in. They run here so the Go library
// and the wire server behave the same.

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/fnv"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

var (
	_ driver.GCPBodyValidator        = (*Mock)(nil)
	_ driver.GCPSecurityPolicyRules  = (*Mock)(nil)
	_ driver.GCPNetworkEndpointStore = (*Mock)(nil)
)

// Opaque resource collections that have field rules.
const (
	collBackendServices    = "backendServices"
	collForwardingRules    = "forwardingRules"
	collHealthChecks       = "healthChecks"
	collHTTPHealthChecks   = "httpHealthChecks"
	collHTTPSHealthChecks  = "httpsHealthChecks"
	collURLMaps            = "urlMaps"
	collTargetHTTPProxies  = "targetHttpProxies"
	collTargetHTTPSProxies = "targetHttpsProxies"
	collTargetTCPProxies   = "targetTcpProxies"
	collTargetSSLProxies   = "targetSslProxies"
	collTargetGRPCProxies  = "targetGrpcProxies"
	collTargetInstances    = "targetInstances"
	collTargetPools        = "targetPools"
	collSSLCertificates    = "sslCertificates"
	collSSLPolicies        = "sslPolicies"
	collSecurityPolicies   = "securityPolicies"
	collNEGs               = driver.GCPNetworkEndpointGroupCollection
	collInstanceGroups     = driver.GCPInstanceGroupCollection
	collRegionGroups       = driver.GCPRegionInstanceGroupCollection

	fieldName        = "name"
	fieldType        = "type"
	fieldFingerprint = "fingerprint"
	fieldScheme      = "loadBalancingScheme"
	reservedPrefix   = "cloudemu:"

	schemeExternal        = "EXTERNAL"
	schemeExternalManaged = "EXTERNAL_MANAGED"
	schemeInternal        = "INTERNAL"
	schemeInternalManaged = "INTERNAL_MANAGED"
	schemeSelfManaged     = "INTERNAL_SELF_MANAGED"

	protoHTTP  = "HTTP"
	protoHTTPS = "HTTPS"
	protoHTTP2 = "HTTP2"
	protoTCP   = "TCP"
	protoSSL   = "SSL"
	protoUDP   = "UDP"
	protoGRPC  = "GRPC"

	proxyHeaderNone = "NONE"
)

// rfc1035 is the name pattern every compute resource must match.
var rfc1035 = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$`)

func backendProtocols() []string {
	return []string{protoHTTP, protoHTTPS, protoHTTP2, protoTCP, protoSSL, protoUDP, protoGRPC, "H2C", "UNSPECIFIED"}
}

func ruleProtocols() []string {
	return []string{protoTCP, protoUDP, "ESP", "AH", "SCTP", "ICMP", "L3_DEFAULT"}
}

func lbSchemes() []string {
	return []string{schemeExternal, schemeExternalManaged, schemeInternal, schemeInternalManaged, schemeSelfManaged}
}

func sessionAffinities() []string {
	return []string{
		proxyHeaderNone, "CLIENT_IP", "CLIENT_IP_PROTO", "CLIENT_IP_PORT_PROTO", "CLIENT_IP_NO_DESTINATION",
		"GENERATED_COOKIE", "HEADER_FIELD", "HTTP_COOKIE", "STRONG_COOKIE_AFFINITY",
	}
}

func compressionModes() []string { return []string{"AUTOMATIC", "DISABLED"} }

func proxyHeaders() []string { return []string{proxyHeaderNone, "PROXY_V1"} }

// checkEnum rejects a non-empty value outside allowed.
func checkEnum(field, value string, allowed []string) error {
	if value == "" || slices.Contains(allowed, value) {
		return nil
	}

	return invalidField(field, value)
}

func invalidField(field string, value any) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for field 'resource.%s': '%v'.", field, value)
}

func requiredField(field string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Required field 'resource.%s' not specified", field)
}

func checkName(name string) error {
	if !rfc1035.MatchString(name) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'resource.name': '%s'. Must be a match of regex '(?:[a-z](?:[-a-z0-9]{0,61}[a-z0-9])?)'", name)
	}

	return nil
}

func str(body map[string]any, key string) string {
	s, _ := body[key].(string)
	return s
}

// intOf reads a JSON number, which may also arrive as an int set in process.
func intOf(v any) (int, bool) {
	switch t := v.(type) {
	case float64:
		if t != math.Trunc(t) || math.Abs(t) > math.MaxInt32 {
			return 0, false
		}

		return int(t), true
	case int:
		return t, true
	case string:
		n, err := strconv.Atoi(t)
		return n, err == nil
	}

	return 0, false
}

func setDefault(body map[string]any, key string, value any) {
	if _, ok := body[key]; !ok {
		body[key] = value
	}
}

// ValidateGCPBody checks a backend service or forwarding rule request body.
func (*Mock) ValidateGCPBody(_ context.Context, collection string, body map[string]any, insert bool) error {
	if insert {
		if err := checkName(str(body, fieldName)); err != nil {
			return err
		}
	}

	switch collection {
	case collBackendServices:
		return checkEnums(body, map[string][]string{
			"protocol": backendProtocols(), fieldScheme: lbSchemes(),
			"sessionAffinity": sessionAffinities(), "compressionMode": compressionModes(),
		})
	case collForwardingRules:
		return checkEnums(body, map[string][]string{"IPProtocol": ruleProtocols(), fieldScheme: lbSchemes()})
	}

	return nil
}

// checkEnums checks fields in name order so the reported field is stable.
func checkEnums(body map[string]any, rules map[string][]string) error {
	fields := make([]string, 0, len(rules))
	for f := range rules {
		fields = append(fields, f)
	}

	slices.Sort(fields)

	for _, f := range fields {
		if err := checkEnum(f, str(body, f), rules[f]); err != nil {
			return err
		}
	}

	return nil
}

// collectionPreparers holds the per-collection validation and default filling
// run on every insert and update of an opaque resource.
func (m *Mock) collectionPreparer(collection string) func(*driver.GCPResource) error {
	switch collection {
	case collHealthChecks:
		return prepareHealthCheck
	case collHTTPHealthChecks, collHTTPSHealthChecks:
		return prepareLegacyHealthCheck
	case collSSLCertificates:
		return m.prepareSSLCertificate
	case collSSLPolicies:
		return prepareSSLPolicy
	case collSecurityPolicies:
		return prepareSecurityPolicy
	case collNEGs:
		return prepareNetworkEndpointGroup
	case collTargetTCPProxies, collTargetSSLProxies:
		return prepareBackendProxy
	case collTargetInstances:
		return prepareTargetInstance
	case collTargetPools:
		return prepareTargetPool
	}

	return nil
}

func (m *Mock) prepareInsert(res *driver.GCPResource) error {
	if err := checkName(res.Name); err != nil {
		return err
	}

	for k := range res.Body {
		if strings.HasPrefix(k, reservedPrefix) {
			delete(res.Body, k)
		}
	}

	delete(res.Body, fieldFingerprint)

	return m.prepareUpdate(res)
}

func (m *Mock) prepareUpdate(res *driver.GCPResource) error {
	if res.Body == nil {
		res.Body = map[string]any{}
	}

	if prepare := m.collectionPreparer(res.Collection); prepare != nil {
		if err := prepare(res); err != nil {
			return err
		}
	}

	switch res.Collection {
	case collURLMaps, collTargetHTTPProxies, collTargetHTTPSProxies, collTargetGRPCProxies,
		collSecurityPolicies, collSSLPolicies:
		res.Body[fieldFingerprint] = contentFingerprint(res)
	}

	return nil
}

// contentFingerprint hashes the body, so it changes with the content and stays
// the same across reads and snapshot restores.
func contentFingerprint(res *driver.GCPResource) string {
	body := make(map[string]any, len(res.Body))

	for k, v := range res.Body {
		if k != fieldFingerprint {
			body[k] = v
		}
	}

	raw, err := json.Marshal(body)
	if err != nil {
		raw = []byte(res.Name)
	}

	h := fnv.New64a()
	_, _ = h.Write([]byte(res.Collection + "/" + res.Scope + "/" + res.Name))
	_, _ = h.Write(raw)

	var b [8]byte

	binary.BigEndian.PutUint64(b[:], h.Sum64())

	return base64.StdEncoding.EncodeToString(b[:])
}

// SameFingerprint compares two base64 fingerprints. gcloud sends one back in the
// URL-safe alphabet even when it received the standard one.
func SameFingerprint(a, b string) bool {
	std := strings.NewReplacer("-", "+", "_", "/")
	return std.Replace(a) == std.Replace(b)
}

// cloneValue deep-copies one decoded JSON value.
func cloneValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return cloneBody(t)
	case []any:
		out := make([]any, len(t))
		for i := range t {
			out[i] = cloneValue(t[i])
		}

		return out
	case []string:
		return slices.Clone(t)
	}

	return v
}
