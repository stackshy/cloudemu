// Package route53resolver provides an in-memory mock of the AWS Route 53
// Resolver control plane. It satisfies services/route53resolver/driver so the
// real aws-sdk-go-v2/service/route53resolver client works against it via the
// AWS server (AWS JSON 1.1, X-Amz-Target "Route53Resolver.<Op>").
package route53resolver

import (
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/objstore"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/route53resolver/driver"
)

// Compile-time check that Mock implements the driver contract.
var _ driver.Route53Resolver = (*Mock)(nil)

const (
	statusCreating    = "CREATING"
	statusOperational = "OPERATIONAL"
	statusDeleting    = "DELETING"
	ipStatusAttached  = "ATTACHED"

	directionInbound = "INBOUND"
)

// domainSet is the stored domain names of one firewall domain list, and
// tagList the stored tags of one resource: named so their stores hand each
// writer a clone.
type (
	domainSet []string
	tagList   []driver.Tag
)

// Mock is an in-memory mock of AWS Route 53 Resolver.
type Mock struct {
	endpoints    *memstore.Store[*driver.ResolverEndpoint]             // keyed by endpoint ID
	rules        *memstore.Store[*driver.ResolverRule]                 // keyed by rule ID
	ruleAssocs   *memstore.Store[*driver.ResolverRuleAssociation]      // keyed by association ID
	rulePolicies *memstore.Store[string]                               // keyed by resource ARN
	qlcs         *memstore.Store[*driver.QueryLogConfig]               // keyed by config ID
	qlcAssocs    *memstore.Store[*driver.QueryLogConfigAssociation]    // keyed by association ID
	qlcPolicies  *memstore.Store[string]                               // keyed by resource ARN
	rslvrConfigs *memstore.Store[*driver.ResolverConfig]               // keyed by VPC/resource ID
	dnssecCfgs   *memstore.Store[*driver.ResolverDnssecConfig]         // keyed by VPC/resource ID
	fwDomLists   *memstore.Store[*driver.FirewallDomainList]           // keyed by domain-list ID
	fwDomains    *memstore.Store[domainSet]                            // keyed by domain-list ID
	fwRuleGroups *memstore.Store[*driver.FirewallRuleGroup]            // keyed by rule-group ID
	fwRules      *memstore.Store[*driver.FirewallRule]                 // keyed by group|domainList|qtype
	fwAssocs     *memstore.Store[*driver.FirewallRuleGroupAssociation] // keyed by association ID
	fwConfigs    *memstore.Store[*driver.FirewallConfig]               // keyed by VPC/resource ID
	fwPolicies   *memstore.Store[string]                               // keyed by rule-group ARN
	outposts     *memstore.Store[*driver.OutpostResolver]              // keyed by outpost-resolver ID
	tags         *memstore.Store[tagList]                              // keyed by resource ARN
	idem         *memstore.Store[string]                               // "kind|creatorRequestID" -> resource ID
	opts         *config.Options
	objects      objstore.Reader // S3 reader for ImportFirewallDomains; nil until SetObjectStore
	fwDomSettle  *settle.Set     // IMPORTING overlay per domain-list ID
	mu           sync.Mutex      // serializes read-modify-write on stored records

	writes *memstore.Counter // of the whole state, for Generation
}

// New returns a Route 53 Resolver mock.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:       writes,
		endpoints:    memstore.New[*driver.ResolverEndpoint](counted),
		rules:        memstore.New[*driver.ResolverRule](counted),
		ruleAssocs:   memstore.New[*driver.ResolverRuleAssociation](counted),
		rulePolicies: memstore.New[string](counted),
		qlcs:         memstore.New[*driver.QueryLogConfig](counted),
		qlcAssocs:    memstore.New[*driver.QueryLogConfigAssociation](counted),
		qlcPolicies:  memstore.New[string](counted),
		rslvrConfigs: memstore.New[*driver.ResolverConfig](counted),
		dnssecCfgs:   memstore.New[*driver.ResolverDnssecConfig](counted),
		fwDomLists:   memstore.New[*driver.FirewallDomainList](counted),
		fwDomains:    memstore.New[domainSet](counted),
		fwRuleGroups: memstore.New[*driver.FirewallRuleGroup](counted),
		fwRules:      memstore.New[*driver.FirewallRule](counted),
		fwAssocs:     memstore.New[*driver.FirewallRuleGroupAssociation](counted),
		fwConfigs:    memstore.New[*driver.FirewallConfig](counted),
		fwPolicies:   memstore.New[string](counted),
		outposts:     memstore.New[*driver.OutpostResolver](counted),
		tags:         memstore.New[tagList](counted),
		idem:         memstore.New[string](counted),
		fwDomSettle:  settle.NewSet(),
		opts:         opts,
	}
}

// idempotentID returns the resource ID a prior create recorded for this
// (kind, creatorRequestID), if any. An empty token never matches. Caller holds
// m.mu.
func (m *Mock) idempotentID(kind, token string) (string, bool) {
	if token == "" {
		return "", false
	}

	return m.idem.Get(kind + "|" + token)
}

// rememberIdempotent records the resource ID minted for a (kind,
// creatorRequestID) so a replayed create returns the same resource. Caller
// holds m.mu.
func (m *Mock) rememberIdempotent(kind, token, id string) {
	if token != "" {
		m.idem.Set(kind+"|"+token, id)
	}
}

// storeHasARN reports whether any value in a store carries the given ARN.
func storeHasARN[T any](all map[string]*T, arn string, getARN func(*T) string) bool {
	for _, v := range all {
		if getARN(v) == arn {
			return true
		}
	}

	return false
}

// arnExists reports whether arn names a live, taggable resource in the service.
// Caller holds m.mu.
func (m *Mock) arnExists(arn string) bool {
	return storeHasARN(m.endpoints.All(), arn, func(e *driver.ResolverEndpoint) string { return e.ARN }) ||
		storeHasARN(m.rules.All(), arn, func(r *driver.ResolverRule) string { return r.ARN }) ||
		storeHasARN(m.qlcs.All(), arn, func(c *driver.QueryLogConfig) string { return c.ARN }) ||
		storeHasARN(m.fwDomLists.All(), arn, func(d *driver.FirewallDomainList) string { return d.ARN }) ||
		storeHasARN(m.fwRuleGroups.All(), arn, func(g *driver.FirewallRuleGroup) string { return g.ARN }) ||
		storeHasARN(m.fwAssocs.All(), arn, func(a *driver.FirewallRuleGroupAssociation) string { return a.ARN }) ||
		storeHasARN(m.outposts.All(), arn, func(o *driver.OutpostResolver) string { return o.ARN })
}

// now returns the current time (via the injectable clock) in RFC 3339.
func (m *Mock) now() string {
	return m.opts.Clock.Now().UTC().Format(time.RFC3339)
}

// arn builds a route53resolver ARN for the given resource path.
func (m *Mock) arn(resource string) string {
	return idgen.AWSARN("route53resolver", m.opts.Region, m.opts.AccountID, resource)
}

// copyTags returns a defensive copy of a tag slice.
func copyTags(t []driver.Tag) []driver.Tag {
	return append([]driver.Tag(nil), t...)
}

// SetObjectStore links the mock to S3 so ImportFirewallDomains can read the
// domain file. Without it an import ends COMPLETE_IMPORT_FAILED.
func (m *Mock) SetObjectStore(s objstore.Reader) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.objects = s
}

func cloneAssoc(x *driver.ResolverRuleAssociation) driver.ResolverRuleAssociation { return *x.Clone() }

func cloneEndpoint(x *driver.ResolverEndpoint) driver.ResolverEndpoint { return *x.Clone() }

func cloneRule(x *driver.ResolverRule) driver.ResolverRule { return *x.Clone() }
