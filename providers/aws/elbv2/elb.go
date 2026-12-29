// Package elbv2 provides an in-memory mock implementation of AWS Elastic Load Balancing.
package elbv2

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/objstore"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// Compile-time checks that Mock implements driver.LoadBalancer and the optional
// modifier extensions the ELBv2 wire handler dispatches to.
var (
	_ driver.LoadBalancer              = (*Mock)(nil)
	_ driver.TargetGroupModifier       = (*Mock)(nil)
	_ driver.RuleModifier              = (*Mock)(nil)
	_ driver.LBNetworkModifier         = (*Mock)(nil)
	_ driver.ListenerGetter            = (*Mock)(nil)
	_ driver.RuleGetter                = (*Mock)(nil)
	_ driver.TargetGroupAttributeStore = (*Mock)(nil)
	_ driver.ListenerAttributeStore    = (*Mock)(nil)
	_ driver.ListenerCertificateStore  = (*Mock)(nil)
	_ driver.SSLPolicyDescriber        = (*Mock)(nil)
	_ driver.AccountLimitsDescriber    = (*Mock)(nil)
	_ driver.NameFilter                = (*Mock)(nil)
	_ driver.ELBTagger                 = (*Mock)(nil)
)

// defaultIdleTimeoutSec is the default idle timeout for load balancers in seconds.
const defaultIdleTimeoutSec = 60

// Load balancer provisioning states. A new load balancer starts in
// provisioning and settles to active after a short window.
const (
	lbStateProvisioning = "provisioning"
	lbStateActive       = "active"
)

// Target health states the mock manages automatically. "initial" is the state
// a target holds between registration and its first successful health check;
// "healthy" is what it settles to; "draining" is what a deregistered target
// holds until its deregistration delay elapses and it is removed. "unhealthy"
// and any other value are caller-set via SetTargetHealth and never assigned by
// the automatic register/deregister lifecycle.
const (
	targetStateInitial  = "initial"
	targetStateHealthy  = "healthy"
	targetStateDraining = "draining"
)

// targetKey is the identity of a registered target within a target group.
// AWS lets the same instance ID or IP be registered multiple times with
// different port overrides (RegisterTargets docs, "Register targets by
// instance ID using port overrides": the same instance ID is registered
// twice with Port=80 and Port=766, and both remain distinct targets), so
// the health store must key on (ID, Port), not ID alone.
type targetKey struct {
	id   string
	port int
}

func keyFor(t driver.Target) targetKey {
	return targetKey{id: t.ID, port: t.Port}
}

// settleKey builds the composite key a target's settle windows are stored
// under: a target's identity is only unique within its target group, so the
// key must combine both.
func settleKey(targetGroupARN string, k targetKey) string {
	return targetGroupARN + "|" + k.id + "|" + strconv.Itoa(k.port)
}

// Mock is an in-memory mock implementation of the AWS ELB service.
type Mock struct {
	lbs       *memstore.Store[driver.LBInfo]
	lbSettle  *memstore.Store[settle.Window] // lbARN -> provisioning->active window
	tgs       *memstore.Store[driver.TargetGroupInfo]
	listeners *memstore.Store[driver.ListenerInfo]
	rules     *memstore.Store[driver.RuleInfo]
	opts      *config.Options

	healthMu sync.RWMutex
	health   map[string]map[targetKey]*driver.TargetHealth // tgARN -> (id,port) -> health

	// healthSettle overlays each target's initial->healthy transition and
	// drainSettle overlays draining->removed, both keyed by settleKey. Neither
	// is snapshotted (see snapshot.go): a restored target reports its stored
	// (final) state immediately, matching the lbSettle convention above.
	healthSettle *settle.Set
	drainSettle  *settle.Set

	// healthArmed marks (by settleKey) every target whose healthSettle window
	// has been started. Real ELBv2 only begins health checking once a target
	// group is referenced by a listener, so the window must not start at
	// RegisterTargets time. A target sitting on an unattached target group for
	// an arbitrary time must not burn its health-check clock. Instead
	// observeTargetHealth arms it lazily, the first time it observes the group
	// as referenced, and this set makes that a one-time transition: once armed,
	// later calls only read the window, never restart it. Guarded by healthMu.
	healthArmed map[string]struct{}

	attrsMu sync.RWMutex
	attrs   map[string]driver.LBAttributes // lbARN -> attributes

	tgAttrsMu sync.RWMutex
	tgAttrs   map[string]map[string]string // tgARN -> attribute overrides

	listenerAttrsMu sync.RWMutex
	listenerAttrs   map[string]map[string]string // listenerARN -> attribute overrides

	listenerCertsMu sync.RWMutex
	listenerCerts   map[string][]string // listenerARN -> additional certificate ARNs

	// subnetResolver derives a load balancer's VpcId from its subnets. Real
	// ELBv2 infers VpcId rather than taking it as input; without the resolver
	// wired in the field is simply left empty.
	subnetResolver SubnetResolver

	// sampler publishes the AWS/ApplicationELB and AWS/NetworkELB metrics.
	sampler metricsSampler

	// instanceResolver and functionResolver check instance and lambda targets.
	instanceResolver InstanceResolver
	functionResolver FunctionResolver

	sslPolicies []driver.SSLPolicy

	// tsMu guards trust stores and capacity reservations, and is held across a
	// listener's mutual-authentication check and store so a trust store cannot be
	// deleted in between. Lock order: tsMu, then the memstore locks.
	tsMu        sync.Mutex
	trustStores map[string]*trustStoreRec // trust store ARN -> record
	capacity    map[string]*capacityRec   // load balancer ARN -> reservation
	trustSettle *settle.Set               // trust store CREATING->ACTIVE windows
	capSettle   *settle.Set               // capacity reservation pending->provisioned windows
	objects     objstore.Reader           // S3 reader for CA bundles and CRLs; nil until SetObjectStore
}

// New creates a new ELB mock with the given configuration options.
func New(opts *config.Options) *Mock {
	return &Mock{
		lbs:           memstore.New[driver.LBInfo](),
		lbSettle:      memstore.New[settle.Window](),
		tgs:           memstore.New[driver.TargetGroupInfo](),
		listeners:     memstore.New[driver.ListenerInfo](),
		rules:         memstore.New[driver.RuleInfo](),
		opts:          opts,
		health:        make(map[string]map[targetKey]*driver.TargetHealth),
		healthSettle:  settle.NewSet(),
		drainSettle:   settle.NewSet(),
		healthArmed:   make(map[string]struct{}),
		attrs:         make(map[string]driver.LBAttributes),
		tgAttrs:       make(map[string]map[string]string),
		listenerAttrs: make(map[string]map[string]string),
		listenerCerts: make(map[string][]string),
		sampler:       metricsSampler{lastSample: make(map[string]time.Time)},
		sslPolicies:   loadSSLPolicies(),
		trustStores:   make(map[string]*trustStoreRec),
		capacity:      make(map[string]*capacityRec),
		trustSettle:   settle.NewSet(),
		capSettle:     settle.NewSet(),
	}
}

// arnIDLen is the length of the hex id that ends a load balancer or target group ARN.
const arnIDLen = 16

// arnID returns the 16-hex-digit id that ends a load balancer or target group ARN.
func arnID() string {
	return strings.ReplaceAll(idgen.UUID(), "-", "")[:arnIDLen]
}

// CreateLoadBalancer creates a new load balancer.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateLoadBalancer(ctx context.Context, cfg driver.LBConfig) (*driver.LBInfo, error) {
	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "load balancer name is required")
	}

	cfg.Type = cmp.Or(cfg.Type, "application")
	cfg.Scheme = cmp.Or(cfg.Scheme, "internet-facing")

	// Real ELBv2 rejects a second load balancer with the same name in the
	// account/region with DuplicateLoadBalancerName.
	for _, existing := range m.lbs.All() {
		if existing.Name == cfg.Name {
			return nil, errors.Newf(errors.AlreadyExists,
				"load balancer %q already exists", cfg.Name)
		}
	}

	id := idgen.GenerateID("lb-")
	// Real ARNs carry the type and a 16-hex id: loadbalancer/app/<name>/<id>.
	// CloudWatch dimensions and Terraform's arn_suffix come from that suffix.
	arn := idgen.AWSARN("elasticloadbalancing", m.opts.Region, m.opts.AccountID,
		"loadbalancer/"+lbTypeSegment(cfg.Type)+"/"+cfg.Name+"/"+arnID())
	dnsName := lbDNSName(&cfg, m.opts.Region)

	subnets := make([]string, len(cfg.Subnets))
	copy(subnets, cfg.Subnets)

	sgs := make([]string, len(cfg.SecurityGroups))
	copy(sgs, cfg.SecurityGroups)

	tags := make(map[string]string, len(cfg.Tags))
	for k, v := range cfg.Tags {
		tags[k] = v
	}

	ipType := cfg.IPAddressType
	if ipType == "" {
		ipType = ipTypeIPv4
	}

	if err := validateIPAddressType(cfg.Type, ipType); err != nil {
		return nil, err
	}

	now := m.opts.Clock.Now().UTC()

	lb := driver.LBInfo{
		ID:                    id,
		ARN:                   arn,
		Name:                  cfg.Name,
		Type:                  cfg.Type,
		Scheme:                cfg.Scheme,
		State:                 lbStateActive,
		DNSName:               dnsName,
		Subnets:               subnets,
		SecurityGroups:        sgs,
		IPAddressType:         ipType,
		CanonicalHostedZoneID: canonicalHostedZoneID(m.opts.Region),
		VPCID:                 m.resolveVPCID(ctx, cfg.Subnets),
		SubnetAZs:             m.resolveAZs(ctx, cfg.Subnets),
		CreatedTime:           now,
		Tags:                  tags,
	}

	m.lbs.Set(arn, lb)

	// Real ELBv2 returns a new load balancer in "provisioning" and settles it to
	// "active" a short time later. The window overlays the observed State at read
	// time; the stored final State stays "active".
	window := settle.Pending(lbStateProvisioning, now, m.opts.SettleDuration(settle.DefaultLBSettle))
	m.lbSettle.Set(arn, window)

	m.emitLBCreated(ctx, &lb, now)

	result := lb
	result.State = window.Observe(now, result.State)

	return &result, nil
}

// elbHostedZones maps a region to the canonical hosted-zone id an application
// load balancer exposes for Route 53 alias records. Values match the real AWS
// ELB service; regions outside the table fall back to us-east-1's id so an
// alias record can still be constructed.
//
//nolint:gochecknoglobals // static lookup table of AWS-published constants.
var elbHostedZones = map[string]string{
	"us-east-1":      "Z35SXDOTRQ7X7K",
	"us-east-2":      "Z3AADJGX6KTTL2",
	"us-west-1":      "Z368ELLRRE2KJ0",
	"us-west-2":      "Z1H1FL5HABSF5",
	"eu-west-1":      "Z32O12XQLNTSW2",
	"eu-central-1":   "Z215JYRZR1TBD5",
	"ap-south-1":     "ZP97RAFLXTNZK",
	"ap-southeast-1": "Z1LMS91P8CMLE5",
	"ap-southeast-2": "Z1GM3OXH4ZPM65",
	"ap-northeast-1": "Z14GRHDCWA56QT",
}

// canonicalHostedZoneID returns the ELB canonical hosted-zone id for region.
func canonicalHostedZoneID(region string) string {
	if z, ok := elbHostedZones[region]; ok {
		return z
	}

	return elbHostedZones["us-east-1"]
}

// DeleteLoadBalancer deletes a load balancer by ARN.
//
// ELBv2 DeleteLoadBalancer is idempotent: per the API reference, "if the load
// balancer does not exist or has already been deleted, the call succeeds." So a
// second delete (or a delete of an ARN that never existed) returns no error,
// which keeps idempotent teardown flows (terraform destroy retries) working.
//
// A load balancer with deletion_protection.enabled=true cannot be deleted: real
// ELBv2 rejects the call with OperationNotPermitted. This is the exact scenario
// deletion protection exists to prevent, so honoring it stops an errant delete
// (or a terraform destroy) from wiping a load balancer the user protected.
func (m *Mock) DeleteLoadBalancer(ctx context.Context, arn string) error {
	// Only an existing load balancer can be protected; a missing ARN stays
	// idempotent (no error), matching the API reference.
	if _, ok := m.lbs.Get(arn); ok {
		m.attrsMu.RLock()
		protected := m.attrs[arn].DeletionProtection
		m.attrsMu.RUnlock()

		if protected {
			return errors.Newf(errors.FailedPrecondition,
				"load balancer %q cannot be deleted because deletion protection is enabled", arn)
		}
	}

	deleted, existed := m.lbs.Get(arn)
	deletedTGs := m.lbTargetGroups(arn)

	m.lbs.Delete(arn)
	m.lbSettle.Delete(arn)
	m.deleteCapacity(arn)

	if existed {
		defer m.emitLBDeleted(ctx, &deleted, deletedTGs, m.opts.Clock.Now())
	}

	// Delete listeners for this load balancer and, with them, the rules under
	// those listeners. Leaving the rules behind would leak them for the life of
	// the process (their parent listener is gone, so nothing ever reaches them).
	// Range over keys and index the map for field access so the large
	// ListenerInfo value is never copied per iteration.
	listeners := m.listeners.All()
	for key := range listeners {
		if listeners[key].LBARN != arn {
			continue
		}

		listenerARN := listeners[key].ARN
		for rkey, r := range m.rules.All() {
			if r.ListenerARN == listenerARN {
				m.rules.Delete(rkey)
			}
		}

		m.listeners.Delete(key)

		m.listenerAttrsMu.Lock()
		delete(m.listenerAttrs, listenerARN)
		m.listenerAttrsMu.Unlock()

		m.dropListenerCerts(listenerARN)
	}

	// Drop the stored load-balancer attributes so a recreated ARN does not
	// inherit a prior deletion-protection flag.
	m.attrsMu.Lock()
	delete(m.attrs, arn)
	m.attrsMu.Unlock()

	return nil
}

// DescribeLoadBalancers returns load balancers matching the given ARNs.
// If arns is empty, all load balancers are returned.
//
// Naming an ARN that does not exist is LoadBalancerNotFound, not an empty
// list. Callers waiting for a delete to settle poll this until it errors, so
// answering "no error, nothing found" leaves them polling to their timeout
// over a load balancer that is already gone.
func (m *Mock) DescribeLoadBalancers(_ context.Context, arns []string) ([]driver.LBInfo, error) {
	for _, arn := range arns {
		if !m.lbs.Has(arn) {
			return nil, errors.Newf(errors.NotFound,
				"load balancer %q not found", arn)
		}
	}

	out := describeResources(m.lbs, arns)

	now := m.opts.Clock.Now()

	for i := range out {
		if w, ok := m.lbSettle.Get(out[i].ARN); ok {
			out[i].State = w.Observe(now, out[i].State)
		}
	}

	return out, nil
}

// CreateTargetGroup creates a new target group.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateTargetGroup(_ context.Context, cfg driver.TargetGroupConfig) (*driver.TargetGroupInfo, error) {
	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "target group name is required")
	}

	if err := validateTargetGroupProtocol(cfg.Protocol, cfg.TargetType); err != nil {
		return nil, err
	}

	// Real ELBv2 rejects a second target group with the same name in the
	// account/region with DuplicateTargetGroupName.
	for _, existing := range m.tgs.All() {
		if existing.Name == cfg.Name {
			return nil, errors.Newf(errors.AlreadyExists,
				"target group %q already exists", cfg.Name)
		}
	}

	id := idgen.GenerateID("tg-")
	arn := idgen.AWSARN("elasticloadbalancing", m.opts.Region, m.opts.AccountID, "targetgroup/"+cfg.Name+"/"+arnID())

	tags := make(map[string]string, len(cfg.Tags))
	for k, v := range cfg.Tags {
		tags[k] = v
	}

	targetType := cfg.TargetType
	if targetType == "" {
		targetType = "instance"
	}

	hc := defaultHealthCheck(cfg, targetType)

	tg := driver.TargetGroupInfo{
		ID:          id,
		ARN:         arn,
		Name:        cfg.Name,
		Protocol:    cfg.Protocol,
		Port:        cfg.Port,
		VPCID:       cfg.VPCID,
		TargetType:  targetType,
		HealthPath:  hc.Path,
		HealthCheck: hc,
		Tags:        tags,
	}

	m.tgs.Set(arn, tg)

	// Initialize health map for this target group.
	m.healthMu.Lock()
	m.health[arn] = make(map[targetKey]*driver.TargetHealth)
	m.healthMu.Unlock()

	result := tg

	return &result, nil
}

// Health-check defaults ELBv2 applies when a create request leaves a field
// unset.
const (
	defaultHCIntervalSec   = 30
	defaultHCHealthyCount  = 5
	defaultHCUnhealthyCoun = 2
	defaultHCMatcher       = "200"
	defaultHCPort          = "traffic-port"
	defaultHCPath          = "/"
	protocolHTTP           = "HTTP"

	// Health-check timeout defaults ELBv2 applies per target-group protocol and
	// target type (CreateTargetGroup API reference, HealthCheckTimeoutSeconds).
	// HTTP is 6, HTTPS/TCP/TLS (and the other TCP-family protocols, whose health
	// check runs over TCP) is 10, GENEVE is 5, and a lambda target group is 30.
	timeoutHTTPSec   = 6
	timeoutTCPSec    = 10
	timeoutGENEVESec = 5
	timeoutLambdaSec = 30

	// Health-check defaults specific to a lambda target group (CreateTargetGroup
	// API reference): the interval defaults to 35 (not 30), and both threshold
	// counts default to 5. A lambda target group carries no health-check protocol,
	// port, or path (health checks are disabled by default), so those are left
	// unset rather than defaulted the way an instance/ip group's are.
	intervalLambdaSec = 35
	thresholdLambda   = 5
	targetTypeLambda  = "lambda"
)

// isHTTPProtocol reports whether p is an HTTP-family protocol (which carries a
// path and an HTTP matcher on its health check).
func isHTTPProtocol(p string) bool {
	return p == protocolHTTP || p == protocolHTTPS
}

// defaultHealthCheckProtocol reports the HealthCheckProtocol ELBv2 defaults to
// for a target group of the given protocol. Per the CreateTargetGroup API
// reference, this is NOT the target group's own protocol mirrored back: an
// Application Load Balancer target group (HTTP or HTTPS) always defaults to
// HTTP, and a Network or Gateway Load Balancer target group (TCP, TLS, UDP,
// TCP_UDP, GENEVE, QUIC, TCP_QUIC) always defaults to TCP. The GENEVE, TLS,
// UDP, TCP_UDP, QUIC, and TCP_QUIC protocols are not supported as a
// health check protocol.
func defaultHealthCheckProtocol(tgProtocol string) string {
	if isHTTPProtocol(tgProtocol) {
		return protocolHTTP
	}

	return "TCP"
}

// defaultHealthCheckTimeout reports the HealthCheckTimeoutSeconds ELBv2 defaults
// to for a target group of the given protocol and target type. Per the
// CreateTargetGroup API reference: a lambda target group defaults to 30; among
// the rest, an HTTP target group defaults to 6, a GENEVE (Gateway Load Balancer)
// target group to 5, and every other protocol (HTTPS, TCP, TLS, UDP, TCP_UDP,
// QUIC, TCP_QUIC, whose health check runs over TCP) to 10. The prior flat 5
// under-reported the timeout real AWS returns for every non-GENEVE protocol.
func defaultHealthCheckTimeout(tgProtocol, targetType string) int {
	if targetType == targetTypeLambda {
		return timeoutLambdaSec
	}

	switch tgProtocol {
	case protocolHTTP:
		return timeoutHTTPSec
	case "GENEVE":
		return timeoutGENEVESec
	default:
		return timeoutTCPSec
	}
}

// defaultHealthCheck fills a target group's health-check settings, applying the
// ELBv2 protocol-derived defaults for any field the caller left unset.
//
//nolint:gocritic // hugeParam: called once per create, copy cost is irrelevant.
func defaultHealthCheck(cfg driver.TargetGroupConfig, targetType string) driver.HealthCheck {
	if targetType == targetTypeLambda {
		return defaultLambdaHealthCheck(cfg.HealthCheck)
	}

	hc := cfg.HealthCheck

	if hc.Protocol == "" {
		hc.Protocol = defaultHealthCheckProtocol(cfg.Protocol)
	}

	if hc.Port == "" {
		hc.Port = defaultHCPort
	}

	applyHTTPHealthCheckDefaults(&hc, cfg.HealthPath)
	applyHealthCheckNumericDefaults(&hc, defaultHealthCheckTimeout(cfg.Protocol, targetType))

	return hc
}

// applyHTTPHealthCheckDefaults fills the path and matcher an HTTP/HTTPS health
// check defaults to (ping path "/", success code "200"); a non-HTTP health
// check carries neither, so it is left untouched.
func applyHTTPHealthCheckDefaults(hc *driver.HealthCheck, configuredPath string) {
	if !isHTTPProtocol(hc.Protocol) {
		return
	}

	if hc.Path == "" {
		hc.Path = configuredPath
		if hc.Path == "" {
			hc.Path = defaultHCPath
		}
	}

	if hc.Matcher == "" {
		hc.Matcher = defaultHCMatcher
	}
}

// applyHealthCheckNumericDefaults fills the interval, timeout, and threshold
// counts a health check defaults to when the caller left them unset. timeout is
// passed in because its default depends on the target group's protocol and
// target type (see defaultHealthCheckTimeout).
func applyHealthCheckNumericDefaults(hc *driver.HealthCheck, timeout int) {
	if hc.IntervalSeconds == 0 {
		hc.IntervalSeconds = defaultHCIntervalSec
	}

	if hc.TimeoutSeconds == 0 {
		hc.TimeoutSeconds = timeout
	}

	if hc.HealthyThreshold == 0 {
		hc.HealthyThreshold = defaultHCHealthyCount
	}

	if hc.UnhealthyThreshold == 0 {
		hc.UnhealthyThreshold = defaultHCUnhealthyCoun
	}
}

// defaultLambdaHealthCheck fills the health-check defaults for a lambda target
// group. Unlike an instance/ip group, a lambda group defaults with health checks
// disabled and so carries no protocol, port, or path. Real ELBv2 returns none,
// and returning a protocol makes Terraform reject the group with "health_check
// .protocol cannot be specified when target_type is lambda". Only the numeric
// defaults (interval 35, timeout 30, both thresholds 5) are applied; an
// explicitly supplied field is preserved.
//
//nolint:gocritic // hugeParam: called once per create, copy cost is irrelevant.
func defaultLambdaHealthCheck(hc driver.HealthCheck) driver.HealthCheck {
	if hc.IntervalSeconds == 0 {
		hc.IntervalSeconds = intervalLambdaSec
	}

	if hc.TimeoutSeconds == 0 {
		hc.TimeoutSeconds = timeoutLambdaSec
	}

	if hc.HealthyThreshold == 0 {
		hc.HealthyThreshold = thresholdLambda
	}

	if hc.UnhealthyThreshold == 0 {
		hc.UnhealthyThreshold = thresholdLambda
	}

	return hc
}

// DeleteTargetGroup deletes a target group by ARN.
//
// Per the API reference, a target group can be deleted only if it is not
// referenced by any actions. A target group that is still the forward target of
// a listener default action or a rule action fails with ResourceInUse.
// DeleteTargetGroup is otherwise idempotent: its only documented error is
// ResourceInUse, so deleting a missing/already-deleted target group succeeds,
// mirroring DeleteLoadBalancer and keeping teardown-retry flows working.
func (m *Mock) DeleteTargetGroup(_ context.Context, arn string) error {
	if !m.tgs.Has(arn) {
		return nil
	}

	if err := m.checkTargetGroupNotInUse(arn); err != nil {
		return err
	}

	m.tgs.Delete(arn)

	// Clean up health data and any in-flight settle windows for its targets, so
	// a target group name that gets recreated does not inherit a stale window.
	m.healthMu.Lock()
	for k := range m.health[arn] {
		sk := settleKey(arn, k)
		m.healthSettle.Clear(sk)
		m.drainSettle.Clear(sk)
		delete(m.healthArmed, sk)
	}

	delete(m.health, arn)
	m.healthMu.Unlock()

	// Clean up any stored attribute overrides.
	m.tgAttrsMu.Lock()
	delete(m.tgAttrs, arn)
	m.tgAttrsMu.Unlock()

	return nil
}

// checkTargetGroupNotInUse reports ResourceInUse (via FailedPrecondition) when a
// target group is still referenced by a listener default action or a rule
// action, so a delete cannot silently orphan a forward target.
func (m *Mock) checkTargetGroupNotInUse(arn string) error {
	// Range over keys and index the map so the large ListenerInfo value is not
	// copied per iteration.
	listeners := m.listeners.All()
	for key := range listeners {
		if actionsReferenceTG(listeners[key].DefaultActions, arn) {
			return errors.Newf(errors.FailedPrecondition,
				"target group %q is currently in use by a listener", arn)
		}
	}

	for _, r := range m.rules.All() {
		if actionsReferenceTG(r.Actions, arn) {
			return errors.Newf(errors.FailedPrecondition,
				"target group %q is currently in use by a rule", arn)
		}
	}

	return nil
}

// actionsReferenceTG reports whether any action forwards to the given target
// group, checking both the scalar TargetGroupARN and every weighted group in a
// ForwardConfig so a secondary weighted group is not treated as unreferenced.
func actionsReferenceTG(actions []driver.RuleAction, arn string) bool {
	for i := range actions {
		for _, ref := range actionTargetGroups(&actions[i]) {
			if ref == arn {
				return true
			}
		}
	}

	return false
}

// targetGroupReferenced reports whether any listener default action or rule
// action across all listeners/rules forwards to the given target group.
func (m *Mock) targetGroupReferenced(arn string) bool {
	listeners := m.listeners.All()
	for key := range listeners {
		if actionsReferenceTG(listeners[key].DefaultActions, arn) {
			return true
		}
	}

	for _, r := range m.rules.All() {
		if actionsReferenceTG(r.Actions, arn) {
			return true
		}
	}

	return false
}

// DescribeTargetGroups returns target groups matching the given ARNs.
// If arns is empty, all target groups are returned.
//
// Naming an ARN that does not exist is TargetGroupNotFound, for the same
// reason DescribeLoadBalancers above answers LoadBalancerNotFound: a caller
// waiting on a delete polls until it errors, and an empty list with no error
// leaves it polling to its timeout over something already gone.
func (m *Mock) DescribeTargetGroups(_ context.Context, arns []string) ([]driver.TargetGroupInfo, error) {
	for _, arn := range arns {
		if !m.tgs.Has(arn) {
			return nil, errors.Newf(errors.NotFound,
				"target group %q not found", arn)
		}
	}

	return describeResources(m.tgs, arns), nil
}

// DescribeLoadBalancersByName returns the load balancers arns or names select.
func (m *Mock) DescribeLoadBalancersByName(ctx context.Context, arns, names []string) ([]driver.LBInfo, error) {
	found, err := byName(m.lbs, "load balancer", arns, names, func(lb *driver.LBInfo) (name, arn string) { return lb.Name, lb.ARN })
	if err != nil {
		return nil, err
	}

	return m.DescribeLoadBalancers(ctx, found)
}

// DescribeTargetGroupsByName returns the target groups arns or names select.
func (m *Mock) DescribeTargetGroupsByName(ctx context.Context, arns, names []string) ([]driver.TargetGroupInfo, error) {
	found, err := byName(m.tgs, "target group", arns, names, func(tg *driver.TargetGroupInfo) (name, arn string) { return tg.Name, tg.ARN })
	if err != nil {
		return nil, err
	}

	return m.DescribeTargetGroups(ctx, found)
}

// byName adds the ARNs of the resources called names to arns. Names that find
// nothing are not found, because no ARN at all means every resource.
func byName[T any](store *memstore.Store[T], kind string, arns, names []string, id func(*T) (name, arn string)) ([]string, error) {
	out := slices.Clone(arns)
	all := store.All()

	for _, want := range names {
		for key := range all {
			item := all[key]
			if name, arn := id(&item); name == want {
				out = append(out, arn)
			}
		}
	}

	if len(out) == 0 && len(names) > 0 {
		return nil, errors.Newf(errors.NotFound, "%s %q not found", kind, names[0])
	}

	return out, nil
}

// describeResources is a generic helper for Describe* methods that list or filter by keys.
func describeResources[T any](store *memstore.Store[T], keys []string) []T {
	if len(keys) == 0 {
		all := store.All()
		results := make([]T, 0, len(all))

		for _, item := range all {
			results = append(results, item)
		}

		return results
	}

	results := make([]T, 0, len(keys))

	for _, key := range keys {
		item, ok := store.Get(key)
		if !ok {
			continue
		}

		results = append(results, item)
	}

	return results
}

// filterToSlice returns a slice of values from the store that match the predicate.
func filterToSlice[T any](store *memstore.Store[T], pred func(string, T) bool) []T {
	filtered := store.Filter(pred)

	results := make([]T, 0, len(filtered))
	for _, item := range filtered {
		results = append(results, item)
	}

	return results
}

// CreateListener creates a new listener on a load balancer.
//
//nolint:gocritic // hugeParam: interface method signature is fixed.
func (m *Mock) CreateListener(ctx context.Context, cfg driver.ListenerConfig) (*driver.ListenerInfo, error) {
	lb, ok := m.lbs.Get(cfg.LBARN)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "load balancer %q not found", cfg.LBARN)
	}

	if err := validateNewListener(lb.Type, cfg.Protocol, len(cfg.Certificates)); err != nil {
		return nil, err
	}

	// Any forward default action must reference a target group that exists;
	// real ELBv2 rejects a bogus TargetGroupArn with TargetGroupNotFound.
	if err := m.validateForwardActions(cfg.DefaultActions); err != nil {
		return nil, err
	}

	// A listener ARN embeds the load balancer's resource path plus a unique
	// listener id, never the full load balancer ARN (which would nest a second
	// "arn:" inside the value and break ARN parsers).
	arn := idgen.AWSARN("elasticloadbalancing", m.opts.Region, m.opts.AccountID,
		fmt.Sprintf("listener/%s/%s/%s/%s", lbTypeSegment(lb.Type), lb.Name, lbARNID(lb.ARN), arnID()))

	sslPolicy, err := m.resolveSSLPolicy(lb.Type, cfg.Protocol, cfg.SslPolicy)
	if err != nil {
		return nil, err
	}

	li := driver.ListenerInfo{
		ARN:            arn,
		LBARN:          cfg.LBARN,
		Protocol:       cfg.Protocol,
		Port:           cfg.Port,
		DefaultActions: cloneActions(cfg.DefaultActions),
		SslPolicy:      sslPolicy,
		Certificates:   cloneCertificates(cfg.Certificates),
		Tags:           copyStringMap(cfg.Tags),
	}

	if err = m.storeNewListener(&lb, &li, cfg.MutualAuth); err != nil {
		return nil, err
	}

	// The listener attaches its target groups to the balancer, which is when
	// their host-count metrics start.
	m.emitLB(ctx, cfg.LBARN)

	result := li
	result.MutualAuth = cloneMutualAuth(li.MutualAuth)

	return &result, nil
}

// storeNewListener stores li when its port is free. The lock keeps two calls
// from taking the same port, and a trust store from being deleted between the
// check that it exists and the listener being stored.
func (m *Mock) storeNewListener(lb *driver.LBInfo, li *driver.ListenerInfo, ma *driver.MutualAuth) error {
	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	if err := m.checkListenerPort(li); err != nil {
		return err
	}

	if ma != nil {
		resolved, err := m.resolveMutualAuth(lb, li.Protocol, li.ARN, ma)
		if err != nil {
			return err
		}

		li.MutualAuth = resolved
	}

	m.listeners.Set(li.ARN, *li)

	return nil
}

// checkListenerPort refuses a port another listener of the load balancer has.
// Callers hold tsMu.
func (m *Mock) checkListenerPort(li *driver.ListenerInfo) error {
	taken := m.listeners.Filter(func(arn string, other driver.ListenerInfo) bool {
		return arn != li.ARN && other.LBARN == li.LBARN && other.Port == li.Port
	})
	if len(taken) > 0 {
		return errors.NewReasonf(errors.AlreadyExists, driver.ELBReasonDuplicateListener,
			"A listener already exists on this port for this load balancer '%s'", li.LBARN)
	}

	return nil
}

// cloneCertificates returns an independent copy of a certificate slice.
func cloneCertificates(certs []driver.Certificate) []driver.Certificate {
	if len(certs) == 0 {
		return nil
	}

	return append([]driver.Certificate(nil), certs...)
}

// actionTargetGroups returns every target-group ARN a forward action references:
// the scalar TargetGroupARN (single-target case) plus each weighted group in a
// multi-target ForwardConfig. It is the single source of truth for both
// validation and in-use protection so a weighted secondary group is never missed.
func actionTargetGroups(a *driver.RuleAction) []string {
	arns := make([]string, 0, len(a.ForwardConfig)+1)
	seen := make(map[string]struct{}, len(a.ForwardConfig)+1)

	add := func(arn string) {
		if arn == "" {
			return
		}

		if _, ok := seen[arn]; ok {
			return
		}

		seen[arn] = struct{}{}

		arns = append(arns, arn)
	}

	add(a.TargetGroupARN)

	for i := range a.ForwardConfig {
		add(a.ForwardConfig[i].TargetGroupARN)
	}

	return arns
}

// validateForwardActions reports TargetGroupNotFound when any forward action
// references a target group that does not exist. Every group in a weighted
// ForwardConfig is checked, not just the primary, so a bogus secondary group is
// rejected the way real ELBv2 rejects it.
func (m *Mock) validateForwardActions(actions []driver.RuleAction) error {
	for i := range actions {
		for _, arn := range actionTargetGroups(&actions[i]) {
			if !m.tgs.Has(arn) {
				return errors.Newf(errors.NotFound, "target group %q not found", arn)
			}
		}
	}

	return nil
}

// cloneActions returns an independent copy of an action slice so stored state
// never aliases the caller's input.
func cloneActions(actions []driver.RuleAction) []driver.RuleAction {
	if len(actions) == 0 {
		return nil
	}

	return append([]driver.RuleAction(nil), actions...)
}

// DeleteListener deletes a listener by ARN and, with it, the rules under that
// listener. Rules are children of the listener in real ELBv2, so deleting the
// listener removes them; leaving them behind would leak them for the life of
// the process (their parent listener is gone, so nothing ever reaches them) and
// DescribeRules on the deleted listener already returns ListenerNotFound. This
// mirrors the LB→listener→rule cascade in DeleteLoadBalancer.
func (m *Mock) DeleteListener(_ context.Context, arn string) error {
	if !m.listeners.Delete(arn) {
		return errors.Newf(errors.NotFound, "listener %q not found", arn)
	}

	// Cascade to the listener's rules. Range over a snapshot and delete each key
	// through the store's own write-locked Delete so the mutation stays atomic
	// per key (no Get-then-separate-Delete race).
	for rkey, r := range m.rules.All() {
		if r.ListenerARN == arn {
			m.rules.Delete(rkey)
		}
	}

	m.listenerAttrsMu.Lock()
	delete(m.listenerAttrs, arn)
	m.listenerAttrsMu.Unlock()

	m.dropListenerCerts(arn)

	return nil
}

// GetListener returns a single listener by ARN.
func (m *Mock) GetListener(_ context.Context, listenerARN string) (*driver.ListenerInfo, error) {
	li, ok := m.listeners.Get(listenerARN)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "listener %q not found", listenerARN)
	}

	result := li
	result.MutualAuth = cloneMutualAuth(li.MutualAuth)

	return &result, nil
}

// DescribeListeners returns all listeners for the specified load balancer.
func (m *Mock) DescribeListeners(_ context.Context, lbARN string) ([]driver.ListenerInfo, error) {
	if _, ok := m.lbs.Get(lbARN); !ok {
		return nil, errors.Newf(errors.NotFound, "load balancer %q not found", lbARN)
	}

	out := filterToSlice(m.listeners, func(_ string, li driver.ListenerInfo) bool {
		return li.LBARN == lbARN
	})

	for i := range out {
		out[i].MutualAuth = cloneMutualAuth(out[i].MutualAuth)
	}

	return out, nil
}

// CreateRule creates a new listener rule.
//
//nolint:gocritic // hugeParam: interface method signature is fixed.
func (m *Mock) CreateRule(_ context.Context, cfg driver.RuleConfig) (*driver.RuleInfo, error) {
	if _, ok := m.listeners.Get(cfg.ListenerARN); !ok {
		return nil, errors.Newf(errors.NotFound, "listener %q not found", cfg.ListenerARN)
	}

	// A forward action must reference existing target groups; real ELBv2 rejects
	// a bogus TargetGroupArn (primary or weighted secondary) with
	// TargetGroupNotFound.
	if err := m.validateForwardActions(cfg.Actions); err != nil {
		return nil, err
	}

	// A listener can't have two rules with the same priority; a reused priority
	// fails with PriorityInUse.
	if cfg.Priority != 0 {
		for _, r := range m.rules.All() {
			if r.ListenerARN == cfg.ListenerARN && r.Priority == cfg.Priority {
				return nil, errors.Newf(errors.FailedPrecondition,
					"priority %d is currently in use", cfg.Priority)
			}
		}
	}

	arn := m.ruleARN(cfg.ListenerARN)

	conditions := make([]driver.RuleCondition, len(cfg.Conditions))
	copy(conditions, cfg.Conditions)

	actions := make([]driver.RuleAction, len(cfg.Actions))
	copy(actions, cfg.Actions)

	rule := driver.RuleInfo{
		ARN:         arn,
		ListenerARN: cfg.ListenerARN,
		Priority:    cfg.Priority,
		Conditions:  conditions,
		Actions:     actions,
		IsDefault:   false,
		Tags:        copyStringMap(cfg.Tags),
	}

	m.rules.Set(arn, rule)

	result := rule

	return &result, nil
}

// ruleARN builds a rule ARN from the listener's resource path so it reads
// arn:aws:elasticloadbalancing:REGION:ACCT:listener-rule/<app|net|gwy>/<lb>/<lb-id>/<listener-id>/<rule-id>,
// using resource type "listener-rule" with a single "arn:" prefix, never nesting
// the full listener ARN inside the value (which breaks ARN parsers).
func (m *Mock) ruleARN(listenerARN string) string {
	ruleID := arnID()
	resource := "listener-rule/" + ruleID

	if idx := strings.Index(listenerARN, ":listener/"); idx != -1 {
		path := listenerARN[idx+len(":listener/"):]
		resource = "listener-rule/" + path + "/" + ruleID
	}

	return idgen.AWSARN("elasticloadbalancing", m.opts.Region, m.opts.AccountID, resource)
}

// DeleteRule deletes a listener rule by ARN.
func (m *Mock) DeleteRule(_ context.Context, ruleARN string) error {
	if !m.rules.Delete(ruleARN) {
		return errors.Newf(errors.NotFound, "rule %q not found", ruleARN)
	}

	return nil
}

// GetRule returns a single listener rule by ARN.
func (m *Mock) GetRule(_ context.Context, ruleARN string) (*driver.RuleInfo, error) {
	r, ok := m.rules.Get(ruleARN)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "rule %q not found", ruleARN)
	}

	result := r

	return &result, nil
}

// DescribeRules returns all rules for the specified listener.
func (m *Mock) DescribeRules(_ context.Context, listenerARN string) ([]driver.RuleInfo, error) {
	if _, ok := m.listeners.Get(listenerARN); !ok {
		return nil, errors.Newf(errors.NotFound, "listener %q not found", listenerARN)
	}

	return filterToSlice(m.rules, func(_ string, r driver.RuleInfo) bool {
		return r.ListenerARN == listenerARN
	}), nil
}

// ModifyListener modifies an existing listener's port, protocol, or default actions.
//
//nolint:gocritic // hugeParam: interface method signature is fixed.
func (m *Mock) ModifyListener(_ context.Context, input driver.ModifyListenerInput) error {
	// Always take tsMu: the listener is read and written back whole, so even a
	// port-only change must not interleave with DeleteTrustStore's in-use scan.
	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	li, ok := m.listeners.Get(input.ListenerARN)
	if !ok {
		return errors.Newf(errors.NotFound, "listener %q not found", input.ListenerARN)
	}

	if err := m.validateForwardActions(input.DefaultActions); err != nil {
		return err
	}

	if input.Port != 0 {
		li.Port = input.Port
	}

	if input.Protocol != "" {
		li.Protocol = input.Protocol
	}

	if len(input.DefaultActions) > 0 {
		li.DefaultActions = cloneActions(input.DefaultActions)
	}

	if input.SslPolicy != "" {
		policy, err := m.resolveSSLPolicy(m.lbType(li.LBARN), li.Protocol, input.SslPolicy)
		if err != nil {
			return err
		}

		li.SslPolicy = policy
	}

	if len(input.Certificates) > 0 {
		li.Certificates = cloneCertificates(input.Certificates)
	}

	// Check the merged listener, so a switch to HTTPS without a certificate fails.
	if err := validateModifiedListener(m.lbType(li.LBARN), &li, len(input.Certificates)); err != nil {
		return err
	}

	if err := m.checkListenerPort(&li); err != nil {
		return err
	}

	if err := m.applyModifiedMutualAuth(&li, input.MutualAuth); err != nil {
		return err
	}

	m.listeners.Set(input.ListenerARN, li)

	return nil
}

// ModifyTargetGroup applies a partial health-check update to an existing target
// group, leaving any field the caller omitted unchanged.
//
//nolint:gocritic // hugeParam: interface method signature is fixed.
func (m *Mock) ModifyTargetGroup(
	_ context.Context, input driver.ModifyTargetGroupInput,
) (*driver.TargetGroupInfo, error) {
	tg, ok := m.tgs.Get(input.TargetGroupARN)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "target group %q not found", input.TargetGroupARN)
	}

	applyHealthCheckUpdate(&tg.HealthCheck, input)
	tg.HealthPath = tg.HealthCheck.Path

	m.tgs.Set(input.TargetGroupARN, tg)

	result := tg

	return &result, nil
}

// applyHealthCheckUpdate overlays the set fields of a ModifyTargetGroup request
// onto an existing health check.
//
//nolint:gocritic // hugeParam: called once per modify, copy cost is irrelevant.
func applyHealthCheckUpdate(hc *driver.HealthCheck, input driver.ModifyTargetGroupInput) {
	if input.HealthCheckProto != "" {
		hc.Protocol = input.HealthCheckProto
	}

	if input.HealthCheckPort != "" {
		hc.Port = input.HealthCheckPort
	}

	if input.HealthCheckPath != "" {
		hc.Path = input.HealthCheckPath
	}

	if input.IntervalSeconds != 0 {
		hc.IntervalSeconds = input.IntervalSeconds
	}

	if input.TimeoutSeconds != 0 {
		hc.TimeoutSeconds = input.TimeoutSeconds
	}

	if input.HealthyThreshold != 0 {
		hc.HealthyThreshold = input.HealthyThreshold
	}

	if input.UnhealthyThreshold != 0 {
		hc.UnhealthyThreshold = input.UnhealthyThreshold
	}

	if input.Matcher != "" {
		hc.Matcher = input.Matcher
	}
}

// ModifyRule replaces the conditions and/or actions of an existing rule.
//
//nolint:gocritic // hugeParam: interface method signature is fixed.
func (m *Mock) ModifyRule(_ context.Context, input driver.ModifyRuleInput) (*driver.RuleInfo, error) {
	rule, ok := m.rules.Get(input.RuleARN)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "rule %q not found", input.RuleARN)
	}

	if len(input.Conditions) > 0 {
		rule.Conditions = append([]driver.RuleCondition(nil), input.Conditions...)
	}

	if len(input.Actions) > 0 {
		rule.Actions = append([]driver.RuleAction(nil), input.Actions...)
	}

	m.rules.Set(input.RuleARN, rule)

	result := rule

	return &result, nil
}

// SetRulePriorities reassigns the priorities of the named rules and returns the
// updated rules.
//
// A listener can't have two rules with the same priority, and the reorder path
// must enforce that just as the create path does: real ELBv2 rejects a target
// priority already held by another rule on the same listener with PriorityInUse.
// Every rule is resolved and validated before any write, so a conflict leaves
// the existing priorities untouched rather than half-applied.
func (m *Mock) SetRulePriorities(
	_ context.Context, pairs []driver.RulePriorityPair,
) ([]driver.RuleInfo, error) {
	moving := make(map[string]driver.RuleInfo, len(pairs))

	for _, p := range pairs {
		rule, ok := m.rules.Get(p.RuleARN)
		if !ok {
			return nil, errors.Newf(errors.NotFound, "rule %q not found", p.RuleARN)
		}

		moving[p.RuleARN] = rule
	}

	if err := m.checkPriorityConflicts(pairs, moving); err != nil {
		return nil, err
	}

	out := make([]driver.RuleInfo, 0, len(pairs))

	for _, p := range pairs {
		rule := moving[p.RuleARN]
		rule.Priority = p.Priority
		m.rules.Set(p.RuleARN, rule)
		out = append(out, rule)
	}

	return out, nil
}

// prioritySlot identifies a priority within one listener.
type prioritySlot struct {
	listener string
	priority int
}

// checkPriorityConflicts reports FailedPrecondition (mapped to PriorityInUse)
// when a requested priority collides with another rule on the same listener,
// either a rule outside the batch or a second rule inside it.
func (m *Mock) checkPriorityConflicts(
	pairs []driver.RulePriorityPair, moving map[string]driver.RuleInfo,
) error {
	claimed := make(map[prioritySlot]struct{}, len(pairs))

	for _, p := range pairs {
		rule := moving[p.RuleARN]
		slot := prioritySlot{listener: rule.ListenerARN, priority: p.Priority}

		if _, dup := claimed[slot]; dup {
			return errors.Newf(errors.FailedPrecondition, "priority %d is currently in use", p.Priority)
		}

		claimed[slot] = struct{}{}

		if m.priorityHeldByOther(slot, moving) {
			return errors.Newf(errors.FailedPrecondition, "priority %d is currently in use", p.Priority)
		}
	}

	return nil
}

// priorityHeldByOther reports whether a rule not in the batch already holds the
// given priority on the same listener. Default rules (priority 0) are ignored.
func (m *Mock) priorityHeldByOther(slot prioritySlot, moving map[string]driver.RuleInfo) bool {
	for _, other := range m.rules.All() {
		if other.IsDefault || other.ListenerARN != slot.listener || other.Priority != slot.priority {
			continue
		}

		if _, isMoving := moving[other.ARN]; isMoving {
			continue
		}

		return true
	}

	return false
}

// SetSecurityGroups replaces the security groups attached to a load balancer.
func (m *Mock) SetSecurityGroups(_ context.Context, lbARN string, securityGroups []string) error {
	lb, ok := m.lbs.Get(lbARN)
	if !ok {
		return errors.Newf(errors.NotFound, "load balancer %q not found", lbARN)
	}

	lb.SecurityGroups = append([]string(nil), securityGroups...)
	m.lbs.Set(lbARN, lb)

	return nil
}

// SetSubnets replaces the subnets a load balancer is attached to and returns
// the resulting subnet list.
func (m *Mock) SetSubnets(ctx context.Context, lbARN string, subnets []string) ([]string, error) {
	lb, ok := m.lbs.Get(lbARN)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "load balancer %q not found", lbARN)
	}

	lb.Subnets = append([]string(nil), subnets...)
	lb.SubnetAZs = m.resolveAZs(ctx, subnets)
	m.lbs.Set(lbARN, lb)

	return lb.Subnets, nil
}

// SetIPAddressType changes the IP address type of a load balancer and returns it.
func (m *Mock) SetIPAddressType(_ context.Context, lbARN, ipAddressType string) (string, error) {
	lb, ok := m.lbs.Get(lbARN)
	if !ok {
		return "", errors.Newf(errors.NotFound, "load balancer %q not found", lbARN)
	}

	if err := validateIPAddressType(lb.Type, ipAddressType); err != nil {
		return "", err
	}

	lb.IPAddressType = ipAddressType
	m.lbs.Set(lbARN, lb)

	return ipAddressType, nil
}

// GetLBAttributes returns the attributes for a load balancer.
func (m *Mock) GetLBAttributes(_ context.Context, lbARN string) (*driver.LBAttributes, error) {
	if _, ok := m.lbs.Get(lbARN); !ok {
		return nil, errors.Newf(errors.NotFound, "load balancer %q not found", lbARN)
	}

	m.attrsMu.RLock()
	defer m.attrsMu.RUnlock()

	attrs, ok := m.attrs[lbARN]
	if !ok {
		attrs = driver.LBAttributes{IdleTimeout: defaultIdleTimeoutSec}
	}

	// Extra is a map, so the struct copy above still aliases the stored one.
	// A caller reading attributes, mutating Extra, and writing them back,
	// which is what a partial attribute update does, would otherwise write
	// into the shared map outside this lock, and two overlapping updates on
	// one load balancer crash the process with a concurrent map write.
	attrs.Extra = copyStringMap(attrs.Extra)

	return &attrs, nil
}

// copyStringMap returns an independent copy, or nil for an empty input so an
// absent map does not become an empty one.
func copyStringMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}

	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}

	return out
}

// PutLBAttributes sets the attributes for a load balancer.
func (m *Mock) PutLBAttributes(_ context.Context, lbARN string, attrs driver.LBAttributes) error {
	if _, ok := m.lbs.Get(lbARN); !ok {
		return errors.Newf(errors.NotFound, "load balancer %q not found", lbARN)
	}

	// Copy on the way in for the same reason as on the way out: the caller
	// keeps its reference to Extra and must not be able to mutate stored state
	// after the write returns.
	attrs.Extra = copyStringMap(attrs.Extra)

	m.attrsMu.Lock()
	m.attrs[lbARN] = attrs
	m.attrsMu.Unlock()

	return nil
}

// UpdateLBAttributes applies a partial update without releasing the lock
// between the read and the write, so concurrent modifications compose instead
// of overwriting one another.
func (m *Mock) UpdateLBAttributes(
	_ context.Context, lbARN string, apply func(*driver.LBAttributes),
) (*driver.LBAttributes, error) {
	if _, ok := m.lbs.Get(lbARN); !ok {
		return nil, errors.Newf(errors.NotFound, "load balancer %q not found", lbARN)
	}

	m.attrsMu.Lock()
	defer m.attrsMu.Unlock()

	attrs, ok := m.attrs[lbARN]
	if !ok {
		attrs = driver.LBAttributes{IdleTimeout: defaultIdleTimeoutSec}
	}

	// Work on a private copy of Extra so the caller's mutations land on the
	// copy this method stores, never on a map another reader still holds.
	attrs.Extra = copyStringMap(attrs.Extra)
	if attrs.Extra == nil {
		attrs.Extra = map[string]string{}
	}

	apply(&attrs)

	m.attrs[lbARN] = attrs

	out := attrs
	out.Extra = copyStringMap(attrs.Extra)

	return &out, nil
}

// defaultTargetGroupAttributes are the attributes real ELBv2 reports for a
// freshly created target group before any ModifyTargetGroupAttributes call.
// Modifications overlay these; a Describe returns the merged set.
//
//nolint:gochecknoglobals // static table of AWS-published default attribute values.
var defaultTargetGroupAttributes = map[string]string{
	"deregistration_delay.timeout_seconds": "300",
	"stickiness.enabled":                   "false",
	"stickiness.type":                      "lb_cookie",
	"load_balancing.algorithm.type":        "round_robin",
	"slow_start.duration_seconds":          "0",
}

// GetTargetGroupAttributes returns the full attribute set for a target group:
// the ELBv2 defaults overlaid with any stored overrides.
func (m *Mock) GetTargetGroupAttributes(_ context.Context, targetGroupARN string) (map[string]string, error) {
	if _, ok := m.tgs.Get(targetGroupARN); !ok {
		return nil, errors.Newf(errors.NotFound, "target group %q not found", targetGroupARN)
	}

	m.tgAttrsMu.RLock()
	defer m.tgAttrsMu.RUnlock()

	return mergedTargetGroupAttributes(m.tgAttrs[targetGroupARN]), nil
}

// ModifyTargetGroupAttributes merges updates into the target group's stored
// overrides and returns the resulting full attribute set.
func (m *Mock) ModifyTargetGroupAttributes(
	_ context.Context, targetGroupARN string, updates map[string]string,
) (map[string]string, error) {
	if _, ok := m.tgs.Get(targetGroupARN); !ok {
		return nil, errors.Newf(errors.NotFound, "target group %q not found", targetGroupARN)
	}

	m.tgAttrsMu.Lock()
	defer m.tgAttrsMu.Unlock()

	overrides := m.tgAttrs[targetGroupARN]
	if overrides == nil {
		overrides = make(map[string]string, len(updates))
	}

	for k, v := range updates {
		overrides[k] = v
	}

	m.tgAttrs[targetGroupARN] = overrides

	return mergedTargetGroupAttributes(overrides), nil
}

// mergedTargetGroupAttributes returns a fresh map of the defaults overlaid with
// overrides, so the caller never aliases stored state.
func mergedTargetGroupAttributes(overrides map[string]string) map[string]string {
	out := make(map[string]string, len(defaultTargetGroupAttributes)+len(overrides))
	for k, v := range defaultTargetGroupAttributes {
		out[k] = v
	}

	for k, v := range overrides {
		out[k] = v
	}

	return out
}

// defaultListenerAttributes returns the attribute defaults ELBv2 reports for a
// freshly created listener before any ModifyListenerAttributes call. Per the
// ListenerAttribute API reference, tcp.idle_timeout.seconds (default 350) only
// applies to Network and Gateway Load Balancer listeners; an Application Load
// Balancer listener has no attribute with a documented default, so it starts
// with an empty set.
func defaultListenerAttributes(lbType string) map[string]string {
	if lbType == "network" || lbType == "gateway" {
		return map[string]string{"tcp.idle_timeout.seconds": "350"}
	}

	return map[string]string{}
}

// GetListenerAttributes returns the full attribute set for a listener: the
// ELBv2 defaults (derived from its load balancer's type) overlaid with any
// stored overrides.
func (m *Mock) GetListenerAttributes(_ context.Context, listenerARN string) (map[string]string, error) {
	li, ok := m.listeners.Get(listenerARN)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "listener %q not found", listenerARN)
	}

	m.listenerAttrsMu.RLock()
	defer m.listenerAttrsMu.RUnlock()

	return mergedListenerAttributes(m.lbType(li.LBARN), m.listenerAttrs[listenerARN]), nil
}

// ModifyListenerAttributes merges updates into the listener's stored overrides
// and returns the resulting full attribute set.
func (m *Mock) ModifyListenerAttributes(
	_ context.Context, listenerARN string, updates map[string]string,
) (map[string]string, error) {
	li, ok := m.listeners.Get(listenerARN)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "listener %q not found", listenerARN)
	}

	m.listenerAttrsMu.Lock()
	defer m.listenerAttrsMu.Unlock()

	overrides := m.listenerAttrs[listenerARN]
	if overrides == nil {
		overrides = make(map[string]string, len(updates))
	}

	for k, v := range updates {
		overrides[k] = v
	}

	m.listenerAttrs[listenerARN] = overrides

	return mergedListenerAttributes(m.lbType(li.LBARN), overrides), nil
}

// lbType returns the Type ("application", "network", "gateway") of the load
// balancer at arn, or "" if it cannot be resolved.
func (m *Mock) lbType(lbARN string) string {
	lb, ok := m.lbs.Get(lbARN)
	if !ok {
		return ""
	}

	return lb.Type
}

// mergedListenerAttributes returns a fresh map of the type-derived defaults
// overlaid with overrides, so the caller never aliases stored state.
func mergedListenerAttributes(lbType string, overrides map[string]string) map[string]string {
	defaults := defaultListenerAttributes(lbType)

	out := make(map[string]string, len(defaults)+len(overrides))
	for k, v := range defaults {
		out[k] = v
	}

	for k, v := range overrides {
		out[k] = v
	}

	return out
}

// RegisterTargets registers targets with a target group.
//
// A freshly registered target starts "initial". It does NOT start its
// initial->healthy settle window here: real ELBv2 only begins health checking
// once the target group is referenced by a listener, so a target sitting on
// an unattached target group for an arbitrary time must not burn its
// health-check clock. observeTargetHealth arms the window lazily, the first
// time DescribeTargetHealth observes the group as referenced. Re-registering a
// target that is currently draining (a rolling deploy scaling an instance
// back in before its drain window elapsed) cancels the drain and restarts
// registration, including the arm bit, matching real ELBv2: RegisterTargets
// on an in-service target resets its health tracking.
func (m *Mock) registerTargets(targetGroupARN string, targets []driver.Target) error {
	if _, ok := m.tgs.Get(targetGroupARN); !ok {
		return errors.Newf(errors.NotFound, "target group %q not found", targetGroupARN)
	}

	m.healthMu.Lock()
	defer m.healthMu.Unlock()

	tgHealth, ok := m.health[targetGroupARN]
	if !ok {
		tgHealth = make(map[targetKey]*driver.TargetHealth)
		m.health[targetGroupARN] = tgHealth
	}

	for _, t := range targets {
		key := keyFor(t)
		sk := settleKey(targetGroupARN, key)

		tgHealth[key] = &driver.TargetHealth{
			Target: driver.Target{
				ID:   t.ID,
				Port: t.Port,
			},
			State:       targetStateInitial,
			Reason:      "Elb.RegistrationInProgress",
			Description: "Target registration is in progress",
		}

		m.drainSettle.Clear(sk)
		m.healthSettle.Clear(sk)
		delete(m.healthArmed, sk)
	}

	return nil
}

// DeregisterTargets removes targets from a target group.
//
// A deregistered target does not vanish immediately: real ELBv2 holds it
// "draining" (Target.DeregistrationInProgress) for its deregistration delay so
// in-flight connections finish, then removes it. beginDraining starts that
// window; when async settling is off the window elapses instantly, so the
// target disappears from this call's Describe onward, the historical
// synchronous behavior.
func (m *Mock) deregisterTargets(targetGroupARN string, targets []driver.Target) error {
	if _, ok := m.tgs.Get(targetGroupARN); !ok {
		return errors.Newf(errors.NotFound, "target group %q not found", targetGroupARN)
	}

	m.healthMu.Lock()
	defer m.healthMu.Unlock()

	tgHealth, ok := m.health[targetGroupARN]
	if !ok {
		return nil
	}

	now := m.opts.Clock.Now()

	for _, t := range targets {
		key := keyFor(t)
		if _, ok := tgHealth[key]; ok {
			m.beginDraining(tgHealth, targetGroupARN, key, now)
			continue
		}

		// No exact (ID, Port) match. Per the DeregisterTargets docs, a port
		// is only required when the target was registered with a port
		// override; a caller that omits Port (t.Port == 0, the common case:
		// RegisterTargets docs Example 1 registers and deregisters by ID
		// alone) still identifies a target unambiguously as long as that ID
		// is registered under exactly one port. Deregistering an unknown
		// target is a no-op ("If the specified target does not exist, the
		// action returns successfully").
		if t.Port == 0 {
			if match, ok := solePortMatch(tgHealth, t.ID); ok {
				m.beginDraining(tgHealth, targetGroupARN, match, now)
			}
		}
	}

	return nil
}

// solePortMatch reports the single entry registered under id, when exactly one
// exists. Two or more entries for the same id (different port overrides) are
// left untouched. Disambiguating them requires the caller to specify the
// port, matching real ELBv2 semantics.
func solePortMatch(tgHealth map[targetKey]*driver.TargetHealth, id string) (targetKey, bool) {
	var match targetKey

	count := 0

	for k := range tgHealth {
		if k.id != id {
			continue
		}

		match = k
		count++

		if count > 1 {
			return targetKey{}, false
		}
	}

	return match, count == 1
}

// beginDraining transitions a registered target to "draining" and starts its
// deregistration-delay settle window. When that window is inactive (async
// settling off), the target is removed immediately instead. The caller must
// hold healthMu.
func (m *Mock) beginDraining(
	tgHealth map[targetKey]*driver.TargetHealth, targetGroupARN string, key targetKey, now time.Time,
) {
	sk := settleKey(targetGroupARN, key)
	m.healthSettle.Clear(sk)
	delete(m.healthArmed, sk)

	drainDur := m.opts.SettleDuration(settle.DefaultTargetDrainSettle)
	if drainDur <= 0 {
		delete(tgHealth, key)
		m.drainSettle.Clear(sk)

		return
	}

	th := tgHealth[key]
	th.State = targetStateDraining
	th.Reason = "Target.DeregistrationInProgress"
	th.Description = "Target deregistration is in progress"

	m.drainSettle.Begin(sk, targetStateDraining, now, drainDur)
}

// DescribeTargetHealth returns the health status of all targets in a target
// group. The stored State field is a marker: "initial" and "draining" mean the
// target is under the mock's automatic register/deregister lifecycle and its
// reported state is computed from the relevant settle window; any other value
// (e.g. set via SetTargetHealth) passes through unchanged. A target whose
// deregistration-delay window has elapsed is removed here, lazily, on the next
// read.
func (m *Mock) DescribeTargetHealth(_ context.Context, targetGroupARN string) ([]driver.TargetHealth, error) {
	if _, ok := m.tgs.Get(targetGroupARN); !ok {
		return nil, errors.Newf(errors.NotFound, "target group %q not found", targetGroupARN)
	}

	m.healthMu.Lock()
	defer m.healthMu.Unlock()

	tgHealth, ok := m.health[targetGroupARN]
	if !ok {
		return []driver.TargetHealth{}, nil
	}

	// A target group not forwarded to by any listener (default action or rule)
	// on a load balancer reports every registering target as "unused" /
	// Target.NotInUse and does not advance. Real ELBv2 only begins health
	// checks once a listener routes to the group. An explicitly set state
	// (e.g. ECS SetTargetHealth) is left untouched; only the automatic
	// initial->healthy progression is gated.
	referenced := m.targetGroupReferenced(targetGroupARN)
	now := m.opts.Clock.Now()

	results := make([]driver.TargetHealth, 0, len(tgHealth))

	for k, th := range tgHealth {
		observed, keep := m.observeTargetHealth(targetGroupARN, k, th, referenced, now)
		if !keep {
			delete(tgHealth, k)
			continue
		}

		results = append(results, observed)
	}

	return results, nil
}

// observeTargetHealth computes the health entry to report for one target
// without mutating the stored record, and reports keep=false once a fully
// elapsed drain window means the target has been removed from service.
func (m *Mock) observeTargetHealth(
	targetGroupARN string, k targetKey, th *driver.TargetHealth, referenced bool, now time.Time,
) (driver.TargetHealth, bool) {
	sk := settleKey(targetGroupARN, k)

	switch th.State {
	case targetStateDraining:
		if m.drainSettle.State(sk, now, "") == "" {
			m.drainSettle.Clear(sk)
			return driver.TargetHealth{}, false
		}

		return *th, true

	case targetStateInitial:
		if !referenced {
			unused := *th
			unused.State = "unused"
			unused.Reason = "Target.NotInUse"
			unused.Description = "Target group is not configured to receive traffic from the load balancer"

			return unused, true
		}

		// Arm the settle window the first time the group is observed as
		// referenced, never before, and never again once armed. This is what
		// keeps a target on a not-yet-attached target group from burning its
		// health-check clock while it waits.
		if _, armed := m.healthArmed[sk]; !armed {
			m.healthSettle.Begin(sk, targetStateInitial, now, m.opts.SettleDuration(settle.DefaultTargetHealthSettle))
			m.healthArmed[sk] = struct{}{}
		}

		observed := *th
		observed.State = m.healthSettle.State(sk, now, targetStateHealthy)

		if observed.State == targetStateHealthy {
			observed.Reason = ""
			observed.Description = ""
		}

		return observed, true

	default:
		return *th, true
	}
}

// SetTargetHealth sets the health state of a specific target in a target
// group, taking it out of the automatic register/deregister lifecycle: its
// state no longer advances via the initial->healthy or draining->removed
// settle windows until the target is re-registered or deregistered again.
func (m *Mock) setTargetHealth(targetGroupARN, targetID, state string) error {
	if _, ok := m.tgs.Get(targetGroupARN); !ok {
		return errors.Newf(errors.NotFound, "target group %q not found", targetGroupARN)
	}

	m.healthMu.Lock()
	defer m.healthMu.Unlock()

	tgHealth, ok := m.health[targetGroupARN]
	if !ok {
		return errors.Newf(errors.NotFound, "no targets registered in target group %q", targetGroupARN)
	}

	// targetID alone is ambiguous when the same ID is registered under
	// multiple ports (see targetKey); set every port registered for it,
	// matching the common case of a single port per ID.
	found := false

	for k, th := range tgHealth {
		if k.id != targetID {
			continue
		}

		th.State = state
		th.Reason = ""
		found = true

		sk := settleKey(targetGroupARN, k)
		m.healthSettle.Clear(sk)
		m.drainSettle.Clear(sk)
		delete(m.healthArmed, sk)
	}

	if !found {
		return errors.Newf(errors.NotFound, "target %q not found in target group %q", targetID, targetGroupARN)
	}

	return nil
}

// lbARNID returns the 16-hex id that ends a load balancer ARN
// (loadbalancer/app/<name>/<id>), or "" for a malformed ARN.
func lbARNID(lbARN string) string {
	i := strings.LastIndex(lbARN, "/")
	if i < 0 {
		return ""
	}

	return lbARN[i+1:]
}

// dnsSuffixDigits is the length of the numeric suffix of an ALB DNS name.
const dnsSuffixDigits = 10

// lbDNSName builds the DNS name a real load balancer gets: an ALB is
// [internal-]<name>-<10 digits>.<region>.elb.amazonaws.com, an NLB is
// <name>-<16 hex>.elb.<region>.amazonaws.com whatever its scheme.
func lbDNSName(cfg *driver.LBConfig, region string) string {
	if cfg.Type == lbTypeNetwork {
		return fmt.Sprintf("%s-%s.elb.%s.amazonaws.com", cfg.Name, arnID(), region)
	}

	prefix := ""
	if cfg.Scheme == "internal" && cfg.Type != lbTypeGateway {
		prefix = "internal-"
	}

	hexID := arnID()
	digits := make([]byte, dnsSuffixDigits)

	for i := range digits {
		v, _ := strconv.ParseUint(hexID[i:i+1], 16, 8)
		digits[i] = byte('0' + v%10)
	}

	return fmt.Sprintf("%s%s-%s.%s.elb.amazonaws.com", prefix, cfg.Name, digits, region)
}
