package elbv2

import (
	"context"
	_ "embed" // ssl_policies.json is embedded.
	"encoding/json"
	"fmt"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// sslPoliciesJSON is the predefined security-policy catalog transcribed from
// the "Security policies for your Application Load Balancer" and "Security
// policies for your Network Load Balancer" pages:
// https://docs.aws.amazon.com/elasticloadbalancing/latest/application/describe-ssl-policies.html
// https://docs.aws.amazon.com/elasticloadbalancing/latest/network/describe-ssl-policies.html
// Protocols come from each page's "Protocols by policy" table and ciphers, in
// listed order, from its "Ciphers by policy" table.
//
//go:embed ssl_policies.json
var sslPoliciesJSON []byte

// defaultSSLPolicy is the policy an HTTPS or TLS listener gets when created
// through the API, CLI or CloudFormation without an SslPolicy (the docs name
// ELBSecurityPolicy-TLS13-1-2-Res-PQ-2025-09 only as the console default).
const defaultSSLPolicy = "ELBSecurityPolicy-2016-08"

type sslPolicyEntry struct {
	Name      string   `json:"name"`
	Protocols []string `json:"protocols"`
	Ciphers   []string `json:"ciphers"`
	LBTypes   []string `json:"loadBalancerTypes"`
}

// loadSSLPolicies parses the embedded catalog. A parse failure is a build
// defect, so it panics.
func loadSSLPolicies() []driver.SSLPolicy {
	var entries []sslPolicyEntry
	if err := json.Unmarshal(sslPoliciesJSON, &entries); err != nil {
		panic(fmt.Sprintf("elbv2: ssl_policies.json: %v", err))
	}

	out := make([]driver.SSLPolicy, 0, len(entries))

	for i := range entries {
		e := &entries[i]
		ciphers := make([]driver.SSLCipher, len(e.Ciphers))

		for j, c := range e.Ciphers {
			ciphers[j] = driver.SSLCipher{Name: c, Priority: j + 1}
		}

		out = append(out, driver.SSLPolicy{
			Name: e.Name, Protocols: e.Protocols, Ciphers: ciphers, SupportedLoadBalancers: e.LBTypes,
		})
	}

	return out
}

func sslPolicyNotFound(msg string) error {
	return cerrors.NewReason(cerrors.NotFound, driver.ELBReasonSSLPolicyNotFound, msg)
}

// DescribeSSLPolicies returns the predefined policies, optionally narrowed by
// name and load balancer type. An unknown name is SSLPolicyNotFound.
func (m *Mock) DescribeSSLPolicies(_ context.Context, names []string, lbType string) ([]driver.SSLPolicy, error) {
	for _, n := range names {
		if _, ok := m.sslPolicy(n); !ok {
			return nil, sslPolicyNotFound("The specified SSL policy does not exist.")
		}
	}

	out := make([]driver.SSLPolicy, 0, len(m.sslPolicies))

	for i := range m.sslPolicies {
		p := m.sslPolicies[i]
		if len(names) > 0 && !slices.Contains(names, p.Name) {
			continue
		}

		if lbType != "" && !slices.Contains(p.SupportedLoadBalancers, lbType) {
			continue
		}

		out = append(out, p)
	}

	return out, nil
}

func (m *Mock) sslPolicy(name string) (driver.SSLPolicy, bool) {
	for i := range m.sslPolicies {
		if m.sslPolicies[i].Name == name {
			return m.sslPolicies[i], true
		}
	}

	return driver.SSLPolicy{}, false
}

// resolveSSLPolicy validates a requested policy against the catalog and the
// load balancer type, and applies the API default to HTTPS and TLS listeners
// that name none. HTTP, TCP and UDP listeners carry no policy.
func (m *Mock) resolveSSLPolicy(lbType, protocol, requested string) (string, error) {
	if requested != "" {
		p, ok := m.sslPolicy(requested)
		if !ok || !slices.Contains(p.SupportedLoadBalancers, typeName(lbType)) {
			return "", sslPolicyNotFound("The specified SSL policy does not exist.")
		}

		return requested, nil
	}

	if protocol == protocolHTTPS || protocol == protocolTLS {
		return defaultSSLPolicy, nil
	}

	return "", nil
}
