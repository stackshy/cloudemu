// Package eventbridge provides an in-memory mock implementation of AWS EventBridge.
package eventbridge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"sync/atomic"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/eventmatch"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/outbound"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// serviceName is the service part of the ARNs, and what owns the secrets of the
// connections.
const serviceName = "events"

const (
	defaultBusName   = "default"
	maxEventHistory  = 1000
	defaultRuleState = "ENABLED"
	activeBusState   = "ACTIVE"

	ruleStateEnabled               = "ENABLED"
	ruleStateDisabled              = "DISABLED"
	ruleStateEnabledWithCloudTrail = "ENABLED_WITH_ALL_CLOUDTRAIL_MANAGEMENT_EVENTS"
)

// The driver interfaces Mock implements.
var (
	_ driver.EventBus               = (*Mock)(nil)
	_ driver.Archives               = (*Mock)(nil)
	_ driver.Connections            = (*Mock)(nil)
	_ driver.GlobalEndpoints        = (*Mock)(nil)
	_ driver.PartnerEventSources    = (*Mock)(nil)
	_ driver.EventEntryPublisher    = (*Mock)(nil)
	_ driver.EndpointEventPublisher = (*Mock)(nil)
	_ driver.BusPermissions         = (*Mock)(nil)
	_ driver.EventBridgeTagger      = (*Mock)(nil)
)

type ruleData struct {
	rule    driver.Rule
	targets *memstore.Store[driver.Target] //clonegen:share
}

type busData struct {
	info  driver.EventBusInfo
	rules *memstore.Store[*ruleData] //clonegen:share
	// events is append-only: a writer appends past the length every published
	// copy sees, so clones share the array.
	events []driver.Event //clonegen:share
	// policyStmts holds the event bus's resource-policy statements in insertion
	// order, keyed for removal by each statement's "Sid".
	//clonegen:tree
	policyStmts []map[string]any
}

// SQSDeliverer delivers an event to an SQS queue identified by its ARN.
type SQSDeliverer interface {
	DeliverExternal(ctx context.Context, queueARN, body string) error
}

// LambdaInvoker asynchronously invokes a Lambda function target by ARN with the
// event envelope. The Lambda mock satisfies this, enabling EventBridge -> Lambda
// (ASYNC) delivery.
//
// FunctionExists is consulted separately from InvokeExternal because
// InvokeExternal treats an unknown function as a no-op success for its other
// callers (S3 notifications, DynamoDB Streams, SQS event-source mappings), so
// it cannot itself distinguish "target deleted" (a real EventBridge dispatch
// failure, eligible for the target's DLQ) from "handler ran fine".
type LambdaInvoker interface {
	InvokeExternal(ctx context.Context, functionARN string, payload []byte) error
	FunctionExists(ctx context.Context, functionARN string) bool
}

// SNSPublisher publishes the event envelope to an SNS topic target by ARN. The
// SNS mock satisfies this, enabling EventBridge -> SNS delivery.
type SNSPublisher interface {
	PublishExternal(ctx context.Context, topicARN, message string) error
}

// StepFunctionsStarter starts a Step Functions state-machine execution for a
// state-machine target by ARN, passing the event envelope as the execution
// input. The Step Functions mock satisfies this, enabling EventBridge -> Step
// Functions (ASYNC) delivery.
type StepFunctionsStarter interface {
	StartExternal(ctx context.Context, stateMachineARN, input string) error
}

// Mock is an in-memory mock implementation of AWS EventBridge.
type Mock struct {
	buses      *memstore.Store[*busData]
	opts       *config.Options
	monitoring mondriver.Monitoring
	sqs        SQSDeliverer
	lambda     LambdaInvoker
	sns        SNSPublisher
	sfn        StepFunctionsStarter
	tagsByARN  tagStore

	archives *memstore.Store[*archiveData]

	connections     *memstore.Store[connectionData]
	apiDestinations *memstore.Store[driver.APIDestination]
	endpoints       *memstore.Store[driver.Endpoint]
	partnerSources  *memstore.Store[partnerSource]
	// endpointSettle holds each global endpoint's CREATING/UPDATING window.
	endpointSettle *settle.Set
	// secrets holds each connection's credentials; nil leaves SecretArn a bare
	// identifier.
	secrets ConnectionSecretStore

	// httpClient calls API destination targets; tokens caches each OAuth
	// connection's access token and limiter enforces each destination's
	// invocation rate. None of them is held locked during a call.
	httpClient outbound.Client
	tokens     tokenCache
	limiter    rateLimiter
	// deliveries runs API destination calls in the background, at most
	// maxAPIDestinationDeliveries at once; Close and Restore stop them.
	deliveries *lifecycle.Pool
	replays    *memstore.Store[driver.Replay]
	// activeReplays counts replays currently delivering, bounded by
	// maxActiveReplays.
	activeReplays atomic.Int32
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

// SetSQSDeliverer wires the SQS backend so PutEvents delivers to SQS targets.
func (m *Mock) SetSQSDeliverer(d SQSDeliverer) {
	m.sqs = d
}

// SetLambdaInvoker wires the Lambda backend so PutEvents invokes Lambda targets.
func (m *Mock) SetLambdaInvoker(i LambdaInvoker) {
	m.lambda = i
}

// SetSNSPublisher wires the SNS backend so PutEvents publishes to SNS targets.
func (m *Mock) SetSNSPublisher(p SNSPublisher) {
	m.sns = p
}

// SetStepFunctionsStarter wires the Step Functions backend so PutEvents starts
// state-machine targets.
func (m *Mock) SetStepFunctionsStarter(s StepFunctionsStarter) {
	m.sfn = s
}

// emitMetric pushes one AWS/Events metric. ctx carries the event hop depth, so
// an alarm on this metric that publishes an event back here stays bounded.
func (m *Mock) emitMetric(ctx context.Context, metricName string, value float64, dims map[string]string) {
	if m.monitoring == nil {
		return
	}

	_ = m.monitoring.PutMetricData(ctx, []mondriver.MetricDatum{{
		Namespace: "AWS/Events", MetricName: metricName, Value: value, Unit: "Count",
		Dimensions: dims, Timestamp: m.opts.Clock.Now(),
	}})
}

// New creates a new EventBridge mock with the given configuration options.
func New(opts *config.Options) *Mock {
	m := &Mock{
		buses:    memstore.New[*busData](),
		opts:     opts,
		archives: memstore.New[*archiveData](),
		replays:  memstore.New[driver.Replay](),

		connections:     memstore.New[connectionData](),
		apiDestinations: memstore.New[driver.APIDestination](),
		endpoints:       memstore.New[driver.Endpoint](),
		partnerSources:  memstore.New[partnerSource](),
		endpointSettle:  settle.NewSet(),
		httpClient:      outbound.New(apiDestinationTimeout, outbound.WithoutRedirects()),
		deliveries:      lifecycle.NewPool(opts, "eventbridge api destination", maxAPIDestinationDeliveries, lifecycle.DefaultQueue),
	}

	// Create the default event bus automatically.
	busARN := idgen.AWSARN(serviceName, opts.Region, opts.AccountID, "event-bus/"+defaultBusName)
	defaultBus := &busData{
		info: driver.EventBusInfo{
			Name:      defaultBusName,
			ARN:       busARN,
			State:     activeBusState,
			CreatedAt: opts.Clock.Now().UTC().Format(time.RFC3339),
			Tags:      map[string]string{},
		},
		rules:  memstore.New[*ruleData](),
		events: []driver.Event{},
	}
	m.buses.Set(defaultBusName, defaultBus)

	return m
}

// CreateEventBus creates a new EventBridge event bus. With EventSourceName set
// it creates the partner event bus matched to that partner event source, which
// becomes ACTIVE.
func (m *Mock) CreateEventBus(_ context.Context, cfg driver.EventBusConfig) (*driver.EventBusInfo, error) {
	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "event bus name is required")
	}

	if cfg.EventSourceName != "" {
		if err := m.checkPartnerBus(&cfg); err != nil {
			return nil, err
		}
	}

	busARN := idgen.AWSARN(serviceName, m.opts.Region, m.opts.AccountID, "event-bus/"+cfg.Name)

	tags := make(map[string]string, len(cfg.Tags))
	for k, v := range cfg.Tags {
		tags[k] = v
	}

	info := driver.EventBusInfo{
		Name:        cfg.Name,
		Scope:       cfg.Scope,
		ARN:         busARN,
		State:       activeBusState,
		CreatedAt:   m.opts.Clock.Now().UTC().Format(time.RFC3339),
		Tags:        tags,
		Description: cfg.Description,
	}

	bd := &busData{
		info:   info,
		rules:  memstore.New[*ruleData](),
		events: []driver.Event{},
	}

	if !m.buses.SetIfAbsent(cfg.Name, bd) {
		return nil, errors.Newf(errors.AlreadyExists, "event bus %q already exists", cfg.Name)
	}

	if cfg.EventSourceName != "" {
		// The source may have been deleted since checkPartnerBus looked.
		if err := m.transitionOwnSource(cfg.EventSourceName, activate(cfg.EventSourceName)); err != nil {
			m.buses.Delete(cfg.Name)

			return nil, err
		}
	}

	// Seed the ARN-keyed tag store so create-time tags are visible to
	// ListTagsForResource, matching real EventBridge.
	if len(tags) > 0 {
		m.tagsByARN.tag(busARN, tags)
	}

	result := info

	return &result, nil
}

// DeleteEventBus deletes an EventBridge event bus. Deleting a partner event bus
// moves its event source back to PENDING.
func (m *Mock) DeleteEventBus(_ context.Context, name string) error {
	if name == defaultBusName {
		return errors.New(errors.InvalidArgument, "cannot delete the default event bus")
	}

	if !m.buses.Delete(name) {
		return errors.Newf(errors.NotFound, "event bus %q not found", name)
	}

	m.releasePartnerSource(name)

	return nil
}

// GetEventBus retrieves information about an EventBridge event bus.
func (m *Mock) GetEventBus(_ context.Context, name string) (*driver.EventBusInfo, error) {
	if name == "" {
		name = defaultBusName
	}

	bd, ok := m.buses.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "event bus %q not found", name)
	}

	result := bd.info
	result.Policy = renderPolicy(bd.policyStmts)

	return &result, nil
}

// ListEventBuses lists all EventBridge event buses.
func (m *Mock) ListEventBuses(_ context.Context, filter scope.Scope) ([]driver.EventBusInfo, error) {
	all := m.buses.SortedValues()

	buses := make([]driver.EventBusInfo, 0, len(all))
	for _, bd := range all {
		if !bd.info.Scope.Matches(filter) {
			continue
		}
		buses = append(buses, bd.info)
	}

	return buses, nil
}

// PutRule creates or updates a rule on an event bus.
func (m *Mock) PutRule(_ context.Context, cfg *driver.RuleConfig) (*driver.Rule, error) {
	if err := validateRuleInput(cfg); err != nil {
		return nil, err
	}

	busName := cfg.EventBus
	if busName == "" {
		busName = defaultBusName
	}

	bd, ok := m.buses.Get(busName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "event bus %q not found", busName)
	}

	pattern := cfg.EventPattern
	if pattern != "" {
		// Real EventBridge normalizes the stored pattern to compact JSON (no
		// insignificant whitespace), so DescribeRule/ListRules echo it back
		// reformatted rather than verbatim. compactPattern falls back to the
		// original string on error, but validateRuleInput already proved
		// it's well-formed JSON.
		pattern = compactPattern(pattern)
	}

	state := cfg.State
	if state == "" {
		state = defaultRuleState
	}

	rule := driver.Rule{
		Name:               cfg.Name,
		EventBus:           busName,
		Description:        cfg.Description,
		EventPattern:       pattern,
		ScheduleExpression: cfg.ScheduleExpression,
		RoleARN:            cfg.RoleARN,
		State:              state,
		Targets:            []driver.Target{},
		CreatedAt:          m.opts.Clock.Now().UTC().Format(time.RFC3339),
	}

	// Preserve existing targets if updating.
	existing, exists := bd.rules.Get(cfg.Name)
	if exists {
		rule.Targets = existing.rule.Targets
		rule.CreatedAt = existing.rule.CreatedAt
	}

	rd := &ruleData{
		rule:    rule,
		targets: memstore.New[driver.Target](),
	}

	for i := range rule.Targets {
		rd.targets.Set(rule.Targets[i].ID, rule.Targets[i])
	}

	bd.rules.Set(cfg.Name, rd)

	if !exists && len(cfg.Tags) > 0 {
		m.tagsByARN.tag(m.ruleARN(busName, cfg.Name), cfg.Tags)
	}

	result := rule

	return &result, nil
}

// DeleteRule deletes a rule from an event bus.
func (m *Mock) DeleteRule(_ context.Context, eventBus, ruleName string) error {
	busName := eventBus
	if busName == "" {
		busName = defaultBusName
	}

	bd, ok := m.buses.Get(busName)
	if !ok {
		return errors.Newf(errors.NotFound, "event bus %q not found", busName)
	}

	rd, ok := bd.rules.Get(ruleName)
	if !ok {
		return errors.Newf(errors.NotFound, "rule %q not found on event bus %q", ruleName, busName)
	}

	// Real EventBridge refuses to delete a rule that still has targets: the
	// caller must RemoveTargets first. (Force applies only to managed rules,
	// which this mock does not model, so it never bypasses this guard.)
	if rd.targets.Len() > 0 {
		//nolint:revive // exact AWS ValidationException wording, surfaced verbatim to the SDK
		return errors.New(errors.InvalidArgument, "Rule can't be deleted since it has targets.")
	}

	bd.rules.Delete(ruleName)
	m.tagsByARN.drop(m.ruleARN(busName, ruleName))

	return nil
}

// GetRule retrieves a rule from an event bus.
func (m *Mock) GetRule(_ context.Context, eventBus, ruleName string) (*driver.Rule, error) {
	busName := eventBus
	if busName == "" {
		busName = defaultBusName
	}

	bd, ok := m.buses.Get(busName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "event bus %q not found", busName)
	}

	rd, ok := bd.rules.Get(ruleName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "rule %q not found on event bus %q", ruleName, busName)
	}

	result := rd.rule

	return &result, nil
}

// ListRules lists all rules on an event bus.
func (m *Mock) ListRules(_ context.Context, eventBus string) ([]driver.Rule, error) {
	busName := eventBus
	if busName == "" {
		busName = defaultBusName
	}

	bd, ok := m.buses.Get(busName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "event bus %q not found", busName)
	}

	all := bd.rules.SortedValues()

	rules := make([]driver.Rule, 0, len(all))
	for _, rd := range all {
		rules = append(rules, rd.rule)
	}

	return rules, nil
}

// EnableRule enables a rule on an event bus.
func (m *Mock) EnableRule(_ context.Context, eventBus, ruleName string) error {
	return m.setRuleState(eventBus, ruleName, defaultRuleState)
}

// DisableRule disables a rule on an event bus.
func (m *Mock) DisableRule(_ context.Context, eventBus, ruleName string) error {
	return m.setRuleState(eventBus, ruleName, ruleStateDisabled)
}

func (m *Mock) setRuleState(eventBus, ruleName, state string) error {
	busName := eventBus
	if busName == "" {
		busName = defaultBusName
	}

	bd, ok := m.buses.Get(busName)
	if !ok {
		return errors.Newf(errors.NotFound, "event bus %q not found", busName)
	}

	found, _ := bd.rules.Mutate(ruleName, func(p **ruleData) error {
		(*p).rule.State = state

		return nil
	})
	if !found {
		return errors.Newf(errors.NotFound, "rule %q not found on event bus %q", ruleName, busName)
	}

	return nil
}

// PutTargets adds targets to a rule, or replaces the ones whose ID it already
// has. It checks every target first, so a rejected request stores none of them.
func (m *Mock) PutTargets(_ context.Context, eventBus, ruleName string, targets []driver.Target) error {
	if err := validateTargetInputs(targets); err != nil {
		return err
	}

	busName := eventBus
	if busName == "" {
		busName = defaultBusName
	}

	bd, ok := m.buses.Get(busName)
	if !ok {
		return errors.Newf(errors.NotFound, "event bus %q not found", busName)
	}

	// The limit check and the store happen under one lock, so concurrent calls
	// cannot together take the rule over the limit.
	found, err := bd.rules.Mutate(ruleName, func(p **ruleData) error {
		rd := *p

		if err := checkTargetLimit(rd.targets, targets); err != nil {
			return err
		}

		for i := range targets {
			rd.targets.Set(targets[i].ID, targets[i])
		}

		rd.rule.Targets = targetsFromStore(rd.targets)

		return nil
	})
	if !found {
		return errors.Newf(errors.NotFound, "rule %q not found on event bus %q", ruleName, busName)
	}

	return err
}

// syncRuleTargets refreshes the rule's Targets list from its target store.
func syncRuleTargets(bd *busData, ruleName string) {
	_, _ = bd.rules.Mutate(ruleName, func(p **ruleData) error {
		(*p).rule.Targets = targetsFromStore((*p).targets)

		return nil
	})
}

// RemoveTargets removes targets from a rule.
func (m *Mock) RemoveTargets(_ context.Context, eventBus, ruleName string, targetIDs []string) error {
	busName := eventBus
	if busName == "" {
		busName = defaultBusName
	}

	bd, ok := m.buses.Get(busName)
	if !ok {
		return errors.Newf(errors.NotFound, "event bus %q not found", busName)
	}

	rd, ok := bd.rules.Get(ruleName)
	if !ok {
		return errors.Newf(errors.NotFound, "rule %q not found on event bus %q", ruleName, busName)
	}

	for _, id := range targetIDs {
		rd.targets.Delete(id)
	}

	syncRuleTargets(bd, ruleName)

	return nil
}

// ListTargets lists all targets for a rule.
func (m *Mock) ListTargets(_ context.Context, eventBus, ruleName string) ([]driver.Target, error) {
	busName := eventBus
	if busName == "" {
		busName = defaultBusName
	}

	bd, ok := m.buses.Get(busName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "event bus %q not found", busName)
	}

	rd, ok := bd.rules.Get(ruleName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "rule %q not found on event bus %q", ruleName, busName)
	}

	return targetsFromStore(rd.targets), nil
}

// PublishServiceEvent puts a native AWS service lifecycle event (EC2 instance
// state change, ECS task state change, ...) on the default event bus, the way
// real AWS services publish to the account's default bus automatically. The
// event takes the same path as PutEvents: stored in the bus history, matched
// against the bus's rules, and delivered to their targets, so a rule written
// against the real event pattern fires in cloudemu too.
//
// Service events can loop back into their producer (an "ECS Task State Change"
// rule whose target runs another task, a Step Functions status-change rule that
// starts the same state machine), and those hops are synchronous in-process, so
// each publish counts toward recursionguard.MaxDepth and a chain past the cap is
// dropped instead of recursing until the goroutine stack overflows.
func (m *Mock) PublishServiceEvent(ctx context.Context, source, detailType string, detail any, resources []string) {
	depth := recursionguard.Depth(ctx)
	if depth >= recursionguard.MaxDepth {
		return
	}

	body, err := json.Marshal(detail)
	if err != nil {
		return
	}

	_, _ = m.PutEvents(recursionguard.WithDepth(ctx, depth+1), []driver.Event{{
		Source:     source,
		DetailType: detailType,
		Detail:     string(body),
		Resources:  resources,
		EventBus:   defaultBusName,
	}})
}

// deliverToTargets delivers an event to the targets of matched rules, dispatched
// by the target ARN's service: SQS queue, Lambda function (ASYNC), SNS topic, and
// Step Functions state machine (ASYNC) are all first-class EventBridge targets.
// The body delivered to each target is the event envelope by default, but is
// replaced by the target's Input (constant), InputPath (selected subtree), or
// InputTransformer (templated) when one is configured, matching how real
// EventBridge shapes each target's payload independently.
//
// A target whose dispatch fails is routed to its configured DeadLetterConfig
// queue (see deliverToTarget), matching real EventBridge's DLQ behavior.
func (m *Mock) deliverToTargets(ctx context.Context, matched []driver.Rule, event *driver.Event) {
	m.deliverEnvelope(ctx, matched, event, m.eventEnvelope(event))
}

// deliverEnvelope delivers an already-rendered envelope for event to the
// targets of the matched rules. Replays use it to deliver an envelope that
// carries the replay name.
func (m *Mock) deliverEnvelope(ctx context.Context, matched []driver.Rule, event *driver.Event, envelope []byte) {
	// Decouple delivery from the caller's cancellation/deadline (real EventBridge
	// delivery is asynchronous) while carrying forward the re-entrant delivery
	// depth so a Lambda target that re-publishes an event stays bounded (the guard
	// lives in lambda.InvokeExternal).
	dctx := context.WithoutCancel(ctx)

	busName := event.EventBus
	if busName == "" {
		busName = defaultBusName
	}

	for i := range matched {
		reserved := m.reservedVars(&matched[i], event, envelope)

		for j := range matched[i].Targets {
			t := &matched[i].Targets[j]
			if t.ARN == "" {
				continue
			}

			m.deliverToTarget(dctx, &matched[i], t, busName, envelope, reserved)
		}
	}
}

// deliverToTarget dispatches one target and, on failure, routes the original
// event to the target's dead-letter queue when one is configured.
//
// An API destination target is called over HTTP in the background (see
// deliverAPIDestination), so a slow or rate-limited endpoint never holds up
// the PutEvents caller. Every other target is dispatched in line.
func (m *Mock) deliverToTarget(
	ctx context.Context, rule *driver.Rule, t *driver.Target, busName string, envelope []byte, reserved map[string]json.RawMessage,
) {
	body := targetBody(t, envelope, reserved)

	if isAPIDestination(t.ARN) {
		m.deliverAPIDestination(ctx, rule.Name, t, busName, body, envelope)

		return
	}

	if m.dispatchTarget(ctx, t.ARN, body) {
		return
	}

	m.deadLetter(ctx, rule.Name, t, busName, envelope)
}

// deadLetter records a failed delivery and sends the original event to the
// target's dead-letter queue when one is configured.
func (m *Mock) deadLetter(ctx context.Context, ruleName string, t *driver.Target, busName string, envelope []byte) {
	dims := map[string]string{"RuleName": ruleName, busDimension: busName}
	m.emitMetric(ctx, "FailedInvocations", 1, dims)

	dlqARN := deadLetterARN(t.DeadLetterConfig)
	if dlqARN == "" || m.sqs == nil {
		return
	}

	// The DLQ message body is the original event that failed to be delivered
	// (matching real EventBridge, which puts the source event, not the
	// target-specific transformed payload, on the dead-letter queue).
	if m.sqs.DeliverExternal(ctx, dlqARN, string(envelope)) == nil {
		m.emitMetric(ctx, "InvocationsSentToDlq", 1, dims)
	}
}

// dispatchTarget routes a rendered payload to a single target by the service in
// its ARN, reporting whether dispatch succeeded. Unknown/unsupported target
// services and a service whose deliverer was never wired report success
// (matching EventBridge accepting the target but this emulator not modeling
// that sink, an emulator limitation, not a real delivery failure eligible for
// the target's DLQ).
func (m *Mock) dispatchTarget(ctx context.Context, arn, body string) bool {
	switch {
	case strings.Contains(arn, ":sqs:"):
		if m.sqs == nil {
			return true
		}

		return m.sqs.DeliverExternal(ctx, arn, body) == nil
	case strings.Contains(arn, ":lambda:"):
		return m.dispatchLambda(ctx, arn, body)
	case strings.Contains(arn, ":sns:"):
		if m.sns == nil {
			return true
		}

		return m.sns.PublishExternal(ctx, arn, body) == nil
	case strings.Contains(arn, ":states:"):
		if m.sfn == nil {
			return true
		}

		return m.sfn.StartExternal(ctx, arn, body) == nil
	default:
		return true
	}
}

// dispatchLambda dispatches a Lambda target, reporting success/failure. Unlike
// the other target services, a stale Lambda target (its function deleted after
// PutTargets) is checked explicitly with FunctionExists before invoking: a
// nil m.lambda (backend not wired) reports success, an emulator-coverage
// limitation, not a real failure, but a wired backend whose target function
// is gone is a genuine dispatch failure, eligible for the target's DLQ, that
// InvokeExternal's own no-op-for-unknown-function contract cannot surface
// (that contract is deliberate for InvokeExternal's other callers).
func (m *Mock) dispatchLambda(ctx context.Context, arn, body string) bool {
	if m.lambda == nil {
		return true
	}

	if !m.lambda.FunctionExists(ctx, arn) {
		return false
	}

	return m.lambda.InvokeExternal(ctx, arn, []byte(body)) == nil
}

// deadLetterConfigJSON is the raw shape of a Target's DeadLetterConfig JSON
// block (`{"Arn": "..."}`), matching the EventBridge PutTargets request/response
// shape.
type deadLetterConfigJSON struct {
	Arn string `json:"Arn"`
}

// deadLetterARN extracts the DLQ ARN from a target's raw DeadLetterConfig JSON,
// returning "" when the target has none configured or the JSON is malformed.
func deadLetterARN(raw string) string {
	if raw == "" {
		return ""
	}

	var cfg deadLetterConfigJSON
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return ""
	}

	return cfg.Arn
}

// reservedVars builds the predefined <aws.events.*> transformer variables for a
// rule/event pair. <aws.events.event.json> is the full envelope; <aws.events.event>
// is the envelope without its detail field; the rest are string values.
func (m *Mock) reservedVars(rule *driver.Rule, event *driver.Event, envelope []byte) map[string]json.RawMessage {
	quote := func(s string) json.RawMessage {
		b, err := json.Marshal(s)
		if err != nil {
			return json.RawMessage(`""`)
		}

		return b
	}

	vars := map[string]json.RawMessage{
		"aws.events.event.json":           envelope,
		"aws.events.event":                envelopeWithoutDetail(envelope),
		"aws.events.rule-arn":             quote(m.ruleARN(rule.EventBus, rule.Name)),
		"aws.events.rule-name":            quote(rule.Name),
		"aws.events.event.ingestion-time": quote(event.Time.UTC().Format(time.RFC3339)),
	}

	return vars
}

// ruleARN builds the EventBridge rule ARN, matching the wire handler's format.
// Real EventBridge omits the bus segment for a rule on the default bus
// ("arn:...:rule/<rule>") and includes it only for a custom-bus rule
// ("arn:...:rule/<bus>/<rule>"). See the PutRule API's sample response.
func (m *Mock) ruleARN(bus, rule string) string {
	if bus == "" || bus == defaultBusName {
		return "arn:aws:events:" + m.opts.Region + ":" + m.opts.AccountID + ":rule/" + rule
	}

	return "arn:aws:events:" + m.opts.Region + ":" + m.opts.AccountID + ":rule/" + bus + "/" + rule
}

// envelopeWithoutDetail returns the event envelope with its "detail" field
// removed, which is what the <aws.events.event> reserved variable substitutes.
func envelopeWithoutDetail(envelope []byte) json.RawMessage {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(envelope, &obj); err != nil {
		return envelope
	}

	delete(obj, "detail")

	out, err := json.Marshal(obj)
	if err != nil {
		return envelope
	}

	return out
}

// Envelope keys shared by the delivered envelope and the object patterns match.
const (
	envKeySource     = "source"
	envKeyDetailType = "detail-type"
)

// eventEnvelope renders the standard EventBridge delivery envelope for an event.
func (m *Mock) eventEnvelope(event *driver.Event) []byte {
	return marshalEnvelope(m.envelopeFields(event))
}

// replayEnvelope renders the envelope of a replayed event, which carries the
// name of the replay that sent it in a top-level "replay-name" field.
func (m *Mock) replayEnvelope(event *driver.Event, replayName string) []byte {
	fields := m.envelopeFields(event)
	fields["replay-name"] = replayName

	return marshalEnvelope(fields)
}

func marshalEnvelope(fields map[string]any) []byte {
	body, err := json.Marshal(fields)
	if err != nil {
		return []byte("{}")
	}

	return body
}

// envelopeFields returns the fields of the standard EventBridge envelope.
func (m *Mock) envelopeFields(event *driver.Event) map[string]any {
	detail := json.RawMessage(event.Detail)
	if len(detail) == 0 {
		detail = json.RawMessage("{}")
	}

	// The EventBridge envelope always carries "resources" as an array; when the
	// event has none it is delivered as [] (never null), so consumers can iterate
	// without a nil check.
	resources := event.Resources
	if resources == nil {
		resources = []string{}
	}

	return map[string]any{
		"version":        "0",
		"id":             event.ID,
		envKeyDetailType: event.DetailType,
		envKeySource:     event.Source,
		"account":        m.opts.AccountID,
		"time":           event.Time.UTC().Format(time.RFC3339),
		"region":         m.opts.Region,
		"resources":      resources,
		"detail":         detail,
	}
}

// GetEventHistory retrieves event history for an event bus.
func (m *Mock) GetEventHistory(_ context.Context, eventBus string, limit int) ([]driver.Event, error) {
	busName := eventBus
	if busName == "" {
		busName = defaultBusName
	}

	bd, ok := m.buses.Get(busName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "event bus %q not found", busName)
	}

	history := bd.events
	if limit > 0 && limit < len(history) {
		history = history[len(history)-limit:]
	}

	result := make([]driver.Event, len(history))
	copy(result, history)

	return result, nil
}

func (m *Mock) storeEvent(busName string, event *driver.Event) {
	_, _ = m.buses.Mutate(busName, func(p **busData) error {
		bd := *p
		bd.events = append(bd.events, *event)

		if len(bd.events) > maxEventHistory {
			bd.events = bd.events[len(bd.events)-maxEventHistory:]
		}

		return nil
	})
}

func targetsFromStore(store *memstore.Store[driver.Target]) []driver.Target {
	all := store.All()

	targets := make([]driver.Target, 0, len(all))
	for id := range all {
		targets = append(targets, all[id])
	}

	return targets
}

// generateEventID hashes the event's identity plus the clock and its position
// within the PutEvents batch. The batch index is included because real
// EventBridge always issues unique IDs, and under a deterministic (fake) clock
// two byte-identical events in one call would otherwise collide, breaking any
// consumer that uses EventId as an idempotency/history key.
func generateEventID(event *driver.Event, now time.Time, index int) string {
	data := fmt.Sprintf("%s:%s:%s:%s:%d:%d",
		event.Source, event.DetailType, event.Detail, event.EventBus, now.UnixNano(), index)
	h := sha256.Sum256([]byte(data))

	// AWS event ids are UUID shaped.
	return fmt.Sprintf("%x-%x-%x-%x-%x", h[0:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

// compactPattern strips insignificant whitespace from an event pattern JSON
// string, matching real EventBridge's normalization of the stored pattern
// (DescribeRule/ListRules echo it back compacted, not verbatim). Key order is
// preserved; json.Compact only removes whitespace and does not re-encode or
// reorder. Falls back to the original string if it isn't valid JSON.
func compactPattern(pattern string) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, []byte(pattern)); err != nil {
		return pattern
	}

	return buf.String()
}

// matchesPattern reports whether an event satisfies an EventBridge event
// pattern. An empty pattern matches everything (schedule-only rules). The
// pattern is evaluated against the full event envelope: source, detail-type,
// resources, and the nested detail object, using the shared content-filtering
// engine (exact, nested, prefix/suffix/anything-but/exists/numeric/cidr/wildcard).
func matchesPattern(event *driver.Event, pattern string) bool {
	if pattern == "" {
		return true
	}

	p, ok := eventmatch.ParsePattern(pattern)
	if !ok {
		return false
	}

	return eventmatch.MatchEvent(p, eventObject(event))
}

// eventObject renders an event into the JSON object shape EventBridge patterns
// match against. The detail body is parsed so nested "detail" constraints can
// reach into it; an unparsable detail is treated as an empty object.
func eventObject(event *driver.Event) map[string]any {
	obj := map[string]any{
		envKeySource:     event.Source,
		envKeyDetailType: event.DetailType,
	}

	if len(event.Resources) > 0 {
		res := make([]any, len(event.Resources))
		for i, r := range event.Resources {
			res[i] = r
		}

		obj["resources"] = res
	}

	if event.Detail != "" {
		var detail any
		if err := json.Unmarshal([]byte(event.Detail), &detail); err == nil {
			obj["detail"] = detail
		}
	}

	return obj
}

// UpdateEventBus replaces the mutable fields of an existing event bus, ARM
// CreateOrUpdate-on-existing semantics (tags come from the request;
// identity and CreatedAt are preserved).
func (m *Mock) UpdateEventBus(_ context.Context, cfg driver.EventBusConfig) (*driver.EventBusInfo, error) {
	var result driver.EventBusInfo

	found, _ := m.buses.Mutate(cfg.Name, func(p **busData) error {
		bd := *p
		if cfg.Tags != nil {
			bd.info.Tags = maps.Clone(cfg.Tags)
		}

		if !cfg.Scope.IsZero() {
			bd.info.Scope = cfg.Scope
		}

		result = bd.info

		return nil
	})
	if !found {
		return nil, errors.Newf(errors.NotFound, "event bus %q not found", cfg.Name)
	}

	return &result, nil
}

// MatchedRules returns the rules on the event's own bus that match it (exported
// for testing). Matching is scoped to event.EventBus (empty resolves to the
// default bus) so a rule on one bus never fires for an event published to a
// different bus. Real EventBridge isolates buses from each other.
func (m *Mock) MatchedRules(event *driver.Event) []driver.Rule {
	busName := event.EventBus
	if busName == "" {
		busName = defaultBusName
	}

	bd, ok := m.buses.Get(busName)
	if !ok {
		return nil
	}

	var matched []driver.Rule

	for _, rd := range bd.rules.All() {
		if !ruleStateActive(rd.rule.State) {
			continue
		}

		if matchesPattern(event, rd.rule.EventPattern) {
			matched = append(matched, rd.rule)
		}
	}

	return matched
}
