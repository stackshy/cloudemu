package loadbalancer

// Health check rules (compute.healthChecks and the legacy httpHealthChecks and
// httpsHealthChecks).

import (
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

const (
	portHTTP  = 80
	portHTTPS = 443

	defaultCheckInterval = 5
	defaultCheckTimeout  = 5
	defaultThreshold     = 2

	protoGRPCTLS = "GRPC_WITH_TLS"
)

// healthCheckKind is the protocol block and default port of a health check type.
type healthCheckKind struct {
	block string
	port  int
}

func healthCheckKinds() map[string]healthCheckKind {
	return map[string]healthCheckKind{
		protoHTTP:    {"httpHealthCheck", portHTTP},
		protoHTTPS:   {"httpsHealthCheck", portHTTPS},
		protoHTTP2:   {"http2HealthCheck", portHTTPS},
		protoTCP:     {"tcpHealthCheck", portHTTP},
		protoSSL:     {"sslHealthCheck", portHTTPS},
		protoGRPC:    {"grpcHealthCheck", 0},
		protoGRPCTLS: {"grpcTlsHealthCheck", 0},
	}
}

func prepareHealthCheck(res *driver.GCPResource) error {
	typ := str(res.Body, fieldType)
	if typ == "" {
		return requiredField(fieldType)
	}

	kind, ok := healthCheckKinds()[typ]
	if !ok {
		return invalidField(fieldType, typ)
	}

	for name, other := range healthCheckKinds() {
		if name != typ && res.Body[other.block] != nil {
			return invalidField(other.block, "set on a health check of type "+typ)
		}
	}

	if err := setCheckTimings(res.Body); err != nil {
		return err
	}

	fillCheckBlock(res.Body, typ, kind)

	return nil
}

// fillCheckBlock fills the defaults of the block matching the check type.
func fillCheckBlock(body map[string]any, typ string, kind healthCheckKind) {
	block, _ := body[kind.block].(map[string]any)
	if block == nil {
		block = map[string]any{}
	}

	spec := str(block, "portSpecification")
	if kind.port != 0 && !slices.Contains([]string{"USE_NAMED_PORT", "USE_SERVING_PORT"}, spec) {
		setDefault(block, "port", kind.port)
	}

	if typ == protoHTTP || typ == protoHTTPS || typ == protoHTTP2 {
		setDefault(block, "requestPath", "/")
	}

	if typ != protoGRPC && typ != protoGRPCTLS {
		setDefault(block, "proxyHeader", proxyHeaderNone)
	}

	body[kind.block] = block
}

func prepareLegacyHealthCheck(res *driver.GCPResource) error {
	if err := setCheckTimings(res.Body); err != nil {
		return err
	}

	setDefault(res.Body, "requestPath", "/")

	if path := str(res.Body, "requestPath"); strings.Contains(path, "?") {
		return invalidField("requestPath", path)
	}

	port := portHTTP
	if res.Collection == collHTTPSHealthChecks {
		port = portHTTPS
	}

	setDefault(res.Body, "port", port)

	return nil
}

// setCheckTimings fills the timing defaults. The timeout may not exceed the
// check interval.
func setCheckTimings(body map[string]any) error {
	setDefault(body, "checkIntervalSec", defaultCheckInterval)
	setDefault(body, "timeoutSec", defaultCheckTimeout)
	setDefault(body, "healthyThreshold", defaultThreshold)
	setDefault(body, "unhealthyThreshold", defaultThreshold)

	interval, _ := intOf(body["checkIntervalSec"])
	if timeout, _ := intOf(body["timeoutSec"]); timeout > interval {
		return invalidField("timeoutSec", timeout)
	}

	return nil
}
